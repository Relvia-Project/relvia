// SPDX-License-Identifier: GPL-3.0-or-later

package transfer

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/quic-go/quic-go"
	"github.com/zeebo/blake3"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/identity"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/index"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/peer"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/store"
	"git.drakia.xyz/Relvia/relvia/daemon/proto"
)

const (
	// openFiles is how many files are kept open between requests, for at
	// most openIdle without a request.
	openFiles = 16
	openIdle  = 30 * time.Second
	// uploadIdle is how long after its last request was served an upload
	// counts as finished; finished uploads are listed for uploadKeep.
	uploadIdle = 15 * time.Second
	uploadKeep = 10 * time.Minute
)

// UploaderOptions configure an Uploader.
type UploaderOptions struct {
	Log   *slog.Logger
	Store *store.Store
	// Shares returns our shares with their visibility.
	Shares func() []store.Share
	// IsFriend reports whether a peer is a friend now. It's asked for
	// every chunk served, so it must be cheap.
	IsFriend func(identity.PeerID) bool
	// Stale is called for an indexed file that changed on disk, so it gets
	// indexed again.
	Stale func(shareID int64, relPath string)
	// Partial finds an unfinished download of some content that the friend
	// may download from (nil: none are served).
	Partial func(p identity.PeerID, root []byte, size int64) (PartialFile, bool)
	// Limits are the speed limits (nil: none).
	Limits *Limits
	// Slots is how many chunks are sent at once (default
	// DefaultUploadSlots).
	Slots int
	// Sent, if set, is told of file data as it's sent. It must not block.
	Sent func(n int)
}

// PartialFile is an unfinished download that can serve the chunks it has.
type PartialFile struct {
	Name   string
	Path   string // the part file
	Hashes []byte // chunk hashes
	Has    func(i int64) bool
}

// Upload is one file a friend is downloading (or recently downloaded) from
// us.
type Upload struct {
	Peer        identity.PeerID
	RootHash    [32]byte
	Size        int64
	Name        string
	ShareID     int64
	RelPath     string
	Bytes       int64 // sent in this upload
	Chunks      int64
	StartedAt   time.Time
	LastActive  time.Time
	BytesPerSec float64
	Active      bool
	// Partial: served from a download of ours still in progress.
	Partial bool
}

type uploadKey struct {
	peer identity.PeerID
	hash [32]byte
	size int64
}

// Uploader serves hash-list and chunk requests from our own index.
type Uploader struct {
	opts  UploaderOptions
	log   *slog.Logger
	ctx   context.Context
	slots *slots
	bufs  sync.Pool

	mu      sync.Mutex
	files   []*openFile // most recently used last
	uploads map[uploadKey]*upload
}

type upload struct {
	Upload
	speed   meter
	serving int // requests being served, or waiting for a slot
}

type openFile struct {
	path string
	stat store.FileStat
	f    *os.File
	refs int
	used time.Time
}

// NewUploader creates an uploader; requests are refused once ctx ends.
func NewUploader(ctx context.Context, opts UploaderOptions) *Uploader {
	if opts.Log == nil {
		opts.Log = slog.New(slog.DiscardHandler)
	}
	if opts.Slots <= 0 {
		opts.Slots = DefaultUploadSlots
	}
	u := &Uploader{opts: opts, log: opts.Log, ctx: ctx, slots: newSlots(opts.Slots),
		uploads: map[uploadKey]*upload{}}
	u.bufs.New = func() any { b := make([]byte, index.ChunkSize); return &b }
	return u
}

// SetSlots changes how many chunks are sent at once.
func (u *Uploader) SetSlots(n int) { u.slots.setMax(n) }

// HandleStream serves a stream a friend opened if it's a transfer request,
// and reports whether it was.
func (u *Uploader) HandleStream(p identity.PeerID, first *pb.Envelope, st *quic.Stream) bool {
	switch m := first.Msg.(type) {
	case *pb.Envelope_HashListRequest:
		u.serveHashList(p, m.HashListRequest, st)
	case *pb.Envelope_ChunkRequest:
		u.serveChunk(p, m.ChunkRequest, st)
	default:
		return false
	}
	return true
}

func reply(st *quic.Stream, env *pb.Envelope) error {
	st.SetWriteDeadline(time.Now().Add(ioTimeout))
	return peer.WriteFrame(st, env)
}

func refuseHashes(st *quic.Stream, status pb.TransferStatus) {
	reply(st, &pb.Envelope{Msg: &pb.Envelope_HashListReply{HashListReply: &pb.HashListReply{Status: status}}})
	st.Close()
	st.CancelRead(streamDone)
}

func refuseChunk(st *quic.Stream, status pb.TransferStatus) {
	reply(st, &pb.Envelope{Msg: &pb.Envelope_ChunkReply{ChunkReply: &pb.ChunkReply{Status: status}}})
	st.Close()
	st.CancelRead(streamDone)
}

// found is a file of ours that a friend may download: an indexed file, or
// part of one we're downloading.
type found struct {
	share   store.Share
	file    store.IndexedFile
	path    string
	partial *PartialFile
}

// hashes are the file's chunk hashes.
func (f found) hashes() []byte {
	if f.partial != nil {
		return f.partial.Hashes
	}
	return f.file.ChunkHashes
}

// Has reports whether the friend can see a complete copy of some content.
func (u *Uploader) Has(p identity.PeerID, root []byte, size int64) bool {
	f, status := u.lookup(p, root, size)
	return status == pb.TransferStatus_TRANSFER_OK && f.partial == nil
}

// lookup finds a current copy of some content that the friend can see.
// status is NOT_FOUND if they can see none, UNAVAILABLE if every copy they
// can see changed on disk (those are queued for indexing again).
// A download of the content in progress is used if there's no indexed
// copy.
func (u *Uploader) lookup(p identity.PeerID, root []byte, size int64) (found, pb.TransferStatus) {
	if len(root) != index.HashSize || size < 0 || size > index.MaxFileSize || !u.opts.IsFriend(p) {
		return found{}, pb.TransferStatus_TRANSFER_NOT_FOUND
	}
	f, status := u.lookupIndexed(p, root, size)
	if status == pb.TransferStatus_TRANSFER_OK || u.opts.Partial == nil {
		return f, status
	}
	if pf, ok := u.opts.Partial(p, root, size); ok {
		var file store.IndexedFile
		file.RootHash, file.Size, file.RelPath = root, size, pf.Name
		return found{file: file, path: pf.Path, partial: &pf}, pb.TransferStatus_TRANSFER_OK
	}
	return f, status
}

func (u *Uploader) lookupIndexed(p identity.PeerID, root []byte, size int64) (found, pb.TransferStatus) {
	files, err := u.opts.Store.ContentFiles(u.ctx, root, size)
	if err != nil || len(files) == 0 {
		return found{}, pb.TransferStatus_TRANSFER_NOT_FOUND
	}
	shares := map[int64]store.Share{}
	for _, sh := range u.opts.Shares() {
		if sh.AllFriends || slices.Contains(sh.Friends, p) {
			shares[sh.ID] = sh
		}
	}
	status := pb.TransferStatus_TRANSFER_NOT_FOUND
	for _, f := range files {
		sh, ok := shares[f.ShareID]
		if !ok {
			continue
		}
		status = pb.TransferStatus_TRANSFER_UNAVAILABLE
		abs := filepath.Join(sh.Path, filepath.FromSlash(f.RelPath))
		info, err := os.Stat(abs)
		if err != nil || !info.Mode().IsRegular() ||
			index.StatOf(info) != (store.FileStat{Size: f.Size, MtimeNs: f.MtimeNs, FileID: f.FileID}) {
			u.stale(sh.ID, f.RelPath)
			continue
		}
		return found{share: sh, file: f, path: abs}, pb.TransferStatus_TRANSFER_OK
	}
	return found{}, status
}

func (u *Uploader) stale(shareID int64, relPath string) {
	if u.opts.Stale != nil {
		u.opts.Stale(shareID, relPath)
	}
}

func (u *Uploader) serveHashList(p identity.PeerID, req *pb.HashListRequest, st *quic.Stream) {
	f, status := u.lookup(p, req.RootHash, int64(req.Size))
	if status != pb.TransferStatus_TRANSFER_OK {
		refuseHashes(st, status)
		return
	}
	if err := reply(st, &pb.Envelope{Msg: &pb.Envelope_HashListReply{HashListReply: &pb.HashListReply{
		Status: pb.TransferStatus_TRANSFER_OK, ChunkSize: index.ChunkSize}}}); err != nil {
		st.CancelWrite(streamFailed)
		return
	}
	if _, err := (deadlineWriter{st}).Write(f.hashes()); err != nil {
		st.CancelWrite(streamFailed)
		return
	}
	st.Close()
	st.CancelRead(streamDone)
}

func (u *Uploader) serveChunk(p identity.PeerID, req *pb.ChunkRequest, st *quic.Stream) {
	// Range-check the wire values before converting: a uint64 >= 2^63
	// would turn negative as an int64 and slip past the bounds check.
	size := int64(req.Size)
	if size < 0 || req.Index >= uint64(index.ChunkCount(size)) {
		refuseChunk(st, pb.TransferStatus_TRANSFER_NOT_FOUND)
		return
	}
	i := int64(req.Index)
	f, status := u.lookup(p, req.RootHash, size)
	if status != pb.TransferStatus_TRANSFER_OK {
		refuseChunk(st, status)
		return
	}
	if f.partial != nil && !f.partial.Has(i) {
		refuseChunk(st, pb.TransferStatus_TRANSFER_MISSING_CHUNK)
		return
	}
	up := u.begin(p, f)
	defer u.end(up)
	ctx, cancel := context.WithCancel(u.ctx)
	defer cancel()
	stop := context.AfterFunc(st.Context(), cancel)
	defer stop()
	if !u.slots.acquire(ctx, p) {
		refuseChunk(st, pb.TransferStatus_TRANSFER_BUSY)
		return
	}
	defer u.slots.release(p)
	bp := u.bufs.Get().(*[]byte)
	defer u.bufs.Put(bp)
	buf := (*bp)[:chunkLen(size, i)]
	if err := u.readChunk(f, i, buf); err != nil {
		// Changed under us (or unreadable): don't serve stale data.
		u.log.Debug("chunk read failed", "path", f.path, "chunk", i, "err", err)
		if f.partial == nil {
			u.stale(f.share.ID, f.file.RelPath)
		}
		u.failed(up) // before they hear of it
		refuseChunk(st, pb.TransferStatus_TRANSFER_UNAVAILABLE)
		return
	}
	if err := reply(st, &pb.Envelope{Msg: &pb.Envelope_ChunkReply{ChunkReply: &pb.ChunkReply{}}}); err != nil {
		st.CancelWrite(streamFailed)
		return
	}
	if err := u.send(ctx, p, st, buf, up); err != nil {
		st.CancelWrite(streamFailed)
		return
	}
	st.Close()
	st.CancelRead(streamDone)
	u.mu.Lock()
	up.Chunks++
	u.mu.Unlock()
}

// send writes a chunk within the speed limits, counting it for up.
func (u *Uploader) send(ctx context.Context, p identity.PeerID, st *quic.Stream, buf []byte, up *upload) error {
	w := deadlineWriter{st}
	for len(buf) > 0 {
		n := min(len(buf), piece)
		if err := u.opts.Limits.wait(ctx, p, true, n); err != nil {
			return err
		}
		if _, err := w.Write(buf[:n]); err != nil {
			return err
		}
		u.sent(up, int64(n))
		buf = buf[n:]
	}
	return nil
}

// readChunk reads chunk i and checks it against the indexed hash, so a file
// edited in place without its size or time changing isn't served.
// Part files are opened for each chunk: they're renamed or deleted when
// their download ends.
func (u *Uploader) readChunk(f found, i int64, buf []byte) error {
	if f.partial != nil {
		h, err := openShared(f.path)
		if err != nil {
			return err
		}
		_, err = h.ReadAt(buf, i*index.ChunkSize)
		h.Close()
		if err != nil && err != io.EOF {
			return err
		}
	} else {
		of, err := u.open(f)
		if err != nil {
			return err
		}
		_, err = of.f.ReadAt(buf, i*index.ChunkSize)
		u.release(of)
		if err != nil && err != io.EOF {
			return err
		}
	}
	sum := blake3.Sum256(buf)
	if string(sum[:]) != string(f.hashes()[i*index.HashSize:(i+1)*index.HashSize]) {
		return ErrBadData
	}
	return nil
}

// open returns a cached handle for the file, opening it if needed.
func (u *Uploader) open(f found) (*openFile, error) {
	stat := store.FileStat{Size: f.file.Size, MtimeNs: f.file.MtimeNs, FileID: f.file.FileID}
	u.mu.Lock()
	for i, of := range u.files {
		if of.path == f.path && of.stat == stat {
			of.refs++
			of.used = time.Now()
			u.files = append(append(u.files[:i:i], u.files[i+1:]...), of)
			u.mu.Unlock()
			return of, nil
		}
	}
	u.mu.Unlock()
	h, err := openShared(f.path)
	if err != nil {
		return nil, err
	}
	of := &openFile{path: f.path, stat: stat, f: h, refs: 1, used: time.Now()}
	u.mu.Lock()
	u.files = append(u.files, of)
	u.closeIdleLocked(time.Now())
	u.mu.Unlock()
	return of, nil
}

// closeIdleLocked closes unused handles beyond the limit (least recently
// used first) and those unused for a while.
func (u *Uploader) closeIdleLocked(now time.Time) {
	for i := 0; i < len(u.files); {
		old := u.files[i]
		if old.refs == 0 && (len(u.files) > openFiles || now.Sub(old.used) > openIdle) {
			old.f.Close()
			u.files = append(u.files[:i], u.files[i+1:]...)
			continue
		}
		i++
	}
}

func (u *Uploader) release(of *openFile) {
	u.mu.Lock()
	of.refs--
	u.mu.Unlock()
}

// Close closes the cached file handles.
func (u *Uploader) Close() {
	u.mu.Lock()
	defer u.mu.Unlock()
	for _, of := range u.files {
		of.f.Close()
	}
	u.files = nil
}

// begin lists a request as (part of) an upload; end must follow.
func (u *Uploader) begin(p identity.PeerID, f found) *upload {
	var k uploadKey
	k.peer, k.size = p, f.file.Size
	copy(k.hash[:], f.file.RootHash)
	now := time.Now()
	u.mu.Lock()
	defer u.mu.Unlock()
	up := u.uploads[k]
	if up == nil || !up.activeLocked(now) {
		up = &upload{Upload: Upload{Peer: p, RootHash: k.hash, Size: k.size, StartedAt: now}}
		u.uploads[k] = up
	}
	up.Name = path.Base(f.file.RelPath)
	up.ShareID, up.RelPath = f.share.ID, f.file.RelPath
	up.Partial = f.partial != nil
	up.LastActive = now
	up.serving++
	return up
}

func (u *Uploader) end(up *upload) {
	u.mu.Lock()
	defer u.mu.Unlock()
	up.serving--
	up.LastActive = time.Now()
}

// failed unlists an upload whose file can't be read, if nothing was sent.
func (u *Uploader) failed(up *upload) {
	u.mu.Lock()
	defer u.mu.Unlock()
	k := uploadKey{peer: up.Peer, hash: up.RootHash, size: up.Size}
	if up.Bytes == 0 && up.serving == 1 && u.uploads[k] == up {
		delete(u.uploads, k)
	}
}

// sent counts bytes sent.
func (u *Uploader) sent(up *upload, n int64) {
	if u.opts.Sent != nil {
		u.opts.Sent(int(n))
	}
	now := time.Now()
	up.speed.add(now, n)
	u.mu.Lock()
	defer u.mu.Unlock()
	up.Bytes += n
	up.LastActive = now
}

// activeLocked: a request is being served, which may take minutes on a slow
// line, or was until recently.
func (up *upload) activeLocked(now time.Time) bool {
	return up.serving > 0 || now.Sub(up.LastActive) <= uploadIdle
}

// Uploads lists current uploads and those that finished recently, newest
// first.
func (u *Uploader) Uploads() []Upload {
	now := time.Now()
	u.mu.Lock()
	defer u.mu.Unlock()
	u.closeIdleLocked(now)
	out := make([]Upload, 0, len(u.uploads))
	for k, up := range u.uploads {
		active := up.activeLocked(now)
		if !active && (up.Bytes == 0 || now.Sub(up.LastActive) > uploadKeep) {
			delete(u.uploads, k)
			continue
		}
		v := up.Upload
		if v.Active = active; active {
			v.BytesPerSec = up.speed.rate(now)
		}
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].StartedAt.After(out[j].StartedAt) })
	return out
}

// Forget drops a removed friend's uploads from the list.
func (u *Uploader) Forget(p identity.PeerID) {
	u.mu.Lock()
	defer u.mu.Unlock()
	for k := range u.uploads {
		if k.peer == p {
			delete(u.uploads, k)
		}
	}
}

// deadlineWriter gives each write ioTimeout.
type deadlineWriter struct{ st *quic.Stream }

func (w deadlineWriter) Write(b []byte) (int, error) {
	w.st.SetWriteDeadline(time.Now().Add(ioTimeout))
	return w.st.Write(b)
}
