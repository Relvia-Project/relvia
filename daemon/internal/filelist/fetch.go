// SPDX-License-Identifier: GPL-3.0-or-later

package filelist

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/klauspost/compress/zstd"
	"github.com/quic-go/quic-go"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/identity"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/index"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/peer"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/store"
	"git.drakia.xyz/Relvia/relvia/daemon/proto"
)

const (
	applyBatch    = 5000
	fetchTimeout  = 2 * time.Hour
	retryAttempts = 3
	retryDelay    = 10 * time.Second
	// A busy friend's retry_after_ms is kept within these.
	minBusyWait = time.Second
	maxBusyWait = 5 * time.Minute
)

var errForgotten = errors.New("list was deleted during the transfer")

// busyError: the friend serves as many lists as it will; ask again after
// a while. It isn't a failure.
type busyError struct{ after time.Duration }

func (e busyError) Error() string { return fmt.Sprintf("busy; asking again in %v", e.after) }

// HandleMessage handles a control-stream message about file lists.
func (s *Service) HandleMessage(p identity.PeerID, env *pb.Envelope) {
	u := env.GetFileListUpdate()
	if u == nil {
		return
	}
	s.mu.Lock()
	l := s.lists[p]
	current := l != nil && bytes.Equal(l.view, u.View) && l.rev == int64(u.Revision)
	s.mu.Unlock()
	if !current {
		s.Sync(p)
	}
}

// PeerConnected fetches a newly connected friend's changes.
func (s *Service) PeerConnected(p identity.PeerID) {
	if s.opts.Peers.HasFeature(p, Feature) {
		s.Sync(p)
	}
}

// Sync fetches a friend's list (the changes since our copy), unless a
// fetch is running, in which case another follows it.
func (s *Service) Sync(p identity.PeerID) {
	if !s.ready.Load() || s.ctx.Err() != nil {
		return
	}
	s.mu.Lock()
	l := s.listLocked(p)
	if l.running {
		l.again = true
		select {
		case l.wake <- struct{}{}:
		default:
		}
		s.mu.Unlock()
		return
	}
	l.running = true
	select {
	case <-l.wake: // a stale wake-up
	default:
	}
	s.mu.Unlock()
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		s.syncLoop(l)
	}()
}

func (s *Service) alive(l *list) bool {
	return s.lists[l.peer] == l
}

func (s *Service) syncLoop(l *list) {
	failures := 0
	for {
		err := s.fetch(l)
		if s.ctx.Err() != nil {
			return
		}
		var busy busyError
		if errors.As(err, &busy) {
			// Still syncing, in line. The next try fetches everything
			// changed meanwhile; a new connection or update doesn't
			// make room sooner.
			s.log.Debug("friend busy serving file lists", "peer", l.peer.Fingerprint(), "retry", busy.after)
			t := time.NewTimer(busy.after)
			select {
			case <-s.ctx.Done():
				t.Stop()
				return
			case <-t.C:
			}
			s.mu.Lock()
			l.again = false
			select {
			case <-l.wake:
			default:
			}
			s.mu.Unlock()
			continue
		}
		s.mu.Lock()
		if err != nil && !errors.Is(err, errForgotten) {
			s.log.Info("fetching file list failed", "peer", l.peer.Fingerprint(), "err", err)
			l.err = err.Error()
			if len(l.view) > 0 {
				l.state = StateError
			} else {
				l.state = StateNone
			}
			failures++
		} else {
			failures = 0
		}
		again := l.again
		l.again = false
		retry := err != nil && !errors.Is(err, errForgotten) && !errors.Is(err, peer.ErrOffline) &&
			failures < retryAttempts
		if !again && !retry {
			l.running = false
			s.mu.Unlock()
			s.changed(l.peer)
			return
		}
		s.mu.Unlock()
		s.changed(l.peer)
		if retry && !again {
			// A new connection (or update) ends the wait early: the
			// failure was often a connection lost to a duplicate.
			t := time.NewTimer(time.Duration(failures) * retryDelay)
			select {
			case <-s.ctx.Done():
				t.Stop()
				return
			case <-l.wake:
			case <-t.C:
			}
			t.Stop()
		}
	}
}

// deadlineReader sets a read deadline before each read, and keeps the
// stream's error.
type deadlineReader struct {
	st  *quic.Stream
	err error
}

func (r *deadlineReader) Read(b []byte) (int, error) {
	r.st.SetReadDeadline(time.Now().Add(ioTimeout))
	n, err := r.st.Read(b)
	if err != nil && r.err == nil {
		r.err = err
	}
	return n, err
}

// validName accepts a file or folder name from a friend: not empty, no
// path separator or NUL, valid UTF-8 of sane length.
func validName(n string) bool {
	return n != "" && n != "." && n != ".." && len(n) <= 1024 && utf8.ValidString(n) &&
		!strings.ContainsAny(n, "/\x00")
}

func validDir(d string) bool {
	if d == "" {
		return true
	}
	if len(d) > 8192 {
		return false
	}
	for _, part := range strings.Split(d, "/") {
		if !validName(part) {
			return false
		}
	}
	return true
}

// cleanShareName makes a friend's share name safe to show.
func cleanShareName(n string) string {
	n = identity.CleanName(n)
	if n == "" || strings.ContainsAny(n, "/\\") {
		n = strings.NewReplacer("/", "_", "\\", "_").Replace(n)
	}
	if n == "" {
		n = "Shared"
	}
	return n
}

// fetch runs one transfer of a friend's list.
func (s *Service) fetch(l *list) error {
	ctx, cancel := context.WithTimeout(s.ctx, fetchTimeout)
	defer cancel()
	p := l.peer
	s.mu.Lock()
	if !s.alive(l) {
		s.mu.Unlock()
		return errForgotten
	}
	view, rev := l.view, l.rev
	l.state = StateSyncing
	s.mu.Unlock()
	s.changed(p)

	st, err := s.opts.Peers.OpenStream(ctx, p)
	if err != nil {
		return err
	}
	defer st.CancelRead(0)
	stop := context.AfterFunc(ctx, func() { st.CancelRead(0); st.CancelWrite(0) })
	defer stop()
	st.SetWriteDeadline(time.Now().Add(ioTimeout))
	req := &pb.FileListRequest{View: view, SinceRevision: uint64(rev)}
	if err := peer.WriteFrame(st, &pb.Envelope{Msg: &pb.Envelope_FileListRequest{FileListRequest: req}}); err != nil {
		return err
	}
	st.Close()

	dr := &deadlineReader{st: st}
	zr, err := zstd.NewReader(dr, zstd.WithDecoderConcurrency(1),
		zstd.WithDecoderMaxMemory(256<<20), zstd.WithDecoderMaxWindow(8<<20))
	if err != nil {
		return err
	}
	defer zr.Close()
	env, err := peer.ReadFrame(zr)
	if err != nil {
		// An older daemon refuses with a reset when busy.
		var se *quic.StreamError
		if errors.As(dr.err, &se) && se.Remote && se.ErrorCode == streamBusy {
			return busyError{after: busyRetry + rand.N(busyJitter)}
		}
		return err
	}
	if b := env.GetFileListBusy(); b != nil {
		after := time.Duration(b.RetryAfterMs) * time.Millisecond
		return busyError{after: min(max(after, minBusyWait), maxBusyWait)}
	}
	hdr := env.GetFileListHeader()
	if hdr == nil {
		return errors.New("expected a file list header")
	}
	if hdr.Revision > math.MaxInt64 {
		return fmt.Errorf("bad revision %d", hdr.Revision)
	}
	shares := map[int64]bool{}
	var shareList []store.RemoteShare
	for _, sh := range hdr.Shares {
		if sh.Id == 0 || sh.Id > 1<<62 || shares[int64(sh.Id)] {
			return fmt.Errorf("bad share ID %d", sh.Id)
		}
		sh.Name = cleanShareName(sh.Name)
		shares[int64(sh.Id)] = true
		shareList = append(shareList, store.RemoteShare{ID: int64(sh.Id), Name: sh.Name})
	}
	// A full snapshot is staged (target) and replaces our copy only once
	// it's complete, so Browse and Search keep the old one meanwhile, and
	// keep it if the transfer fails.
	target := l
	if hdr.Full {
		s.mu.Lock()
		ok := s.alive(l)
		var live int64
		if ok {
			target, live = s.stageLocked(l), l.gen
		}
		s.mu.Unlock()
		if !ok {
			return errForgotten
		}
		defer func() {
			s.mu.Lock()
			if l.staged == target { // not swapped in
				s.discardStagedLocked(l)
			}
			s.mu.Unlock()
		}()
		// What an earlier snapshot that never finished left behind.
		if err := s.opts.Store.DropRemoteGens(ctx, p, live); err != nil {
			return err
		}
	}

	var batch []store.RemoteChange
	flush := func() error {
		if len(batch) == 0 {
			return nil
		}
		s.mu.Lock()
		ok := s.alive(l)
		too := ok && target.files+int64(len(batch)) > maxFiles
		s.mu.Unlock()
		if !ok {
			return errForgotten
		}
		if too {
			return fmt.Errorf("list has more than %d files", maxFiles)
		}
		if s.opts.OnBatch != nil {
			if err := s.opts.OnBatch(p, hdr.Full); err != nil {
				return err
			}
		}
		var err error
		if target != l {
			err = s.opts.Store.StageRemoteChanges(ctx, p, target.gen, batch)
		} else {
			err = s.opts.Store.ApplyRemoteChanges(ctx, p, batch)
		}
		if err != nil {
			return err
		}
		s.mu.Lock()
		if s.alive(l) {
			s.applyLocked(target, batch)
		}
		s.mu.Unlock()
		batch = batch[:0]
		return nil
	}
	var count uint64
	for {
		env, err := peer.ReadFrame(zr)
		if err != nil {
			return err
		}
		switch m := env.Msg.(type) {
		case *pb.Envelope_FileListDir:
			d := m.FileListDir
			share := int64(d.ShareId)
			if !shares[share] {
				return fmt.Errorf("files for unlisted share %d", d.ShareId)
			}
			count += uint64(len(d.Files))
			if !validDir(d.Path) {
				continue
			}
			for _, f := range d.Files {
				if !validFile(f) {
					continue
				}
				batch = append(batch, store.RemoteChange{RemoteFile: store.RemoteFile{
					ShareID: share, Dir: d.Path, Name: f.Name, Size: int64(f.Size), Mtime: f.Mtime, RootHash: f.RootHash,
				}})
			}
			for _, r := range d.Removed {
				if validName(r) {
					batch = append(batch, store.RemoteChange{
						RemoteFile: store.RemoteFile{ShareID: share, Dir: d.Path, Name: r}, Removed: true})
				}
			}
			if len(batch) >= applyBatch {
				if err := flush(); err != nil {
					return err
				}
			}
		case *pb.Envelope_FileListEnd:
			if m.FileListEnd.Files != count {
				return fmt.Errorf("file list incomplete: %d of %d entries", count, m.FileListEnd.Files)
			}
			if err := flush(); err != nil {
				return err
			}
			return s.finish(ctx, l, target, hdr, shareList)
		default:
			return errors.New("unexpected message in file list")
		}
	}
}

// validFile reports whether a friend's file list entry can be kept: a
// valid name, a whole hash and a size we'd download.
func validFile(f *pb.FileEntry) bool {
	return validName(f.Name) && len(f.RootHash) == index.HashSize && f.Size <= index.MaxFileSize
}

// finish records a completed transfer into target: l itself for a delta,
// or the staged snapshot, which then replaces l's files.
func (s *Service) finish(ctx context.Context, l, target *list, hdr *pb.FileListHeader, shares []store.RemoteShare) error {
	now := time.Now()
	s.mu.Lock()
	gen := target.gen
	s.mu.Unlock()
	rl := store.RemoteList{Peer: l.peer, View: hdr.View, Revision: int64(hdr.Revision), SyncedAt: now, Gen: gen}
	if err := s.opts.Store.FinishRemoteList(ctx, rl, shares); err != nil {
		return err
	}
	s.mu.Lock()
	if !s.alive(l) {
		s.mu.Unlock()
		// Forget ran meanwhile; make sure nothing of this transfer stays.
		s.opts.Store.ClearRemoteList(ctx, l.peer)
		return errForgotten
	}
	if target != l {
		s.swapLocked(l)
	}
	s.dropSharesLocked(l, hdr.Shares)
	l.view, l.rev, l.syncedAt = hdr.View, int64(hdr.Revision), now
	l.state, l.err = StateSynced, ""
	files := l.files
	s.mu.Unlock()
	if err := s.ix.Commit(); err != nil {
		return err
	}
	s.log.Debug("file list synced", "peer", l.peer.Fingerprint(), "full", hdr.Full, "files", files,
		"revision", hdr.Revision)
	if target != l {
		// The replaced generation's rows, in batches; Start finishes
		// the job if this is cut short.
		if err := s.opts.Store.DropRemoteGens(ctx, l.peer, gen); err != nil && ctx.Err() == nil {
			s.log.Warn("delete replaced file list", "peer", l.peer.Fingerprint(), "err", err)
		}
	}
	return nil
}
