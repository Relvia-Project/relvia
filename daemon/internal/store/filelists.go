// SPDX-License-Identifier: GPL-3.0-or-later

package store

import (
	"context"
	"database/sql"
	"errors"
	"path"
	"strconv"
	"strings"
	"time"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/identity"
)

// --- Our own list, as served to friends -------------------------------------

// ListFile is one file in a file list.
type ListFile struct {
	Name     string
	Size     int64
	Mtime    int64 // Unix seconds
	RootHash []byte
}

// ListDir is one folder's part of a file list: its files (all of them in a
// snapshot, the changed ones in a delta) and, in a delta, removed names.
type ListDir struct {
	ShareID int64
	Dir     string
	Files   []ListFile
	Removed []string
}

const tombstoneFloorKey = "index_tombstone_floor"

// TombstoneFloor is the oldest revision deltas can start from: removals at
// or before it were pruned.
func (s *Store) TombstoneFloor(ctx context.Context) (int64, error) {
	v, ok, err := s.Setting(ctx, tombstoneFloorKey)
	if err != nil || !ok {
		return 0, err
	}
	return strconv.ParseInt(v, 10, 64)
}

// PruneTombstones keeps the newest keep removal records and raises the
// floor past the rest.
func (s *Store) PruneTombstones(ctx context.Context, keep int) error {
	var n int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM removed_files`).Scan(&n); err != nil {
		return err
	}
	if n <= keep {
		return nil
	}
	return s.tx(ctx, func(tx *sql.Tx) error {
		var cut int64
		if err := tx.QueryRowContext(ctx,
			`SELECT rev FROM removed_files ORDER BY rev DESC LIMIT 1 OFFSET ?`, keep).Scan(&cut); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM removed_files WHERE rev <= ?`, cut); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx,
			`INSERT INTO settings (key, value) VALUES (?, ?)
			 ON CONFLICT(key) DO UPDATE SET value = MAX(CAST(value AS INTEGER), excluded.value)`,
			tombstoneFloorKey, cut)
		return err
	})
}

// exportPage is how many rows one query of ExportList reads.
const exportPage = 5000

func inList(ids []int64) string {
	parts := make([]string, len(ids))
	for i, id := range ids {
		parts[i] = strconv.FormatInt(id, 10)
	}
	return "(" + strings.Join(parts, ",") + ")"
}

// ExportList streams the files of the given shares changed after revision
// since (0: all of them), folder by folder, and then, for a delta, the
// removals. Rows are read in pages without holding a transaction, so a
// file changed meanwhile may be sent in its new state; callers record the
// revision read before calling, and the next delta repeats such changes.
func (s *Store) ExportList(ctx context.Context, shares []int64, since int64, fn func(ListDir) error) error {
	if len(shares) == 0 {
		return nil
	}
	in := inList(shares)
	var cur ListDir
	flush := func() error {
		if len(cur.Files) == 0 && len(cur.Removed) == 0 {
			return nil
		}
		err := fn(cur)
		cur = ListDir{}
		return err
	}
	type key struct {
		share int64
		path  string
	}
	var last key
	for first := true; ; first = false {
		q := `SELECT share_id, rel_path, size, mtime_ns, root_hash FROM files
		      WHERE share_id IN ` + in + ` AND rev > ?`
		args := []any{since}
		if !first {
			q += ` AND (share_id > ? OR (share_id = ? AND rel_path > ?))`
			args = append(args, last.share, last.share, last.path)
		}
		q += ` ORDER BY share_id, rel_path LIMIT ?`
		args = append(args, exportPage)
		rows, err := s.db.QueryContext(ctx, q, args...)
		if err != nil {
			return err
		}
		n := 0
		for rows.Next() {
			var f ListFile
			var mtimeNs int64
			if err := rows.Scan(&last.share, &last.path, &f.Size, &mtimeNs, &f.RootHash); err != nil {
				rows.Close()
				return err
			}
			n++
			f.Mtime = mtimeNs / int64(time.Second)
			dir, name := ParentDir(last.path), path.Base(last.path)
			f.Name = name
			if cur.ShareID != last.share || cur.Dir != dir {
				if err := flush(); err != nil {
					rows.Close()
					return err
				}
				cur = ListDir{ShareID: last.share, Dir: dir}
			}
			cur.Files = append(cur.Files, f)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		if n < exportPage {
			break
		}
	}
	if err := flush(); err != nil {
		return err
	}
	if since == 0 {
		return nil
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT share_id, rel_path FROM removed_files WHERE share_id IN `+in+` AND rev > ?
		 ORDER BY share_id, rel_path`, since)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var share int64
		var p string
		if err := rows.Scan(&share, &p); err != nil {
			return err
		}
		dir := ParentDir(p)
		if cur.ShareID != share || cur.Dir != dir {
			if err := flush(); err != nil {
				return err
			}
			cur = ListDir{ShareID: share, Dir: dir}
		}
		cur.Removed = append(cur.Removed, path.Base(p))
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return flush()
}

// --- Friends' lists -----------------------------------------------------------

// RemoteList is what we know about a friend's file list.
type RemoteList struct {
	Peer     identity.PeerID
	View     []byte // empty: no complete copy
	Revision int64
	SyncedAt time.Time
	// Gen is the generation of remote_files in use. A full snapshot is
	// staged under another one (StageRemoteChanges) and FinishRemoteList
	// switches to it.
	Gen int64
}

// RemoteShare is a folder a friend shares with us.
type RemoteShare struct {
	ID   int64
	Name string
}

// RemoteFile is one file in a friend's list.
type RemoteFile struct {
	ShareID  int64
	Dir      string
	Name     string
	Size     int64
	Mtime    int64
	RootHash []byte
}

// liveGen is the generation of a friend's files in use (0 before any
// completed sync), for a query whose remote_files row is f.
const liveGen = `COALESCE((SELECT gen FROM remote_lists l WHERE l.peer_id = f.peer_id), 0)`

// RemoteList returns the stored state of a friend's list (zero if none).
func (s *Store) RemoteList(ctx context.Context, peer identity.PeerID) (RemoteList, error) {
	l := RemoteList{Peer: peer}
	var synced int64
	err := s.db.QueryRowContext(ctx,
		`SELECT view, revision, synced_at, gen FROM remote_lists WHERE peer_id = ?`, peer[:]).
		Scan(&l.View, &l.Revision, &synced, &l.Gen)
	if errors.Is(err, sql.ErrNoRows) {
		return l, nil
	}
	if synced > 0 {
		l.SyncedAt = time.Unix(synced, 0)
	}
	return l, err
}

// RemoteLists returns every stored list state.
func (s *Store) RemoteLists(ctx context.Context) ([]RemoteList, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT peer_id, view, revision, synced_at, gen FROM remote_lists`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []RemoteList
	for rows.Next() {
		var l RemoteList
		var p []byte
		var synced int64
		if err := rows.Scan(&p, &l.View, &l.Revision, &synced, &l.Gen); err != nil {
			return nil, err
		}
		l.Peer = peerID(p)
		if synced > 0 {
			l.SyncedAt = time.Unix(synced, 0)
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// RemoteShares returns the folders a friend shares with us.
func (s *Store) RemoteShares(ctx context.Context, peer identity.PeerID) ([]RemoteShare, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT share_id, name FROM remote_shares WHERE peer_id = ? ORDER BY share_id`, peer[:])
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []RemoteShare
	for rows.Next() {
		var sh RemoteShare
		if err := rows.Scan(&sh.ID, &sh.Name); err != nil {
			return nil, err
		}
		out = append(out, sh)
	}
	return out, rows.Err()
}

// RemoteFiles calls fn for every file in a friend's list (the generation
// in use).
func (s *Store) RemoteFiles(ctx context.Context, peer identity.PeerID, fn func(RemoteFile) error) error {
	rows, err := s.db.QueryContext(ctx,
		`SELECT share_id, dir, name, size, mtime, root_hash FROM remote_files f
		 WHERE peer_id = ? AND gen = `+liveGen, peer[:])
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var f RemoteFile
		if err := rows.Scan(&f.ShareID, &f.Dir, &f.Name, &f.Size, &f.Mtime, &f.RootHash); err != nil {
			return err
		}
		if err := fn(f); err != nil {
			return err
		}
	}
	return rows.Err()
}

// NetworkSize counts the files in our shares and in every friend's list (the
// generations in use), and their bytes. Files with the same content count
// once. It reads both content indexes in full: about a second per million
// files, more on a slow disk.
func (s *Store) NetworkSize(ctx context.Context) (files, bytes int64, err error) {
	err = s.db.QueryRowContext(ctx,
		`SELECT COUNT(*), COALESCE(SUM(size), 0) FROM (
		   SELECT root_hash, size FROM remote_files f WHERE gen = `+liveGen+`
		   UNION
		   SELECT root_hash, size FROM files)`).Scan(&files, &bytes)
	return files, bytes, err
}

// ClearRemoteList forgets a friend's list, every generation of it (when
// they're removed). The stored view is cleared, so the next sync fetches
// it in full.
func (s *Store) ClearRemoteList(ctx context.Context, peer identity.PeerID) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		for _, q := range []string{
			`DELETE FROM remote_files WHERE peer_id = ?`,
			`DELETE FROM remote_shares WHERE peer_id = ?`,
			`DELETE FROM remote_lists WHERE peer_id = ?`,
		} {
			if _, err := tx.ExecContext(ctx, q, peer[:]); err != nil {
				return err
			}
		}
		return nil
	})
}

// dropGensBatch is how many rows one transaction of DropRemoteGens
// deletes, so a big list doesn't hold the write lock for long.
const dropGensBatch = 20_000

// DropRemoteGens deletes a friend's files of every generation but keep: a
// replaced one (lower; generations only grow), or a snapshot that was
// never completed (higher). Each side is a range of the primary key, so
// nothing is scanned when there's nothing to delete.
func (s *Store) DropRemoteGens(ctx context.Context, peer identity.PeerID, keep int64) error {
	for _, side := range []string{"<", ">"} {
		q := `DELETE FROM remote_files WHERE peer_id = ? AND (gen, share_id, dir, name) IN (
		        SELECT gen, share_id, dir, name FROM remote_files WHERE peer_id = ? AND gen ` + side + ` ? LIMIT ?)`
		for {
			var n int64
			err := s.tx(ctx, func(tx *sql.Tx) error {
				res, err := tx.ExecContext(ctx, q, peer[:], peer[:], keep, dropGensBatch)
				if err != nil {
					return err
				}
				n, err = res.RowsAffected()
				return err
			})
			if err != nil {
				return err
			}
			if n < dropGensBatch {
				break
			}
		}
	}
	return nil
}

// RemoteChange is one change to a friend's list: a file added or updated,
// or (Removed) a file gone.
type RemoteChange struct {
	RemoteFile
	Removed bool
}

// ApplyRemoteChanges writes a batch of changes to a friend's list (the
// generation in use) in one transaction.
func (s *Store) ApplyRemoteChanges(ctx context.Context, peer identity.PeerID, changes []RemoteChange) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		live, _, err := liveRemoteGen(ctx, tx, peer)
		if err != nil {
			return err
		}
		return s.applyRemoteChanges(ctx, tx, peer, live, changes)
	})
}

// StageRemoteChanges writes a batch of a full snapshot under generation
// gen, which isn't used until FinishRemoteList switches to it.
func (s *Store) StageRemoteChanges(ctx context.Context, peer identity.PeerID, gen int64, changes []RemoteChange) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		return s.applyRemoteChanges(ctx, tx, peer, gen, changes)
	})
}

// liveRemoteGen returns the generation of a friend's files in use, and
// whether we ever had a complete list from them.
func liveRemoteGen(ctx context.Context, tx *sql.Tx, peer identity.PeerID) (gen int64, ok bool, err error) {
	err = tx.QueryRowContext(ctx, `SELECT gen FROM remote_lists WHERE peer_id = ?`, peer[:]).Scan(&gen)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	return gen, err == nil, err
}

func (s *Store) applyRemoteChanges(ctx context.Context, tx *sql.Tx, peer identity.PeerID, gen int64,
	changes []RemoteChange) error {
	live, known, err := liveRemoteGen(ctx, tx, peer)
	if err != nil {
		return err
	}
	// Nothing in someone's first list is new.
	var now int64
	if known {
		now = s.now().Unix()
	}
	// first_seen (see NewFiles): a path we knew keeps its time, also when a
	// full snapshot repeats it or its content changed. One we didn't takes
	// that of the same content elsewhere in the list: the file was moved or
	// renamed (a delta lists new files before the removed ones). Empty files
	// all have the same content, which says nothing.
	put, err := tx.PrepareContext(ctx,
		`INSERT INTO remote_files (peer_id, gen, share_id, dir, name, size, mtime, root_hash, first_seen)
		 VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, CASE WHEN ?9 = 0 THEN 0 ELSE COALESCE(
		   (SELECT first_seen FROM remote_files
		    WHERE peer_id = ?1 AND gen = ?10 AND share_id = ?3 AND dir = ?4 AND name = ?5),
		   (SELECT first_seen FROM remote_files INDEXED BY remote_files_content
		    WHERE root_hash = ?8 AND size = ?6 AND ?6 > 0 AND peer_id = ?1 AND gen = ?10 LIMIT 1),
		   ?9) END)
		 ON CONFLICT (peer_id, gen, share_id, dir, name) DO UPDATE SET size = excluded.size,
		   mtime = excluded.mtime, root_hash = excluded.root_hash`)
	if err != nil {
		return err
	}
	defer put.Close()
	del, err := tx.PrepareContext(ctx,
		`DELETE FROM remote_files WHERE peer_id = ? AND gen = ? AND share_id = ? AND dir = ? AND name = ?`)
	if err != nil {
		return err
	}
	defer del.Close()
	for _, c := range changes {
		if c.Removed {
			_, err = del.ExecContext(ctx, peer[:], gen, c.ShareID, c.Dir, c.Name)
		} else {
			_, err = put.ExecContext(ctx, peer[:], gen, c.ShareID, c.Dir, c.Name, c.Size, c.Mtime, c.RootHash, now, live)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// FinishRemoteList records a completed sync: the list's view, revision,
// shares and generation, which becomes the one in use. Files of shares no
// longer listed are dropped from it. Other generations stay until
// DropRemoteGens.
func (s *Store) FinishRemoteList(ctx context.Context, l RemoteList, shares []RemoteShare) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM remote_shares WHERE peer_id = ?`, l.Peer[:]); err != nil {
			return err
		}
		ids := make([]int64, 0, len(shares))
		for _, sh := range shares {
			ids = append(ids, sh.ID)
			if _, err := tx.ExecContext(ctx,
				`INSERT OR REPLACE INTO remote_shares (peer_id, share_id, name) VALUES (?, ?, ?)`,
				l.Peer[:], sh.ID, sh.Name); err != nil {
				return err
			}
		}
		q := `DELETE FROM remote_files WHERE peer_id = ? AND gen = ?`
		if len(ids) > 0 {
			q += ` AND share_id NOT IN ` + inList(ids)
		}
		if _, err := tx.ExecContext(ctx, q, l.Peer[:], l.Gen); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx,
			`INSERT INTO remote_lists (peer_id, view, revision, synced_at, gen) VALUES (?, ?, ?, ?, ?)
			 ON CONFLICT(peer_id) DO UPDATE SET view = excluded.view, revision = excluded.revision,
			   synced_at = excluded.synced_at, gen = excluded.gen`,
			l.Peer[:], l.View, l.Revision, l.SyncedAt.Unix(), l.Gen)
		return err
	})
}
