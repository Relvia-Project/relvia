// SPDX-License-Identifier: GPL-3.0-or-later

package transfer

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/quic-go/quic-go"
	"github.com/zeebo/blake3"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/identity"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/index"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/peer"
	"git.drakia.xyz/Relvia/relvia/daemon/proto"
)

// Feature is announced in Hello by peers that serve hash lists and chunks.
const Feature = "transfer/1"

const (
	// ioTimeout bounds each read or write of a request or reply.
	ioTimeout = 30 * time.Second
	// streamDone resets the unused direction of a finished stream.
	streamDone quic.StreamErrorCode = 0
	// streamFailed resets a stream after an error.
	streamFailed quic.StreamErrorCode = 3
)

// Errors a source can answer with.
var (
	ErrNotFound    = errors.New("the friend no longer shares this file")
	ErrBusy        = errors.New("the friend is busy")
	ErrUnavailable = errors.New("the friend's copy changed or can't be read")
	// ErrMissingChunk means a friend with part of the file lacks the chunk.
	ErrMissingChunk = errors.New("the friend doesn't have that part of the file yet")
	// ErrBadData means a source sent data that didn't match its hash.
	ErrBadData = errors.New("received data doesn't match its hash")
	// ErrTooLarge refuses a file over index.MaxFileSize.
	ErrTooLarge = errors.New("files over 1 TiB can't be downloaded")
)

func statusErr(st pb.TransferStatus) error {
	switch st {
	case pb.TransferStatus_TRANSFER_OK:
		return nil
	case pb.TransferStatus_TRANSFER_NOT_FOUND:
		return ErrNotFound
	case pb.TransferStatus_TRANSFER_BUSY:
		return ErrBusy
	case pb.TransferStatus_TRANSFER_MISSING_CHUNK:
		return ErrMissingChunk
	}
	return ErrUnavailable
}

// Peers is the part of the peer manager transfers use.
type Peers interface {
	OpenStream(ctx context.Context, id identity.PeerID) (*quic.Stream, error)
	Send(id identity.PeerID, env *pb.Envelope) error
	HasFeature(id identity.PeerID, feature string) bool
	Online() []identity.PeerID
	RTT(id identity.PeerID) time.Duration
}

// request opens a stream to a friend, sends one request frame and reads
// the reply frame. The caller reads any bytes that follow and must close
// the stream.
func request(ctx context.Context, peers Peers, p identity.PeerID, env *pb.Envelope) (*quic.Stream, *pb.Envelope, error) {
	st, err := peers.OpenStream(ctx, p)
	if err != nil {
		return nil, nil, err
	}
	stop := context.AfterFunc(ctx, func() {
		st.CancelRead(streamFailed)
		st.CancelWrite(streamFailed)
	})
	fail := func(err error) (*quic.Stream, *pb.Envelope, error) {
		stop()
		st.CancelRead(streamFailed)
		st.CancelWrite(streamFailed)
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		return nil, nil, err
	}
	st.SetWriteDeadline(time.Now().Add(ioTimeout))
	if err := peer.WriteFrame(st, env); err != nil {
		return fail(err)
	}
	st.Close() // nothing more to send
	st.SetReadDeadline(time.Now().Add(ioTimeout))
	reply, err := peer.ReadFrame(st)
	if err != nil {
		return fail(err)
	}
	stop()
	return st, reply, nil
}

// finish releases a stream whose reply was read completely.
func finish(st *quic.Stream) {
	st.CancelRead(streamDone)
}

// fetchHashes asks a friend for a file's chunk hashes and checks them
// against the root hash.
func fetchHashes(ctx context.Context, peers Peers, p identity.PeerID, root []byte, size int64) ([]byte, error) {
	st, reply, err := request(ctx, peers, p, &pb.Envelope{Msg: &pb.Envelope_HashListRequest{
		HashListRequest: &pb.HashListRequest{RootHash: root, Size: uint64(size)}}})
	if err != nil {
		return nil, err
	}
	defer finish(st)
	r := reply.GetHashListReply()
	if r == nil {
		return nil, errors.New("unexpected reply to a hash list request")
	}
	if err := statusErr(r.Status); err != nil {
		return nil, err
	}
	if r.ChunkSize != index.ChunkSize {
		return nil, fmt.Errorf("unsupported chunk size %d", r.ChunkSize)
	}
	if size < 0 || size > index.MaxFileSize {
		return nil, ErrTooLarge
	}
	hashes := make([]byte, index.ChunkCount(size)*index.HashSize)
	if err := readFull(ctx, st, hashes, nil, nil); err != nil {
		return nil, err
	}
	if string(index.RootHash(size, hashes)) != string(root) {
		return nil, ErrBadData
	}
	return hashes, nil
}

// fetchChunk downloads chunk i into buf (which must be the chunk's length),
// within the speed limits, and checks it against its hash. got (if not nil)
// is told of the bytes as they come.
func fetchChunk(ctx context.Context, peers Peers, limits *Limits, p identity.PeerID, root []byte, size int64,
	i int64, buf []byte, want []byte, got func(n int)) error {
	st, reply, err := request(ctx, peers, p, &pb.Envelope{Msg: &pb.Envelope_ChunkRequest{
		ChunkRequest: &pb.ChunkRequest{RootHash: root, Size: uint64(size), Index: uint64(i)}}})
	if err != nil {
		return err
	}
	defer finish(st)
	r := reply.GetChunkReply()
	if r == nil {
		return errors.New("unexpected reply to a chunk request")
	}
	if err := statusErr(r.Status); err != nil {
		return err
	}
	wait := func(n int) error { return limits.wait(ctx, p, false, n) }
	if err := readFull(ctx, st, buf, wait, got); err != nil {
		return err
	}
	if sum := blake3.Sum256(buf); string(sum[:]) != string(want) {
		return ErrBadData
	}
	return nil
}

// readFull reads len(buf) bytes, giving each read ioTimeout. If wait is
// set, it's called for each piece before reading it (speed limits), and got
// after each read.
func readFull(ctx context.Context, st *quic.Stream, buf []byte, wait func(n int) error, got func(n int)) error {
	stop := context.AfterFunc(ctx, func() { st.CancelRead(streamFailed) })
	defer stop()
	end := len(buf) // allowed so far
	if wait != nil {
		end = 0
	}
	for off := 0; off < len(buf); {
		if off >= end {
			next := min(len(buf), off+piece)
			if err := wait(next - off); err != nil {
				return err
			}
			end = next
		}
		st.SetReadDeadline(time.Now().Add(ioTimeout))
		n, err := st.Read(buf[off:end])
		off += n
		if got != nil && n > 0 {
			got(n)
		}
		if err != nil {
			if off == len(buf) && errors.Is(err, io.EOF) {
				break
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if errors.Is(err, io.EOF) {
				return io.ErrUnexpectedEOF
			}
			return err
		}
	}
	return nil
}

// chunkLen is the length of chunk i of a file.
func chunkLen(size, i int64) int {
	return int(min(index.ChunkSize, size-i*index.ChunkSize))
}
