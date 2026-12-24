// SPDX-License-Identifier: GPL-3.0-or-later

package store

import (
	"context"
	"database/sql"
	"path"
	"time"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/identity"
)

// An only copy is a file whose content nobody else lists, as far as we can
// see: for ours, no friend; for a friend's, no other friend, and not us (in
// any share, whoever can see it). Copies count per person, and empty files
// not at all. Friends' lists are those in use, not a snapshot still
// arriving.
const (
	// ownOnly and remoteOnly are conditions on a row o of files and of
	// remote_files.
	ownOnly = `o.size > 0 AND NOT EXISTS (SELECT 1 FROM remote_files f
		WHERE f.root_hash = o.root_hash AND f.size = o.size AND f.gen = ` + liveGen + `)`
	remoteOnly = `o.size > 0 AND NOT EXISTS (SELECT 1 FROM files c
		WHERE c.root_hash = o.root_hash AND c.size = o.size)
		AND NOT EXISTS (SELECT 1 FROM remote_files f
		WHERE f.root_hash = o.root_hash AND f.size = o.size AND f.peer_id <> o.peer_id AND f.gen = ` + liveGen + `)`
	// remoteLive selects the files of one friend, in the generation in use.
	remoteLive = `o.peer_id = ?1 AND o.gen = COALESCE((SELECT gen FROM remote_lists WHERE peer_id = ?1), 0)`
)

// OwnOnlyDirs returns, by share, the only copies directly in each folder of
// our shares; folders without any are left out. It looks up every file, so
// it takes seconds with a million of them.
func (s *Store) OwnOnlyDirs(ctx context.Context) (map[int64][]DirTotals, error) {
	return s.onlyDirs(ctx,
		`SELECT share_id, dir, COUNT(*), SUM(size) FROM files o WHERE `+ownOnly+` GROUP BY share_id, dir`)
}

// RemoteOnlyDirs is OwnOnlyDirs for the shares of a friend.
func (s *Store) RemoteOnlyDirs(ctx context.Context, peer identity.PeerID) (map[int64][]DirTotals, error) {
	return s.onlyDirs(ctx, `SELECT share_id, dir, COUNT(*), SUM(size) FROM remote_files o WHERE `+remoteLive+
		` AND `+remoteOnly+` GROUP BY share_id, dir`, peer[:])
}

func (s *Store) onlyDirs(ctx context.Context, q string, args ...any) (map[int64][]DirTotals, error) {
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64][]DirTotals{}
	for rows.Next() {
		var share int64
		var t DirTotals
		if err := rows.Scan(&share, &t.Dir, &t.Files, &t.Bytes); err != nil {
			return nil, err
		}
		out[share] = append(out[share], t)
	}
	return out, rows.Err()
}

// OwnOnlyTotals counts our only copies. Files with the same content count
// once.
func (s *Store) OwnOnlyTotals(ctx context.Context) (files, bytes int64, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(SUM(size), 0) FROM (
		SELECT DISTINCT root_hash, size FROM files o WHERE `+ownOnly+`)`).Scan(&files, &bytes)
	return files, bytes, err
}

// OwnOnlyFiles returns the only copies directly in one folder of a share of
// ours.
func (s *Store) OwnOnlyFiles(ctx context.Context, shareID int64, dir string) ([]ListFile, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT rel_path, size, mtime_ns, root_hash FROM files o WHERE share_id = ? AND dir = ? AND `+ownOnly,
		shareID, dir)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanListFiles(rows)
}

// scanListFiles reads rel_path, size, mtime_ns and root_hash of files.
func scanListFiles(rows *sql.Rows) ([]ListFile, error) {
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

// RemoteOnlyFiles returns the only copies in one folder of a friend's share
// and, with below, in its subfolders: limit of them at most.
func (s *Store) RemoteOnlyFiles(ctx context.Context, peer identity.PeerID, shareID int64, dir string, below bool,
	limit int) ([]RemoteFile, error) {
	q := `SELECT dir, name, size, mtime, root_hash FROM remote_files o WHERE ` + remoteLive + ` AND share_id = ?2`
	switch {
	case !below:
		q += ` AND dir = ?3`
	case dir == "":
		q += ` AND dir >= ?3`
	default:
		// '0' sorts right after '/', so [dir/, dir0) is what's below.
		q += ` AND (dir = ?3 OR (dir >= ?3 || '/' AND dir < ?3 || '0'))`
	}
	rows, err := s.db.QueryContext(ctx, q+` AND `+remoteOnly+` LIMIT ?4`, peer[:], shareID, dir, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []RemoteFile
	for rows.Next() {
		f := RemoteFile{ShareID: shareID}
		if err := rows.Scan(&f.Dir, &f.Name, &f.Size, &f.Mtime, &f.RootHash); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}
