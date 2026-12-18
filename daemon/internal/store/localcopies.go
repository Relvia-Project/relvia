// SPDX-License-Identifier: GPL-3.0-or-later

package store

import (
	"context"
	"strings"
)

// ContentKey identifies a file's content: its root hash and size.
type ContentKey struct {
	Hash [32]byte
	Size int64
}

// LocalCopy is a file with some content in one of our own shares.
type LocalCopy struct {
	ShareID   int64
	ShareName string
	RelPath   string // '/'-separated, within the share
}

// localCopiesBatch keeps each query well under SQLite's parameter limit.
const localCopiesBatch = 400

// LocalCopies finds our own copy of each content, if any: so the GUI can
// mark friends' files we already have. With several copies it picks the
// first by share and path.
func (s *Store) LocalCopies(ctx context.Context, keys []ContentKey) (map[ContentKey]LocalCopy, error) {
	out := make(map[ContentKey]LocalCopy)
	for start := 0; start < len(keys); start += localCopiesBatch {
		batch := keys[start:min(start+localCopiesBatch, len(keys))]
		var q strings.Builder
		q.WriteString(`SELECT f.root_hash, f.size, f.share_id, s.name, f.rel_path
			FROM files f JOIN shares s ON s.id = f.share_id
			WHERE (f.root_hash, f.size) IN (VALUES `)
		args := make([]any, 0, 2*len(batch))
		for i, k := range batch {
			if i > 0 {
				q.WriteString(",")
			}
			q.WriteString("(?,?)")
			args = append(args, k.Hash[:], k.Size)
		}
		q.WriteString(`) ORDER BY f.share_id, f.rel_path`)
		if err := s.localCopies(ctx, q.String(), args, out); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (s *Store) localCopies(ctx context.Context, query string, args []any, out map[ContentKey]LocalCopy) error {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var hash []byte
		var k ContentKey
		var c LocalCopy
		if err := rows.Scan(&hash, &k.Size, &c.ShareID, &c.ShareName, &c.RelPath); err != nil {
			return err
		}
		if len(hash) != len(k.Hash) {
			continue
		}
		copy(k.Hash[:], hash)
		if _, ok := out[k]; !ok {
			out[k] = c
		}
	}
	return rows.Err()
}
