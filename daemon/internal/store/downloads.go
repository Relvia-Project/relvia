// SPDX-License-Identifier: GPL-3.0-or-later

package store

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"time"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/identity"
)

// Download states as stored. A running download is stored as queued, so
// it is queued again after a restart.
const (
	DownloadQueued    = "queued"
	DownloadPaused    = "paused"
	DownloadCompleted = "completed"
	DownloadFailed    = "failed"
)

// Download is one file being (or that was) downloaded.
type Download struct {
	ID       int64
	GroupID  int64 // 0 unless part of a folder download
	RootHash []byte
	Size     int64
	Name     string // as the friend named it
	RelDir   string // '/'-separated folder within a folder download
	Dir      string // absolute folder the file goes to
	PartPath string // where it is assembled
	Source   identity.PeerID
	State    string
	Position int64 // queue order, lowest first
	// Sequential fetches chunks in order, so the start of a media file
	// can be played before it finishes.
	Sequential bool
	// HasHashes says the chunk hashes were fetched (load them with
	// DownloadHashes).
	HasHashes   bool
	Have        []byte // bitfield of verified chunks (nil: none yet)
	DoneBytes   int64
	Path        string // the final path once completed
	Error       string
	AddedAt     time.Time
	CompletedAt time.Time
}

// DownloadGroup is a folder download.
type DownloadGroup struct {
	ID      int64
	Name    string
	Dir     string // where the folder itself was created
	AddedAt time.Time
}

// AddDownloads stores new downloads at the end of the queue, in a new
// group if group is non-nil. IDs, positions and the group ID are filled in.
func (s *Store) AddDownloads(ctx context.Context, group *DownloadGroup, dls []Download) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		var gid int64
		if group != nil {
			res, err := tx.ExecContext(ctx, `INSERT INTO download_groups (name, dir, added_at) VALUES (?, ?, ?)`,
				group.Name, group.Dir, group.AddedAt.Unix())
			if err != nil {
				return err
			}
			if gid, err = res.LastInsertId(); err != nil {
				return err
			}
			group.ID = gid
		}
		var pos int64
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(position), 0) FROM downloads`).Scan(&pos); err != nil {
			return err
		}
		for i := range dls {
			d := &dls[i]
			pos++
			d.Position, d.GroupID = pos, gid
			if d.State == "" {
				d.State = DownloadQueued
			}
			res, err := tx.ExecContext(ctx,
				`INSERT INTO downloads (group_id, root_hash, size, name, rel_dir, dir, part_path, source, state,
				   position, sequential, added_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				gid, d.RootHash, d.Size, d.Name, d.RelDir, d.Dir, d.PartPath, d.Source[:], d.State, d.Position,
				d.Sequential, d.AddedAt.Unix())
			if err != nil {
				return err
			}
			if d.ID, err = res.LastInsertId(); err != nil {
				return err
			}
		}
		return nil
	})
}

// Downloads returns every download in queue order (without chunk hashes).
func (s *Store) Downloads(ctx context.Context) ([]Download, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, group_id, root_hash, size, name, rel_dir, dir, part_path, source, state, position, sequential,
		   chunk_hashes IS NOT NULL, have, done_bytes, path, error, added_at, completed_at
		 FROM downloads ORDER BY position`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Download
	for rows.Next() {
		var d Download
		var src []byte
		var added, completed int64
		if err := rows.Scan(&d.ID, &d.GroupID, &d.RootHash, &d.Size, &d.Name, &d.RelDir, &d.Dir, &d.PartPath,
			&src, &d.State, &d.Position, &d.Sequential, &d.HasHashes, &d.Have, &d.DoneBytes, &d.Path, &d.Error, &added,
			&completed); err != nil {
			return nil, err
		}
		d.Source = peerID(src)
		d.AddedAt = time.Unix(added, 0)
		if completed != 0 {
			d.CompletedAt = time.Unix(completed, 0)
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// DownloadGroups returns every folder download.
func (s *Store) DownloadGroups(ctx context.Context) ([]DownloadGroup, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, name, dir, added_at FROM download_groups ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []DownloadGroup
	for rows.Next() {
		var g DownloadGroup
		var added int64
		if err := rows.Scan(&g.ID, &g.Name, &g.Dir, &added); err != nil {
			return nil, err
		}
		g.AddedAt = time.Unix(added, 0)
		out = append(out, g)
	}
	return out, rows.Err()
}

// DownloadHashes returns a download's verified chunk hashes (nil if not
// fetched yet).
func (s *Store) DownloadHashes(ctx context.Context, id int64) ([]byte, error) {
	var h []byte
	err := s.db.QueryRowContext(ctx, `SELECT chunk_hashes FROM downloads WHERE id = ?`, id).Scan(&h)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return h, err
}

// SetDownloadHashes stores a download's verified chunk hashes.
func (s *Store) SetDownloadHashes(ctx context.Context, id int64, hashes []byte) error {
	_, err := s.db.ExecContext(ctx, `UPDATE downloads SET chunk_hashes = ? WHERE id = ?`, hashes, id)
	return err
}

// SaveDownloadProgress stores the verified-chunk bitfield.
func (s *Store) SaveDownloadProgress(ctx context.Context, id int64, have []byte, doneBytes int64) error {
	_, err := s.db.ExecContext(ctx, `UPDATE downloads SET have = ?, done_bytes = ? WHERE id = ?`, have, doneBytes, id)
	return err
}

// SetDownloadState stores the state and error message of downloads, in one
// transaction.
func (s *Store) SetDownloadState(ctx context.Context, ids []int64, state, errMsg string) error {
	return s.updateEach(ctx, ids, `UPDATE downloads SET state = ?, error = ? WHERE id = ?`, state, errMsg)
}

// SetDownloadSequential switches in-order fetching on or off, in one
// transaction.
func (s *Store) SetDownloadSequential(ctx context.Context, ids []int64, on bool) error {
	return s.updateEach(ctx, ids, `UPDATE downloads SET sequential = ? WHERE id = ?`, on)
}

// updateEach runs a statement for each ID, its last argument, in one
// transaction: with one for each, thousands take long on a slow disk.
func (s *Store) updateEach(ctx context.Context, ids []int64, query string, args ...any) error {
	if len(ids) == 0 {
		return nil
	}
	return s.tx(ctx, func(tx *sql.Tx) error {
		st, err := tx.PrepareContext(ctx, query)
		if err != nil {
			return err
		}
		defer st.Close()
		args := append(slices.Clone(args), nil)
		for _, id := range ids {
			args[len(args)-1] = id
			if _, err := st.ExecContext(ctx, args...); err != nil {
				return err
			}
		}
		return nil
	})
}

// SetDownloadPartPath changes where a download is assembled.
func (s *Store) SetDownloadPartPath(ctx context.Context, id int64, partPath string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE downloads SET part_path = ? WHERE id = ?`, partPath, id)
	return err
}

// CompleteDownload records a finished download and where it went. The
// chunk hashes and bitfield are no longer needed and are dropped.
func (s *Store) CompleteDownload(ctx context.Context, id int64, path string, at time.Time) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE downloads SET state = ?, path = ?, completed_at = ?, error = '', chunk_hashes = NULL, have = NULL,
		   done_bytes = size WHERE id = ?`, DownloadCompleted, path, at.Unix(), id)
	return err
}

// SetDownloadPositions renumbers the queue: ids in their new order.
func (s *Store) SetDownloadPositions(ctx context.Context, ids []int64) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		for i, id := range ids {
			if _, err := tx.ExecContext(ctx, `UPDATE downloads SET position = ? WHERE id = ?`, i+1, id); err != nil {
				return err
			}
		}
		return nil
	})
}

// DeleteDownloads removes downloads, and groups left empty.
func (s *Store) DeleteDownloads(ctx context.Context, ids []int64) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		for _, id := range ids {
			if _, err := tx.ExecContext(ctx, `DELETE FROM downloads WHERE id = ?`, id); err != nil {
				return err
			}
		}
		_, err := tx.ExecContext(ctx,
			`DELETE FROM download_groups WHERE id NOT IN (SELECT DISTINCT group_id FROM downloads)`)
		return err
	})
}

// RemoteHolders lists the friends whose file lists have a file with this
// content (in the generation in use: not a snapshot still arriving).
func (s *Store) RemoteHolders(ctx context.Context, hash []byte, size int64) ([]identity.PeerID, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT DISTINCT peer_id FROM remote_files f WHERE root_hash = ? AND size = ? AND gen = `+liveGen,
		hash, size)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []identity.PeerID
	for rows.Next() {
		var p []byte
		if err := rows.Scan(&p); err != nil {
			return nil, err
		}
		out = append(out, peerID(p))
	}
	return out, rows.Err()
}

// ContentFiles returns our indexed files with this content (with their
// chunk hashes), oldest share first.
func (s *Store) ContentFiles(ctx context.Context, hash []byte, size int64) ([]IndexedFile, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT share_id, rel_path, size, mtime_ns, file_id, root_hash, chunk_hashes, rev FROM files
		 WHERE root_hash = ? AND size = ? ORDER BY share_id, rel_path`, hash, size)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []IndexedFile
	for rows.Next() {
		var f IndexedFile
		if err := rows.Scan(&f.ShareID, &f.RelPath, &f.Size, &f.MtimeNs, &f.FileID, &f.RootHash,
			&f.ChunkHashes, &f.Rev); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}
