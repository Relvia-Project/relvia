// SPDX-License-Identifier: GPL-3.0-or-later

// Package index scans shared folders, hashes their files into chunk lists
// and root hashes, and keeps the SQLite file index up to date.
package index

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"

	"github.com/zeebo/blake3"
)

// ChunkSize is the fixed chunk size of the content-addressing scheme.
const ChunkSize = 1 << 20

// HashSize is the size of a chunk hash and of a root hash.
const HashSize = 32

// MaxFileSize is the largest file that is shared or downloaded: 4 TiB,
// whose chunk hashes (128 MiB) are held in memory while it's hashed or
// downloaded. Bigger files aren't indexed, are dropped from friends'
// lists and refused as downloads, so a friend can't make us allocate
// absurd amounts by listing one.
const MaxFileSize = 1 << 42

// RootHash computes the file root hash: BLAKE3(size as uint64 LE ‖ chunk
// hashes).
func RootHash(size int64, chunkHashes []byte) []byte {
	h := blake3.New()
	var b [8]byte
	binary.LittleEndian.PutUint64(b[:], uint64(size))
	h.Write(b[:])
	h.Write(chunkHashes)
	return h.Sum(nil)
}

// ChunkCount returns the number of chunks in a file of the given size. An
// empty file has no chunks.
func ChunkCount(size int64) int64 {
	return (size + ChunkSize - 1) / ChunkSize
}

// ErrChanged is returned when a file's size changed while it was hashed.
var ErrChanged = errors.New("file changed while hashing")

// hasher hashes files: reads are sequential (kind to spinning disks) and
// chunks are hashed in parallel by up to cpu goroutines.
type hasher struct {
	cpu      int
	gate     *gate         // pause gate, checked before every chunk read
	progress func(n int64) // called with bytes read
	bufs     sync.Pool     // *[]byte of ChunkSize
}

func newHasher(cpu int, g *gate, progress func(int64)) *hasher {
	if cpu < 1 {
		cpu = 1
	}
	h := &hasher{cpu: cpu, gate: g, progress: progress}
	h.bufs.New = func() any { b := make([]byte, ChunkSize); return &b }
	return h
}

// hashFile returns the chunk hashes and root hash of the file at path,
// which must be size bytes long.
func (h *hasher) hashFile(ctx context.Context, path string, size int64) (root, chunks []byte, err error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	defer f.Close()

	n := ChunkCount(size)
	chunks = make([]byte, n*HashSize)
	type job struct {
		i   int64
		buf *[]byte
		len int
	}
	jobs := make(chan job, h.cpu)
	var wg sync.WaitGroup
	workers := h.cpu
	if int64(workers) > n {
		workers = int(n)
	}
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range jobs {
				sum := blake3.Sum256((*j.buf)[:j.len])
				copy(chunks[j.i*HashSize:], sum[:])
				h.bufs.Put(j.buf)
			}
		}()
	}

	var readErr error
	for i := int64(0); i < n; i++ {
		if err := h.gate.wait(ctx); err != nil {
			readErr = err
			break
		}
		want := ChunkSize
		if rem := size - i*ChunkSize; rem < int64(want) {
			want = int(rem)
		}
		buf := h.bufs.Get().(*[]byte)
		got, err := io.ReadFull(f, (*buf)[:want])
		if err != nil {
			h.bufs.Put(buf)
			if errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF) {
				err = ErrChanged
			}
			readErr = err
			break
		}
		if h.progress != nil {
			h.progress(int64(got))
		}
		jobs <- job{i: i, buf: buf, len: got}
	}
	close(jobs)
	wg.Wait()
	if readErr != nil {
		return nil, nil, readErr
	}
	// The file must not have grown either.
	var one [1]byte
	if k, _ := f.Read(one[:]); k != 0 {
		return nil, nil, ErrChanged
	}
	return RootHash(size, chunks), chunks, nil
}

// gate blocks callers while paused.
type gate struct {
	mu     sync.Mutex
	paused bool
	resume chan struct{}
}

func newGate() *gate { return &gate{resume: make(chan struct{})} }

func (g *gate) wait(ctx context.Context) error {
	g.mu.Lock()
	if !g.paused {
		g.mu.Unlock()
		return ctx.Err()
	}
	ch := g.resume
	g.mu.Unlock()
	select {
	case <-ch:
		return ctx.Err()
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (g *gate) setPaused(p bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if p == g.paused {
		return
	}
	g.paused = p
	if !p {
		close(g.resume)
		g.resume = make(chan struct{})
	}
}

func (g *gate) isPaused() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.paused
}

func errorf(format string, a ...any) error { return fmt.Errorf("index: "+format, a...) }
