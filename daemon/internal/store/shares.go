// SPDX-License-Identifier: GPL-3.0-or-later

package store

import (
	"context"
	"database/sql"
	"errors"
	"path"
	"strconv"
	"time"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/identity"
)

// Share is a shared folder.
type Share struct {
	ID         int64
	Path       string // absolute, in the daemon's OS form
	Name       string // display name shown to friends
	AllFriends bool   // visible to every friend; otherwise only to Friends
	Friends    []identity.PeerID
	Threads    int  // hashing threads for this share; 0 = automatic
	Watch      bool // watch for changes as they happen
	// RescanMinutes is how often the share is fully rescanned; 0 = the
	// daemon's default interval.
	RescanMinutes int
	CreatedAt     time.Time
}

// IndexedFile is one fully hashed file in a share.
type IndexedFile struct {
	ShareID     int64
	RelPath     string // '/'-separated, relative to the share root
	Size        int64
	MtimeNs     int64
	FileID      string // inode / file index where available, else ""
	RootHash    []byte
	ChunkHashes []byte // concatenated 32-byte chunk hashes
	Rev         int64
}

// FileStat is the part of an IndexedFile used to decide whether to rehash.
type FileStat struct {
	Size    int64
	MtimeNs int64
	FileID  string
}

const revisionKey = "index_revision"

// AddShare stores a new share and returns its ID. ErrExists if the path is
// already shared.
func (s *Store) AddShare(ctx context.Context, sh Share) (int64, error) {
	var id int64
	err := s.tx(ctx, func(tx *sql.Tx) error {
		var one int
		err := tx.QueryRowContext(ctx, `SELECT 1 FROM shares WHERE path = ?`, sh.Path).Scan(&one)
		if err == nil {
			return ErrExists
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		res, err := tx.ExecContext(ctx,
			`INSERT INTO shares (path, name, all_friends, threads, watch, rescan_minutes, created_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?)`,
			sh.Path, sh.Name, sh.AllFriends, sh.Threads, sh.Watch, sh.RescanMinutes, sh.CreatedAt.Unix())
		if err != nil {
			return err
		}
		if id, err = res.LastInsertId(); err != nil {
			return err
		}
		return setShareFriends(ctx, tx, id, sh.Friends)
	})
	return id, err
}

func setShareFriends(ctx context.Context, tx *sql.Tx, id int64, friends []identity.PeerID) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM share_friends WHERE share_id = ?`, id); err != nil {
		return err
	}
	for _, f := range friends {
		if _, err := tx.ExecContext(ctx,
			`INSERT OR IGNORE INTO share_friends (share_id, peer_id) VALUES (?, ?)`, id, f[:]); err != nil {
			return err
		}
	}
	return nil
}

// UpdateShare changes a share's name, visibility and thread count.
func (s *Store) UpdateShare(ctx context.Context, sh Share) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx,
			`UPDATE shares SET name = ?, all_friends = ?, threads = ?, watch = ?, rescan_minutes = ? WHERE id = ?`,
			sh.Name, sh.AllFriends, sh.Threads, sh.Watch, sh.RescanMinutes, sh.ID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrNotFound
		}
		return setShareFriends(ctx, tx, sh.ID, sh.Friends)
	})
}

// Shares returns every share, oldest first.
func (s *Store) Shares(ctx context.Context) ([]Share, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, path, name, all_friends, threads, watch, rescan_minutes, created_at FROM shares ORDER BY id`)
	if err != nil {
		return nil, err
	}
	var out []Share
	for rows.Next() {
		var sh Share
		var created int64
		if err := rows.Scan(&sh.ID, &sh.Path, &sh.Name, &sh.AllFriends, &sh.Threads, &sh.Watch,
			&sh.RescanMinutes, &created); err != nil {
			rows.Close()
			return nil, err
		}
		sh.CreatedAt = time.Unix(created, 0)
		sh.Friends = []identity.PeerID{}
		out = append(out, sh)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	frows, err := s.db.QueryContext(ctx, `SELECT share_id, peer_id FROM share_friends ORDER BY share_id`)
	if err != nil {
		return nil, err
	}
	defer frows.Close()
	for frows.Next() {
		var id int64
		var p []byte
		if err := frows.Scan(&id, &p); err != nil {
			return nil, err
		}
		for i := range out {
			if out[i].ID == id {
				out[i].Friends = append(out[i].Friends, peerID(p))
			}
		}
	}
	return out, frows.Err()
}

// Share returns one share.
func (s *Store) Share(ctx context.Context, id int64) (Share, error) {
	all, err := s.Shares(ctx)
	if err != nil {
		return Share{}, err
	}
	for _, sh := range all {
		if sh.ID == id {
			return sh, nil
		}
	}
	return Share{}, ErrNotFound
}

// DeleteShare removes a share and its files, recording tombstones.
func (s *Store) DeleteShare(ctx context.Context, id int64) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		rev, err := bumpRevision(ctx, tx)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT OR REPLACE INTO removed_files (share_id, rel_path, rev)
			 SELECT share_id, rel_path, ? FROM files WHERE share_id = ?`, rev, id); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `DELETE FROM shares WHERE id = ?`, id)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrNotFound
		}
		return nil
	})
}

// RemoveFriendFromShares drops a peer from every share's friend list.
func (s *Store) RemoveFriendFromShares(ctx context.Context, id identity.PeerID) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM share_friends WHERE peer_id = ?`, id[:])
	return err
}

// ShareFileStats returns the cached stat of every indexed file in a share,
// keyed by rel_path.
func (s *Store) ShareFileStats(ctx context.Context, shareID int64) (map[string]FileStat, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT rel_path, size, mtime_ns, file_id FROM files WHERE share_id = ?`, shareID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]FileStat{}
	for rows.Next() {
		var p string
		var st FileStat
		if err := rows.Scan(&p, &st.Size, &st.MtimeNs, &st.FileID); err != nil {
			return nil, err
		}
		out[p] = st
	}
	return out, rows.Err()
}

// PutFiles inserts or replaces indexed files in one transaction under a new
// revision, and returns that revision.
func (s *Store) PutFiles(ctx context.Context, files []IndexedFile) (int64, error) {
	var rev int64
	err := s.tx(ctx, func(tx *sql.Tx) error {
		var err error
		if rev, err = bumpRevision(ctx, tx); err != nil {
			return err
		}
		for _, f := range files {
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO files (share_id, rel_path, dir, size, mtime_ns, file_id, root_hash, chunk_hashes, rev)
				 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
				 ON CONFLICT(share_id, rel_path) DO UPDATE SET size = excluded.size,
				   mtime_ns = excluded.mtime_ns, file_id = excluded.file_id, root_hash = excluded.root_hash,
				   chunk_hashes = excluded.chunk_hashes, rev = excluded.rev`,
				f.ShareID, f.RelPath, ParentDir(f.RelPath), f.Size, f.MtimeNs, f.FileID, f.RootHash, f.ChunkHashes, rev); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx,
				`DELETE FROM removed_files WHERE share_id = ? AND rel_path = ?`, f.ShareID, f.RelPath); err != nil {
				return err
			}
		}
		return nil
	})
	return rev, err
}

// RemoveFiles deletes indexed files (by rel_path) from a share under a new
// revision, leaving tombstones.
func (s *Store) RemoveFiles(ctx context.Context, shareID int64, relPaths []string) (int64, error) {
	var rev int64
	err := s.tx(ctx, func(tx *sql.Tx) error {
		var err error
		if rev, err = bumpRevision(ctx, tx); err != nil {
			return err
		}
		for _, p := range relPaths {
			if _, err := tx.ExecContext(ctx,
				`DELETE FROM files WHERE share_id = ? AND rel_path = ?`, shareID, p); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx,
				`INSERT OR REPLACE INTO removed_files (share_id, rel_path, rev) VALUES (?, ?, ?)`,
				shareID, p, rev); err != nil {
				return err
			}
		}
		return nil
	})
	return rev, err
}

// ParentDir returns the folder part of a '/'-separated relative path ("" at
// the share root).
func ParentDir(relPath string) string {
	d := path.Dir(relPath)
	if d == "." || d == "/" {
		return ""
	}
	return d
}

// DirFileStats returns the cached stat of the indexed files directly in one
// folder of a share, keyed by file name.
func (s *Store) DirFileStats(ctx context.Context, shareID int64, dir string) (map[string]FileStat, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT rel_path, size, mtime_ns, file_id FROM files WHERE share_id = ? AND dir = ?`, shareID, dir)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]FileStat{}
	for rows.Next() {
		var p string
		var st FileStat
		if err := rows.Scan(&p, &st.Size, &st.MtimeNs, &st.FileID); err != nil {
			return nil, err
		}
		out[path.Base(p)] = st
	}
	return out, rows.Err()
}

// IndexedDirs returns the folders that directly contain indexed files, at or
// below under ("" for the whole share).
func (s *Store) IndexedDirs(ctx context.Context, shareID int64, under string) ([]string, error) {
	var rows *sql.Rows
	var err error
	if under == "" {
		rows, err = s.db.QueryContext(ctx, `SELECT DISTINCT dir FROM files WHERE share_id = ?`, shareID)
	} else {
		// '0' sorts right after '/', so [under/, under0) is the subtree.
		rows, err = s.db.QueryContext(ctx,
			`SELECT DISTINCT dir FROM files WHERE share_id = ? AND (dir = ? OR (dir >= ? AND dir < ?))`,
			shareID, under, under+"/", under+"0")
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var d string
		if err := rows.Scan(&d); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// DirTotals is the indexed files directly in one folder of a share.
type DirTotals struct {
	Dir   string
	Files int64
	Bytes int64
}

// DirTotalsUnder returns the totals of every folder at or below under (""
// for the whole share) that directly holds indexed files.
func (s *Store) DirTotalsUnder(ctx context.Context, shareID int64, under string) ([]DirTotals, error) {
	q := `SELECT dir, COUNT(*), COALESCE(SUM(size), 0) FROM files WHERE share_id = ?`
	args := []any{shareID}
	if under != "" {
		// '0' sorts right after '/', so [under/, under0) is the subtree.
		q += ` AND (dir = ? OR (dir >= ? AND dir < ?))`
		args = append(args, under, under+"/", under+"0")
	}
	rows, err := s.db.QueryContext(ctx, q+` GROUP BY dir`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []DirTotals
	for rows.Next() {
		var t DirTotals
		if err := rows.Scan(&t.Dir, &t.Files, &t.Bytes); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// HasSubfolders says whether any indexed file of a share is below dir (""
// for the share root) rather than directly in it.
func (s *Store) HasSubfolders(ctx context.Context, shareID int64, dir string) (bool, error) {
	var found bool
	var err error
	if dir == "" {
		err = s.db.QueryRowContext(ctx,
			`SELECT EXISTS (SELECT 1 FROM files WHERE share_id = ? AND dir > '')`, shareID).Scan(&found)
	} else {
		err = s.db.QueryRowContext(ctx,
			`SELECT EXISTS (SELECT 1 FROM files WHERE share_id = ? AND dir >= ? AND dir < ?)`,
			shareID, dir+"/", dir+"0").Scan(&found)
	}
	return found, err
}

// DirFiles returns the indexed files directly in one folder of a share, as
// they appear in our file list.
func (s *Store) DirFiles(ctx context.Context, shareID int64, dir string) ([]ListFile, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT rel_path, size, mtime_ns, root_hash FROM files WHERE share_id = ? AND dir = ?`, shareID, dir)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ListFile
	for rows.Next() {
		var p string
		var mtimeNs int64
		var f ListFile
		if err := rows.Scan(&p, &f.Size, &mtimeNs, &f.RootHash); err != nil {
			return nil, err
		}
		f.Name = path.Base(p)
		f.Mtime = mtimeNs / int64(time.Second)
		out = append(out, f)
	}
	return out, rows.Err()
}

// RemoveDirs deletes every indexed file directly in the given folders under
// a new revision, leaving tombstones.
func (s *Store) RemoveDirs(ctx context.Context, shareID int64, dirs []string) (int64, error) {
	var rev int64
	err := s.tx(ctx, func(tx *sql.Tx) error {
		var err error
		if rev, err = bumpRevision(ctx, tx); err != nil {
			return err
		}
		for _, d := range dirs {
			if _, err := tx.ExecContext(ctx,
				`INSERT OR REPLACE INTO removed_files (share_id, rel_path, rev)
				 SELECT share_id, rel_path, ? FROM files WHERE share_id = ? AND dir = ?`, rev, shareID, d); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM files WHERE share_id = ? AND dir = ?`, shareID, d); err != nil {
				return err
			}
		}
		return nil
	})
	return rev, err
}

// File returns one indexed file.
func (s *Store) File(ctx context.Context, shareID int64, relPath string) (IndexedFile, error) {
	f := IndexedFile{ShareID: shareID, RelPath: relPath}
	err := s.db.QueryRowContext(ctx,
		`SELECT size, mtime_ns, file_id, root_hash, chunk_hashes, rev FROM files
		 WHERE share_id = ? AND rel_path = ?`, shareID, relPath).
		Scan(&f.Size, &f.MtimeNs, &f.FileID, &f.RootHash, &f.ChunkHashes, &f.Rev)
	if errors.Is(err, sql.ErrNoRows) {
		return f, ErrNotFound
	}
	return f, err
}

// ShareTotals is the number of indexed files and their total size.
type ShareTotals struct {
	Files int64
	Bytes int64
}

// ShareTotals returns per-share totals keyed by share ID.
func (s *Store) ShareTotals(ctx context.Context) (map[int64]ShareTotals, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT share_id, COUNT(*), COALESCE(SUM(size), 0) FROM files GROUP BY share_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]ShareTotals{}
	for rows.Next() {
		var id int64
		var t ShareTotals
		if err := rows.Scan(&id, &t.Files, &t.Bytes); err != nil {
			return nil, err
		}
		out[id] = t
	}
	return out, rows.Err()
}

// Revision returns the current index revision (0 if nothing was indexed).
func (s *Store) Revision(ctx context.Context) (int64, error) {
	v, ok, err := s.Setting(ctx, revisionKey)
	if err != nil || !ok {
		return 0, err
	}
	return strconv.ParseInt(v, 10, 64)
}

// SharesRevision is the latest revision at which a file in one of these
// shares was added, changed or removed (0 if none): the revision of a list
// made of them. Changes elsewhere don't move it.
func (s *Store) SharesRevision(ctx context.Context, shares []int64) (int64, error) {
	var rev int64
	for _, id := range shares {
		var r int64
		err := s.db.QueryRowContext(ctx,
			`SELECT MAX(COALESCE((SELECT MAX(rev) FROM files WHERE share_id = ?1), 0),
			            COALESCE((SELECT MAX(rev) FROM removed_files WHERE share_id = ?1), 0))`, id).Scan(&r)
		if err != nil {
			return 0, err
		}
		rev = max(rev, r)
	}
	return rev, nil
}

func bumpRevision(ctx context.Context, tx *sql.Tx) (int64, error) {
	var rev int64
	err := tx.QueryRowContext(ctx,
		`INSERT INTO settings (key, value) VALUES (?, '1')
		 ON CONFLICT(key) DO UPDATE SET value = CAST(value AS INTEGER) + 1
		 RETURNING CAST(value AS INTEGER)`, revisionKey).Scan(&rev)
	return rev, err
}
