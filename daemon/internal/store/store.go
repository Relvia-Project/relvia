// SPDX-License-Identifier: GPL-3.0-or-later

// Package store is the daemon's SQLite database: settings changed at
// runtime, paired controllers, friends, the file index, friends' file lists
// and downloads.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"time"

	_ "modernc.org/sqlite" // pure-Go SQLite driver, keeps CGO_ENABLED=0
)

// ErrNotFound is returned when a row doesn't exist.
var ErrNotFound = errors.New("not found")

// Store wraps the database.
type Store struct {
	db  *sql.DB
	now func() time.Time // time.Now, except in tests
}

// migrations are applied in order; PRAGMA user_version records how many ran.
// Never edit an entry once released: append a new one.
var migrations = []string{
	// 1: settings and paired controllers.
	`CREATE TABLE settings (
		key   TEXT PRIMARY KEY,
		value TEXT NOT NULL
	);
	CREATE TABLE controllers (
		id           TEXT PRIMARY KEY,
		name         TEXT NOT NULL,
		token_hash   BLOB NOT NULL,
		created_at   INTEGER NOT NULL,
		last_seen_at INTEGER NOT NULL DEFAULT 0,
		last_addr    TEXT NOT NULL DEFAULT ''
	);`,
	// 2: friends, pending friend requests and blocked keys. Keyed by peer
	// ID (BLAKE3 of the public key); addresses are JSON arrays of host:port.
	`CREATE TABLE friends (
		peer_id      BLOB PRIMARY KEY,
		public_key   BLOB NOT NULL,
		name         TEXT NOT NULL,
		nickname     TEXT NOT NULL DEFAULT '',
		addresses    TEXT NOT NULL DEFAULT '[]',
		added_at     INTEGER NOT NULL,
		last_seen_at INTEGER NOT NULL DEFAULT 0,
		last_addr    TEXT NOT NULL DEFAULT ''
	);
	CREATE TABLE friend_requests (
		peer_id     BLOB PRIMARY KEY,
		public_key  BLOB NOT NULL,
		name        TEXT NOT NULL,
		addresses   TEXT NOT NULL DEFAULT '[]',
		received_at INTEGER NOT NULL,
		last_addr   TEXT NOT NULL DEFAULT ''
	);
	CREATE TABLE blocked (
		peer_id    BLOB PRIMARY KEY,
		public_key BLOB NOT NULL,
		name       TEXT NOT NULL,
		blocked_at INTEGER NOT NULL
	);`,
	// 3: shared folders, per-friend visibility and the file index. rel_path
	// uses '/' separators. rev is the index revision at which the row last
	// changed; removed_files keeps tombstones so friends can sync deltas.
	`CREATE TABLE shares (
		id         INTEGER PRIMARY KEY,
		path       TEXT NOT NULL UNIQUE,
		name       TEXT NOT NULL,
		all_friends INTEGER NOT NULL DEFAULT 1,
		threads    INTEGER NOT NULL DEFAULT 0,
		created_at INTEGER NOT NULL
	);
	CREATE TABLE share_friends (
		share_id INTEGER NOT NULL REFERENCES shares(id) ON DELETE CASCADE,
		peer_id  BLOB NOT NULL,
		PRIMARY KEY (share_id, peer_id)
	);
	CREATE TABLE files (
		id           INTEGER PRIMARY KEY,
		share_id     INTEGER NOT NULL REFERENCES shares(id) ON DELETE CASCADE,
		rel_path     TEXT NOT NULL,
		size         INTEGER NOT NULL,
		mtime_ns     INTEGER NOT NULL,
		file_id      TEXT NOT NULL DEFAULT '',
		root_hash    BLOB NOT NULL,
		chunk_hashes BLOB NOT NULL,
		rev          INTEGER NOT NULL,
		UNIQUE (share_id, rel_path)
	);
	CREATE INDEX files_root ON files (root_hash, size);
	CREATE INDEX files_rev ON files (rev);
	CREATE TABLE removed_files (
		share_id INTEGER NOT NULL,
		rel_path TEXT NOT NULL,
		rev      INTEGER NOT NULL,
		PRIMARY KEY (share_id, rel_path)
	);`,
	// 4: each file's parent folder ('/'-separated, "" for the share root),
	// so scans compare one folder at a time instead of loading a whole
	// share. rtrim(p, <p without '/'>) keeps p up to its last '/'.
	`ALTER TABLE files ADD COLUMN dir TEXT NOT NULL DEFAULT '';
	UPDATE files SET dir = rtrim(rtrim(rel_path, replace(rel_path, '/', '')), '/');
	CREATE INDEX files_dir ON files (share_id, dir);`,
	// 5: per-share change watching and rescan interval (0 = the default).
	`ALTER TABLE shares ADD COLUMN watch INTEGER NOT NULL DEFAULT 1;
	ALTER TABLE shares ADD COLUMN rescan_minutes INTEGER NOT NULL DEFAULT 0;`,
	// 6: friends' file lists. view identifies the list a friend serves us
	// (see internal/filelist); an empty view means no complete copy.
	`CREATE TABLE remote_lists (
		peer_id   BLOB PRIMARY KEY,
		view      BLOB NOT NULL,
		revision  INTEGER NOT NULL,
		synced_at INTEGER NOT NULL
	);
	CREATE TABLE remote_shares (
		peer_id  BLOB NOT NULL,
		share_id INTEGER NOT NULL,
		name     TEXT NOT NULL,
		PRIMARY KEY (peer_id, share_id)
	);
	CREATE TABLE remote_files (
		peer_id   BLOB NOT NULL,
		share_id  INTEGER NOT NULL,
		dir       TEXT NOT NULL,
		name      TEXT NOT NULL,
		size      INTEGER NOT NULL,
		mtime     INTEGER NOT NULL,
		root_hash BLOB NOT NULL,
		PRIMARY KEY (peer_id, share_id, dir, name)
	) WITHOUT ROWID;`,
	// 7: downloads. A folder download is a group of downloads. dir is the
	// absolute folder a file goes to, part_path where it is assembled;
	// chunk_hashes is NULL until fetched and verified, have is the bitfield
	// of verified chunks. remote_files gets a content index so sources can
	// be found by hash.
	`CREATE TABLE download_groups (
		id       INTEGER PRIMARY KEY,
		name     TEXT NOT NULL,
		dir      TEXT NOT NULL,
		added_at INTEGER NOT NULL
	);
	CREATE TABLE downloads (
		id           INTEGER PRIMARY KEY,
		group_id     INTEGER NOT NULL DEFAULT 0,
		root_hash    BLOB NOT NULL,
		size         INTEGER NOT NULL,
		name         TEXT NOT NULL,
		rel_dir      TEXT NOT NULL DEFAULT '',
		dir          TEXT NOT NULL,
		part_path    TEXT NOT NULL,
		source       BLOB NOT NULL,
		state        TEXT NOT NULL,
		position     INTEGER NOT NULL,
		chunk_hashes BLOB,
		have         BLOB,
		done_bytes   INTEGER NOT NULL DEFAULT 0,
		path         TEXT NOT NULL DEFAULT '',
		error        TEXT NOT NULL DEFAULT '',
		added_at     INTEGER NOT NULL,
		completed_at INTEGER NOT NULL DEFAULT 0
	);
	CREATE INDEX downloads_content ON downloads (root_hash, size);
	CREATE INDEX remote_files_content ON remote_files (root_hash, size);`,

	// 8: per-friend speed limits (bytes per second, 0 for none).
	`ALTER TABLE friends ADD COLUMN upload_limit INTEGER NOT NULL DEFAULT 0;
	ALTER TABLE friends ADD COLUMN download_limit INTEGER NOT NULL DEFAULT 0;`,

	// 9: what a friend last told us about their reachability (class and
	// port status, as the peer protocol numbers them), and how many
	// connection attempts in a row failed every method.
	`ALTER TABLE friends ADD COLUMN reach_class INTEGER NOT NULL DEFAULT 0;
	ALTER TABLE friends ADD COLUMN reach_port INTEGER NOT NULL DEFAULT 0;
	ALTER TABLE friends ADD COLUMN reach_fails INTEGER NOT NULL DEFAULT 0;`,

	// 10: downloads fetched in order (for previewing media).
	`ALTER TABLE downloads ADD COLUMN sequential INTEGER NOT NULL DEFAULT 0;`,

	// 11: generations of a friend's list. A full snapshot is written as a
	// new generation beside the one in use, which remote_lists.gen names,
	// and replaces it in one step once complete. The primary key gains gen,
	// so the table is rebuilt.
	`CREATE TABLE remote_files_new (
		peer_id   BLOB NOT NULL,
		gen       INTEGER NOT NULL,
		share_id  INTEGER NOT NULL,
		dir       TEXT NOT NULL,
		name      TEXT NOT NULL,
		size      INTEGER NOT NULL,
		mtime     INTEGER NOT NULL,
		root_hash BLOB NOT NULL,
		PRIMARY KEY (peer_id, gen, share_id, dir, name)
	) WITHOUT ROWID;
	INSERT INTO remote_files_new (peer_id, gen, share_id, dir, name, size, mtime, root_hash)
		SELECT peer_id, 0, share_id, dir, name, size, mtime, root_hash FROM remote_files;
	DROP TABLE remote_files;
	ALTER TABLE remote_files_new RENAME TO remote_files;
	CREATE INDEX remote_files_content ON remote_files (root_hash, size);
	ALTER TABLE remote_lists ADD COLUMN gen INTEGER NOT NULL DEFAULT 0;`,

	// 12: the latest revision of each share, for the revision of what one
	// friend can see (SharesRevision).
	`CREATE INDEX files_share_rev ON files (share_id, rev);
	CREATE INDEX removed_files_share_rev ON removed_files (share_id, rev);`,

	// 13: friend requests passed on by a mutual friend: who passed it on
	// (empty for a request that came directly).
	`ALTER TABLE friend_requests ADD COLUMN via_friend BLOB NOT NULL DEFAULT X'';`,

	// 14: friends introducing their friends to each other. suggestions: the
	// people our friends suggested to us. introductions: the ones we
	// suggested to a friend; sent_at is 0 until they got it. Then who
	// suggested a friend to us and our message to them, and what came with
	// a request.
	`CREATE TABLE suggestions (
		peer_id     BLOB NOT NULL,
		by_friend   BLOB NOT NULL,
		public_key  BLOB NOT NULL,
		name        TEXT NOT NULL,
		note        TEXT NOT NULL,
		received_at INTEGER NOT NULL,
		PRIMARY KEY (peer_id, by_friend)
	);
	CREATE TABLE introductions (
		friend     BLOB NOT NULL,
		target     BLOB NOT NULL,
		note       TEXT NOT NULL,
		created_at INTEGER NOT NULL,
		sent_at    INTEGER NOT NULL DEFAULT 0,
		PRIMARY KEY (friend, target)
	);
	ALTER TABLE friends ADD COLUMN suggested_by BLOB NOT NULL DEFAULT X'';
	ALTER TABLE friends ADD COLUMN request_message TEXT NOT NULL DEFAULT '';
	ALTER TABLE friend_requests ADD COLUMN introduced INTEGER NOT NULL DEFAULT 0;
	ALTER TABLE friend_requests ADD COLUMN note TEXT NOT NULL DEFAULT '';
	ALTER TABLE friend_requests ADD COLUMN message TEXT NOT NULL DEFAULT '';`,
	// 15: when a friend request first arrived; received_at is the latest
	// attempt, which is all we know of the requests already there.
	`ALTER TABLE friend_requests ADD COLUMN first_received_at INTEGER NOT NULL DEFAULT 0;
	UPDATE friend_requests SET first_received_at = received_at;`,
	// 16: whose friend requests we rejected, to ignore their retries for a
	// while.
	`CREATE TABLE rejected_requests (
		peer_id     BLOB PRIMARY KEY,
		rejected_at INTEGER NOT NULL
	) WITHOUT ROWID;`,
	// 17: when each file of a friend first appeared in their list, by our
	// clock; 0 if it was there when we first got the list, or before this
	// was recorded.
	`ALTER TABLE remote_files ADD COLUMN first_seen INTEGER NOT NULL DEFAULT 0;
	CREATE INDEX remote_files_first_seen ON remote_files (first_seen) WHERE first_seen > 0;`,
}

// Open opens (creating if needed) the database at path and migrates it.
func Open(ctx context.Context, path string) (*Store, error) {
	q := url.Values{}
	q.Add("_pragma", "busy_timeout(5000)")
	q.Add("_pragma", "journal_mode(WAL)")
	q.Add("_pragma", "foreign_keys(1)")
	q.Add("_pragma", "synchronous(NORMAL)")
	// Transactions here all write. Taking the write lock at BEGIN lets
	// busy_timeout wait for other writers; a deferred transaction that reads
	// first fails at once with SQLITE_BUSY_SNAPSHOT if another connection
	// committed meanwhile.
	q.Add("_txlock", "immediate")
	db, err := sql.Open("sqlite", "file:"+path+"?"+q.Encode())
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	s := &Store{db: db, now: time.Now}
	if err := s.migrate(ctx); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }

func (s *Store) migrate(ctx context.Context) error {
	var version int
	if err := s.db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return fmt.Errorf("read schema version: %w", err)
	}
	if version > len(migrations) {
		return fmt.Errorf("database schema version %d is newer than this relviad supports (%d); upgrade relviad",
			version, len(migrations))
	}
	for i := version; i < len(migrations); i++ {
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, migrations[i]); err != nil {
			tx.Rollback()
			return fmt.Errorf("migration %d: %w", i+1, err)
		}
		if _, err := tx.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", i+1)); err != nil {
			tx.Rollback()
			return fmt.Errorf("migration %d: %w", i+1, err)
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("migration %d: %w", i+1, err)
		}
	}
	return nil
}

// Setting returns a runtime setting; ok is false if it was never set.
func (s *Store) Setting(ctx context.Context, key string) (value string, ok bool, err error) {
	err = s.db.QueryRowContext(ctx, "SELECT value FROM settings WHERE key = ?", key).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	return value, err == nil, err
}

// SetSettings stores several runtime settings in one transaction: all of
// them or, on an error, none.
func (s *Store) SetSettings(ctx context.Context, values map[string]string) error {
	if len(values) == 0 {
		return nil
	}
	return s.tx(ctx, func(tx *sql.Tx) error {
		for k, v := range values {
			if _, err := tx.ExecContext(ctx,
				"INSERT INTO settings (key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value",
				k, v); err != nil {
				return err
			}
		}
		return nil
	})
}

// SetSetting stores a runtime setting.
func (s *Store) SetSetting(ctx context.Context, key, value string) error {
	_, err := s.db.ExecContext(ctx,
		"INSERT INTO settings (key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value",
		key, value)
	return err
}
