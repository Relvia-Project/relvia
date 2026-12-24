// SPDX-License-Identifier: GPL-3.0-or-later

package store

import (
	"context"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/identity"
)

// NewFile is a file in a friend's list that wasn't in it before.
type NewFile struct {
	Peer identity.PeerID
	RemoteFile
	Seen int64 // when it first was, in Unix seconds by our clock
}

// NewFiles calls fn for the files that appeared in friends' lists (the
// generations in use) since we first had each list, latest first, until fn
// returns false.
func (s *Store) NewFiles(ctx context.Context, fn func(NewFile) (bool, error)) error {
	rows, err := s.db.QueryContext(ctx,
		`SELECT peer_id, share_id, dir, name, size, mtime, root_hash, first_seen FROM remote_files f
		 WHERE first_seen > 0 AND gen = `+liveGen+` ORDER BY first_seen DESC`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var f NewFile
		var p []byte
		if err := rows.Scan(&p, &f.ShareID, &f.Dir, &f.Name, &f.Size, &f.Mtime, &f.RootHash, &f.Seen); err != nil {
			return err
		}
		f.Peer = peerID(p)
		if more, err := fn(f); err != nil || !more {
			return err
		}
	}
	return rows.Err()
}

// NewFilesIn calls fn for the files in a folder of a friend's share (and,
// with below, in its subfolders) that were first seen from from to to, by
// folder and name, until fn returns false.
func (s *Store) NewFilesIn(ctx context.Context, peer identity.PeerID, shareID int64, dir string, below bool,
	from, to int64, fn func(NewFile) (bool, error)) error {
	// The + keeps SQLite on the primary key: the folder narrows it down more
	// than the time does.
	q := `SELECT dir, name, size, mtime, root_hash, first_seen FROM remote_files f
	      WHERE peer_id = ? AND gen = ` + liveGen + ` AND share_id = ? AND +first_seen BETWEEN ? AND ?`
	args := []any{peer[:], shareID, max(from, 1), to}
	switch {
	case !below:
		q += ` AND dir = ?`
		args = append(args, dir)
	case dir != "":
		// '0' sorts right after '/', so [dir/, dir0) is the subtree.
		q += ` AND (dir = ? OR (dir >= ? AND dir < ?))`
		args = append(args, dir, dir+"/", dir+"0")
	}
	rows, err := s.db.QueryContext(ctx, q+` ORDER BY dir, name`, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		f := NewFile{Peer: peer}
		f.ShareID = shareID
		if err := rows.Scan(&f.Dir, &f.Name, &f.Size, &f.Mtime, &f.RootHash, &f.Seen); err != nil {
			return err
		}
		if more, err := fn(f); err != nil || !more {
			return err
		}
	}
	return rows.Err()
}
