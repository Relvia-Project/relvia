// SPDX-License-Identifier: GPL-3.0-or-later

package store

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/identity"
)

// Suggestion is someone a friend (By) suggested we add. The same person
// may be suggested by several friends.
type Suggestion struct {
	ID         identity.PeerID
	By         identity.PeerID
	PublicKey  []byte
	Name       string
	Note       string // from By
	ReceivedAt time.Time
}

// Introduction is a friend of ours (Target) we suggest to another (Friend).
type Introduction struct {
	Friend    identity.PeerID
	Target    identity.PeerID
	Note      string
	CreatedAt time.Time
	SentAt    time.Time // zero until Friend got it
}

// PutSuggestions records suggestions made by one friend, replacing earlier
// ones of the same people. Only their latest limit are kept.
func (s *Store) PutSuggestions(ctx context.Context, by identity.PeerID, list []Suggestion, limit int) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		for _, g := range list {
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO suggestions (peer_id, by_friend, public_key, name, note, received_at)
				 VALUES (?, ?, ?, ?, ?, ?)
				 ON CONFLICT(peer_id, by_friend) DO UPDATE SET name = excluded.name, note = excluded.note,
				   received_at = excluded.received_at`,
				g.ID[:], by[:], g.PublicKey, g.Name, g.Note, unix(g.ReceivedAt)); err != nil {
				return err
			}
		}
		_, err := tx.ExecContext(ctx,
			`DELETE FROM suggestions WHERE by_friend = ? AND peer_id NOT IN (
			   SELECT peer_id FROM suggestions WHERE by_friend = ? ORDER BY received_at DESC, peer_id LIMIT ?)`,
			by[:], by[:], limit)
		return err
	})
}

// Suggestions lists the people suggested to us, newest first.
func (s *Store) Suggestions(ctx context.Context) ([]Suggestion, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT peer_id, by_friend, public_key, name, note, received_at FROM suggestions
		 ORDER BY received_at DESC, peer_id, by_friend`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Suggestion
	for rows.Next() {
		var g Suggestion
		var id, by []byte
		var at int64
		if err := rows.Scan(&id, &by, &g.PublicKey, &g.Name, &g.Note, &at); err != nil {
			return nil, err
		}
		g.ID, g.By, g.ReceivedAt = peerID(id), peerID(by), fromUnix(at)
		out = append(out, g)
	}
	return out, rows.Err()
}

// DeleteSuggestions drops everyone's suggestions of these people.
func (s *Store) DeleteSuggestions(ctx context.Context, ids []identity.PeerID) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		for _, id := range ids {
			if _, err := tx.ExecContext(ctx, `DELETE FROM suggestions WHERE peer_id = ?`, id[:]); err != nil {
				return err
			}
		}
		return nil
	})
}

// DeleteSuggestionsBefore drops the suggestions received before t and
// returns how many there were.
func (s *Store) DeleteSuggestionsBefore(ctx context.Context, t time.Time) (int, error) {
	return s.deleted(s.db.ExecContext(ctx, `DELETE FROM suggestions WHERE received_at < ?`, unix(t)))
}

// PutIntroductions records introductions still to be sent.
func (s *Store) PutIntroductions(ctx context.Context, friend identity.PeerID, targets []identity.PeerID, note string, now time.Time) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		for _, target := range targets {
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO introductions (friend, target, note, created_at) VALUES (?, ?, ?, ?)
				 ON CONFLICT(friend, target) DO UPDATE SET note = excluded.note,
				   created_at = excluded.created_at, sent_at = 0`,
				friend[:], target[:], note, unix(now)); err != nil {
				return err
			}
		}
		return nil
	})
}

const introductionCols = `friend, target, note, created_at, sent_at`

func scanIntroduction(sc interface{ Scan(...any) error }) (Introduction, error) {
	var i Introduction
	var friend, target []byte
	var created, sent int64
	err := sc.Scan(&friend, &target, &i.Note, &created, &sent)
	i.Friend, i.Target, i.CreatedAt, i.SentAt = peerID(friend), peerID(target), fromUnix(created), fromUnix(sent)
	return i, err
}

// Introduction returns our introduction of friend to target.
func (s *Store) Introduction(ctx context.Context, friend, target identity.PeerID) (Introduction, error) {
	i, err := scanIntroduction(s.db.QueryRowContext(ctx,
		`SELECT `+introductionCols+` FROM introductions WHERE friend = ? AND target = ?`, friend[:], target[:]))
	if errors.Is(err, sql.ErrNoRows) {
		return i, ErrNotFound
	}
	return i, err
}

// UnsentIntroductions lists what friend hasn't got yet, oldest first.
func (s *Store) UnsentIntroductions(ctx context.Context, friend identity.PeerID) ([]Introduction, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+introductionCols+` FROM introductions WHERE friend = ? AND sent_at = 0 ORDER BY created_at, target`, friend[:])
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Introduction
	for rows.Next() {
		i, err := scanIntroduction(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, i)
	}
	return out, rows.Err()
}

// IntroductionsSent marks introductions as received by friend.
func (s *Store) IntroductionsSent(ctx context.Context, friend identity.PeerID, targets []identity.PeerID, now time.Time) error {
	return s.eachIntroduction(ctx, `UPDATE introductions SET sent_at = ? WHERE friend = ? AND target = ?`, friend, targets, unix(now))
}

// DeleteIntroductions drops introductions of friend to targets.
func (s *Store) DeleteIntroductions(ctx context.Context, friend identity.PeerID, targets []identity.PeerID) error {
	return s.eachIntroduction(ctx, `DELETE FROM introductions WHERE friend = ? AND target = ?`, friend, targets)
}

// eachIntroduction runs query for each target, with args, friend and the
// target as its parameters.
func (s *Store) eachIntroduction(ctx context.Context, query string, friend identity.PeerID, targets []identity.PeerID, args ...any) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		for _, target := range targets {
			if _, err := tx.ExecContext(ctx, query, append(args[:len(args):len(args)], friend[:], target[:])...); err != nil {
				return err
			}
		}
		return nil
	})
}

// DeleteIntroductionsBefore drops the introductions made before t.
func (s *Store) DeleteIntroductionsBefore(ctx context.Context, t time.Time) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM introductions WHERE created_at < ?`, unix(t))
	return err
}
