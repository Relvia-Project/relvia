// SPDX-License-Identifier: GPL-3.0-or-later

// Package store is the daemon's SQLite database: settings changed at
// runtime, paired controllers, and (in later phases) friends, the file index
// and transfer state.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"

	_ "modernc.org/sqlite" // pure-Go SQLite driver, keeps CGO_ENABLED=0
)

// ErrNotFound is returned when a row doesn't exist.
var ErrNotFound = errors.New("not found")

// Store wraps the database.
type Store struct {
	db *sql.DB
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
}

// Open opens (creating if needed) the database at path and migrates it.
func Open(ctx context.Context, path string) (*Store, error) {
	q := url.Values{}
	q.Add("_pragma", "busy_timeout(5000)")
	q.Add("_pragma", "journal_mode(WAL)")
	q.Add("_pragma", "foreign_keys(1)")
	q.Add("_pragma", "synchronous(NORMAL)")
	db, err := sql.Open("sqlite", "file:"+path+"?"+q.Encode())
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	s := &Store{db: db}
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

// SetSetting stores a runtime setting.
func (s *Store) SetSetting(ctx context.Context, key, value string) error {
	_, err := s.db.ExecContext(ctx,
		"INSERT INTO settings (key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value",
		key, value)
	return err
}
