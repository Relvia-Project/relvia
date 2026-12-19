// SPDX-License-Identifier: GPL-3.0-or-later

package filelist

import (
	"bytes"
	"context"
	"errors"
	"math"
	"time"

	"github.com/klauspost/compress/zstd"
	"github.com/quic-go/quic-go"
	"google.golang.org/protobuf/proto"

	"git.drakia.xyz/Relvia/slop/daemon/internal/identity"
	"git.drakia.xyz/Relvia/slop/daemon/internal/peer"
	"git.drakia.xyz/Relvia/slop/daemon/internal/store"
	"git.drakia.xyz/Relvia/slop/daemon/proto"
)

const (
	// frameBytes is roughly how much of a folder goes in one frame.
	frameBytes = 256 << 10
	// ioTimeout bounds one read or write on a list stream.
	ioTimeout = time.Minute
	// announceEvery throttles FileListUpdate messages.
	announceEvery = 2 * time.Second
	// streamBusy resets a stream refused because too many are served.
	streamBusy quic.StreamErrorCode = 2
)

// HandleStream serves a stream a friend opened, if it's a file-list
// request; it reports whether it was.
func (s *Service) HandleStream(p identity.PeerID, first *pb.Envelope, st *quic.Stream) bool {
	req := first.GetFileListRequest()
	if req == nil {
		return false
	}
	if !s.ready.Load() {
		st.CancelRead(streamBusy)
		st.CancelWrite(streamBusy)
		return true
	}
	select {
	case s.serving <- struct{}{}:
	default:
		st.CancelRead(streamBusy)
		st.CancelWrite(streamBusy)
		return true
	}
	s.wg.Add(1)
	defer func() {
		<-s.serving
		s.wg.Done()
	}()
	if err := s.serve(p, req, st); err != nil && s.ctx.Err() == nil {
		s.log.Debug("serving file list failed", "peer", p.Fingerprint(), "err", err)
		st.CancelWrite(streamBusy)
	}
	st.CancelRead(0)
	return true
}

// deadlineWriter sets a write deadline before each write, so a stalled
// friend can't hold a transfer forever.
type deadlineWriter struct{ st *quic.Stream }

func (w deadlineWriter) Write(b []byte) (int, error) {
	w.st.SetWriteDeadline(time.Now().Add(ioTimeout))
	return w.st.Write(b)
}

func (s *Service) serve(p identity.PeerID, req *pb.FileListRequest, st *quic.Stream) error {
	ctx := s.ctx
	shares := s.visible(p)
	view := s.view(shares)
	// Read the revision before the rows: anything changed meanwhile is
	// sent again in the next delta.
	rev, err := s.opts.Store.Revision(ctx)
	if err != nil {
		return err
	}
	floor, err := s.opts.Store.TombstoneFloor(ctx)
	if err != nil {
		return err
	}
	// Compare before converting: a value >= 2^63 is negative as an int64.
	since := int64(req.SinceRevision)
	full := !bytes.Equal(req.View, view) || req.SinceRevision > math.MaxInt64 || since < floor || since > rev
	if full {
		since = 0
	}
	zw, err := zstd.NewWriter(deadlineWriter{st}, zstd.WithEncoderConcurrency(1))
	if err != nil {
		return err
	}
	defer zw.Close()
	hdr := &pb.FileListHeader{Full: full, View: view, Revision: uint64(rev)}
	ids := make([]int64, len(shares))
	for i, sh := range shares {
		ids[i] = sh.ID
		hdr.Shares = append(hdr.Shares, &pb.SharedFolder{Id: uint64(sh.ID), Name: sh.Name})
	}
	if err := peer.WriteFrame(zw, &pb.Envelope{Msg: &pb.Envelope_FileListHeader{FileListHeader: hdr}}); err != nil {
		return err
	}
	var count uint64
	err = s.opts.Store.ExportList(ctx, ids, since, func(d store.ListDir) error {
		frame := &pb.FileListDir{ShareId: uint64(d.ShareID), Path: d.Dir}
		size := 0
		send := func() error {
			if len(frame.Files) == 0 && len(frame.Removed) == 0 {
				return nil
			}
			err := peer.WriteFrame(zw, &pb.Envelope{Msg: &pb.Envelope_FileListDir{FileListDir: frame}})
			frame = &pb.FileListDir{ShareId: uint64(d.ShareID), Path: d.Dir}
			size = 0
			return err
		}
		for _, f := range d.Files {
			e := &pb.FileEntry{Name: f.Name, Size: uint64(f.Size), Mtime: f.Mtime, RootHash: f.RootHash}
			frame.Files = append(frame.Files, e)
			count++
			if size += proto.Size(e) + 4; size >= frameBytes {
				if err := send(); err != nil {
					return err
				}
			}
		}
		for _, r := range d.Removed {
			frame.Removed = append(frame.Removed, r)
			if size += len(r) + 4; size >= frameBytes {
				if err := send(); err != nil {
					return err
				}
			}
		}
		return send()
	})
	if err != nil {
		return err
	}
	if err := peer.WriteFrame(zw, &pb.Envelope{Msg: &pb.Envelope_FileListEnd{FileListEnd: &pb.FileListEnd{Files: count}}}); err != nil {
		return err
	}
	if err := zw.Close(); err != nil {
		return err
	}
	st.SetWriteDeadline(time.Now().Add(ioTimeout))
	return st.Close()
}

// LocalChanged says our list changed (files indexed or removed, or share
// settings): friends are told, at most every couple of seconds.
func (s *Service) LocalChanged() {
	if !s.ready.Load() {
		return
	}
	select {
	case s.notify <- struct{}{}:
	default:
	}
}

func (s *Service) announceLoop() {
	var last time.Time
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-s.notify:
		}
		if wait := announceEvery - time.Since(last); wait > 0 {
			select {
			case <-s.ctx.Done():
				return
			case <-time.After(wait):
			}
		}
		last = time.Now()
		s.announce()
	}
}

// announce sends each connected friend the current view and revision of
// our list for them.
func (s *Service) announce() {
	rev, err := s.opts.Store.Revision(s.ctx)
	if err != nil {
		return
	}
	for _, p := range s.opts.Peers.Online() {
		if !s.opts.Peers.HasFeature(p, Feature) {
			continue
		}
		env := &pb.Envelope{Msg: &pb.Envelope_FileListUpdate{FileListUpdate: &pb.FileListUpdate{
			View: s.view(s.visible(p)), Revision: uint64(rev),
		}}}
		if err := s.opts.Peers.Send(p, env); err != nil && !errors.Is(err, peer.ErrOffline) && !errors.Is(err, context.Canceled) {
			s.log.Debug("announce file list", "peer", p.Fingerprint(), "err", err)
		}
	}
}
