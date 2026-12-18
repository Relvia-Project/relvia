// SPDX-License-Identifier: GPL-3.0-or-later

package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// Controller is a paired GUI that may control the daemon remotely.
type Controller struct {
	ID         string
	Name       string
	TokenHash  []byte // SHA-256 of the bearer token; the token itself is never stored
	CreatedAt  time.Time
	LastSeenAt time.Time // zero if never seen after pairing
	LastAddr   string
}

func unix(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.Unix()
}

func fromUnix(v int64) time.Time {
	if v == 0 {
		return time.Time{}
	}
	return time.Unix(v, 0).UTC()
}

// AddController stores a newly paired controller.
func (s *Store) AddController(ctx context.Context, c Controller) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO controllers (id, name, token_hash, created_at, last_seen_at, last_addr)
		 VALUES (?, ?, ?, ?, ?, ?)`,
		c.ID, c.Name, c.TokenHash, unix(c.CreatedAt), unix(c.LastSeenAt), c.LastAddr)
	return err
}

// Controller returns one controller by ID.
func (s *Store) Controller(ctx context.Context, id string) (Controller, error) {
	var c Controller
	var created, seen int64
	err := s.db.QueryRowContext(ctx,
		`SELECT id, name, token_hash, created_at, last_seen_at, last_addr FROM controllers WHERE id = ?`, id).
		Scan(&c.ID, &c.Name, &c.TokenHash, &created, &seen, &c.LastAddr)
	if errors.Is(err, sql.ErrNoRows) {
		return c, ErrNotFound
	}
	c.CreatedAt, c.LastSeenAt = fromUnix(created), fromUnix(seen)
	return c, err
}

// Controllers lists all controllers, oldest first.
func (s *Store) Controllers(ctx context.Context) ([]Controller, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, name, token_hash, created_at, last_seen_at, last_addr FROM controllers ORDER BY created_at, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Controller
	for rows.Next() {
		var c Controller
		var created, seen int64
		if err := rows.Scan(&c.ID, &c.Name, &c.TokenHash, &created, &seen, &c.LastAddr); err != nil {
			return nil, err
		}
		c.CreatedAt, c.LastSeenAt = fromUnix(created), fromUnix(seen)
		out = append(out, c)
	}
	return out, rows.Err()
}

// TouchController records a successful login.
func (s *Store) TouchController(ctx context.Context, id, addr string, at time.Time) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE controllers SET last_seen_at = ?, last_addr = ? WHERE id = ?`, unix(at), addr, id)
	return err
}

// RenameController changes a controller's display name.
func (s *Store) RenameController(ctx context.Context, id, name string) error {
	return s.expectOne(s.db.ExecContext(ctx, `UPDATE controllers SET name = ? WHERE id = ?`, name, id))
}

// DeleteController revokes a controller.
func (s *Store) DeleteController(ctx context.Context, id string) error {
	return s.expectOne(s.db.ExecContext(ctx, `DELETE FROM controllers WHERE id = ?`, id))
}

func (s *Store) expectOne(res sql.Result, err error) error {
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}
