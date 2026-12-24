// SPDX-License-Identifier: GPL-3.0-or-later

package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/identity"
)

// ErrExists is returned when adding a row that's already there.
var ErrExists = errors.New("already exists")

// Friend is a trusted peer.
type Friend struct {
	ID         identity.PeerID
	PublicKey  []byte
	Name       string   // the name they chose (from their code or Hello)
	Nickname   string   // our local name for them; empty if none
	Addresses  []string // host:port hints, newest knowledge first
	AddedAt    time.Time
	LastSeenAt time.Time // zero if never connected
	LastAddr   string    // address of the last connection
	// Speed limits for this friend, bytes per second (0: none).
	UploadLimit   int64
	DownloadLimit int64
	// What they last told us about their reachability (peer protocol
	// ReachClass and PortStatus values; 0: unknown).
	ReachClass int
	ReachPort  int
	// ReachFails counts connection attempts in a row that failed every
	// method (direct, LAN, introductions).
	ReachFails int
	// SuggestedBy is the friend who introduced them to us (zero if none),
	// and RequestMessage what we say to them in our friend request.
	SuggestedBy    identity.PeerID
	RequestMessage string
}

// FriendRequest is an unknown peer that connected and asked to be added.
type FriendRequest struct {
	ID         identity.PeerID
	PublicKey  []byte
	Name       string
	Addresses  []string
	ReceivedAt time.Time // most recent attempt
	// FirstReceivedAt is when it first arrived. PutFriendRequest sets it.
	FirstReceivedAt time.Time
	// LastAddr is where the last direct attempt came from ("" if none).
	LastAddr string
	// Via is the friend who passed the request on, when it came through
	// one rather than directly (zero for a direct request).
	Via identity.PeerID
	// Introduced: Via suggested us to them, rather than just passing on
	// the request. Note is what Via wrote about it.
	Introduced bool
	Note       string
	// Message is what the requester wrote.
	Message string
}

// BlockedPeer is a key whose friend requests are silently dropped.
type BlockedPeer struct {
	ID        identity.PeerID
	PublicKey []byte
	Name      string
	BlockedAt time.Time
}

func encodeAddrs(a []string) string {
	if a == nil {
		a = []string{}
	}
	b, _ := json.Marshal(a)
	return string(b)
}

func decodeAddrs(s string) []string {
	var a []string
	if json.Unmarshal([]byte(s), &a) != nil || a == nil {
		return []string{}
	}
	return a
}

func peerID(b []byte) identity.PeerID {
	var id identity.PeerID
	copy(id[:], b)
	return id
}

// AddFriend stores a new friend, removing any pending request, suggestion
// or block for the same key. It returns ErrExists if they're already a friend.
func (s *Store) AddFriend(ctx context.Context, f Friend) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		var one int
		err := tx.QueryRowContext(ctx, `SELECT 1 FROM friends WHERE peer_id = ?`, f.ID[:]).Scan(&one)
		if err == nil {
			return ErrExists
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO friends (peer_id, public_key, name, nickname, addresses, added_at, last_seen_at, last_addr,
			   suggested_by, request_message)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			f.ID[:], f.PublicKey, f.Name, f.Nickname, encodeAddrs(f.Addresses),
			unix(f.AddedAt), unix(f.LastSeenAt), f.LastAddr,
			idBytes(f.SuggestedBy), f.RequestMessage); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM friend_requests WHERE peer_id = ?`, f.ID[:]); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM rejected_requests WHERE peer_id = ?`, f.ID[:]); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM suggestions WHERE peer_id = ?`, f.ID[:]); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `DELETE FROM blocked WHERE peer_id = ?`, f.ID[:])
		return err
	})
}

const friendCols = `peer_id, public_key, name, nickname, addresses, added_at, last_seen_at, last_addr,
	upload_limit, download_limit, reach_class, reach_port, reach_fails, suggested_by, request_message`

func scanFriend(sc interface{ Scan(...any) error }) (Friend, error) {
	var f Friend
	var id, by []byte
	var addrs string
	var added, seen int64
	if err := sc.Scan(&id, &f.PublicKey, &f.Name, &f.Nickname, &addrs, &added, &seen, &f.LastAddr,
		&f.UploadLimit, &f.DownloadLimit, &f.ReachClass, &f.ReachPort, &f.ReachFails,
		&by, &f.RequestMessage); err != nil {
		return f, err
	}
	f.ID = peerID(id)
	if len(by) > 0 {
		f.SuggestedBy = peerID(by)
	}
	f.Addresses = decodeAddrs(addrs)
	f.AddedAt, f.LastSeenAt = fromUnix(added), fromUnix(seen)
	return f, nil
}

// Friend returns one friend.
func (s *Store) Friend(ctx context.Context, id identity.PeerID) (Friend, error) {
	f, err := scanFriend(s.db.QueryRowContext(ctx, `SELECT `+friendCols+` FROM friends WHERE peer_id = ?`, id[:]))
	if errors.Is(err, sql.ErrNoRows) {
		return f, ErrNotFound
	}
	return f, err
}

// Friends lists all friends in the order they were added.
func (s *Store) Friends(ctx context.Context) ([]Friend, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+friendCols+` FROM friends ORDER BY added_at, peer_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Friend
	for rows.Next() {
		f, err := scanFriend(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// DeleteFriend removes a friend, the people they suggested to us and our
// introductions of them or to them.
func (s *Store) DeleteFriend(ctx context.Context, id identity.PeerID) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		if err := s.expectOne(tx.ExecContext(ctx, `DELETE FROM friends WHERE peer_id = ?`, id[:])); err != nil {
			return err
		}
		return forgetIntroducer(ctx, tx, id)
	})
}

// forgetIntroducer drops what only makes sense while id is a friend.
func forgetIntroducer(ctx context.Context, tx *sql.Tx, id identity.PeerID) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM suggestions WHERE by_friend = ?`, id[:]); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `DELETE FROM introductions WHERE friend = ? OR target = ?`, id[:], id[:])
	return err
}

// SetFriendNickname sets our local name for a friend ("" clears it).
func (s *Store) SetFriendNickname(ctx context.Context, id identity.PeerID, nickname string) error {
	return s.expectOne(s.db.ExecContext(ctx, `UPDATE friends SET nickname = ? WHERE peer_id = ?`, nickname, id[:]))
}

// SetFriendLimits sets a friend's speed limits (0: none).
func (s *Store) SetFriendLimits(ctx context.Context, id identity.PeerID, upload, download int64) error {
	return s.expectOne(s.db.ExecContext(ctx,
		`UPDATE friends SET upload_limit = ?, download_limit = ? WHERE peer_id = ?`, upload, download, id[:]))
}

// SetFriendReach records a friend's reachability as they reported it.
func (s *Store) SetFriendReach(ctx context.Context, id identity.PeerID, class, port int) error {
	return s.expectOne(s.db.ExecContext(ctx,
		`UPDATE friends SET reach_class = ?, reach_port = ? WHERE peer_id = ?`, class, port, id[:]))
}

// SetFriendFails records how many attempts in a row failed every method.
func (s *Store) SetFriendFails(ctx context.Context, id identity.PeerID, fails int) error {
	return s.expectOne(s.db.ExecContext(ctx,
		`UPDATE friends SET reach_fails = ? WHERE peer_id = ?`, fails, id[:]))
}

// UpdateFriendProfile records what a friend told us about themselves.
func (s *Store) UpdateFriendProfile(ctx context.Context, id identity.PeerID, name string, addrs []string) error {
	return s.expectOne(s.db.ExecContext(ctx,
		`UPDATE friends SET name = ?, addresses = ? WHERE peer_id = ?`, name, encodeAddrs(addrs), id[:]))
}

// TouchFriend records a connection to a friend.
func (s *Store) TouchFriend(ctx context.Context, id identity.PeerID, addr string, at time.Time) error {
	return s.expectOne(s.db.ExecContext(ctx,
		`UPDATE friends SET last_seen_at = ?, last_addr = ? WHERE peer_id = ?`, unix(at), addr, id[:]))
}

// PutFriendRequest records (or refreshes) a pending request. An introduced
// request stays one, with its texts, when it's refreshed another way.
func (s *Store) PutFriendRequest(ctx context.Context, r FriendRequest) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO friend_requests (peer_id, public_key, name, addresses, received_at, last_addr, via_friend,
		   introduced, note, message, first_received_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(peer_id) DO UPDATE SET name = excluded.name, addresses = excluded.addresses,
		   received_at = excluded.received_at,
		   last_addr = CASE WHEN excluded.last_addr = '' THEN last_addr ELSE excluded.last_addr END,
		   via_friend = CASE WHEN introduced AND NOT excluded.introduced THEN via_friend ELSE excluded.via_friend END,
		   note = CASE WHEN introduced AND NOT excluded.introduced THEN note ELSE excluded.note END,
		   introduced = introduced OR excluded.introduced,
		   message = CASE WHEN excluded.message = '' THEN message ELSE excluded.message END`,
		r.ID[:], r.PublicKey, r.Name, encodeAddrs(r.Addresses), unix(r.ReceivedAt), r.LastAddr, idBytes(r.Via),
		r.Introduced, r.Note, r.Message, unix(r.ReceivedAt))
	return err
}

// idBytes stores a zero ID (nobody) as an empty blob.
func idBytes(id identity.PeerID) []byte {
	if id == (identity.PeerID{}) {
		return []byte{}
	}
	return id[:]
}

const requestCols = `peer_id, public_key, name, addresses, received_at, last_addr, via_friend, introduced, note, message, first_received_at`

func scanRequest(sc interface{ Scan(...any) error }) (FriendRequest, error) {
	var r FriendRequest
	var id []byte
	var addrs string
	var at, first int64
	var via []byte
	if err := sc.Scan(&id, &r.PublicKey, &r.Name, &addrs, &at, &r.LastAddr, &via,
		&r.Introduced, &r.Note, &r.Message, &first); err != nil {
		return r, err
	}
	r.ID, r.Addresses, r.ReceivedAt, r.FirstReceivedAt = peerID(id), decodeAddrs(addrs), fromUnix(at), fromUnix(first)
	if len(via) > 0 {
		r.Via = peerID(via)
	}
	return r, nil
}

// FriendRequest returns one pending request.
func (s *Store) FriendRequest(ctx context.Context, id identity.PeerID) (FriendRequest, error) {
	r, err := scanRequest(s.db.QueryRowContext(ctx, `SELECT `+requestCols+` FROM friend_requests WHERE peer_id = ?`, id[:]))
	if errors.Is(err, sql.ErrNoRows) {
		return r, ErrNotFound
	}
	return r, err
}

// FriendRequests lists pending requests, newest first. That's by when each
// was first received (a refresh keeps the rowid): requests are repeated all
// the time, which mustn't reorder the list.
func (s *Store) FriendRequests(ctx context.Context) ([]FriendRequest, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+requestCols+` FROM friend_requests ORDER BY rowid DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []FriendRequest
	for rows.Next() {
		r, err := scanRequest(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// CountFriendRequests returns the number of pending requests.
func (s *Store) CountFriendRequests(ctx context.Context) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM friend_requests`).Scan(&n)
	return n, err
}

// DeleteFriendRequest drops a pending request.
func (s *Store) DeleteFriendRequest(ctx context.Context, id identity.PeerID) error {
	return s.expectOne(s.db.ExecContext(ctx, `DELETE FROM friend_requests WHERE peer_id = ?`, id[:]))
}

// DeleteFriendRequestsBefore drops the requests last refreshed before t
// and returns how many there were.
func (s *Store) DeleteFriendRequestsBefore(ctx context.Context, t time.Time) (int, error) {
	return s.deleted(s.db.ExecContext(ctx, `DELETE FROM friend_requests WHERE received_at < ?`, unix(t)))
}

// RejectFriendRequest drops a pending request and remembers when.
func (s *Store) RejectFriendRequest(ctx context.Context, id identity.PeerID, at time.Time) error {
	n, err := s.rejectRequests(ctx, at, `peer_id = ?`, id[:])
	if err == nil && n == 0 {
		return ErrNotFound
	}
	return err
}

// RejectFriendRequests rejects every pending request and returns how many
// there were.
func (s *Store) RejectFriendRequests(ctx context.Context, at time.Time) (int, error) {
	return s.rejectRequests(ctx, at, `TRUE`)
}

func (s *Store) rejectRequests(ctx context.Context, at time.Time, where string, args ...any) (n int, err error) {
	err = s.tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO rejected_requests (peer_id, rejected_at)
			SELECT peer_id, ? FROM friend_requests WHERE `+where, append([]any{unix(at)}, args...)...); err != nil {
			return err
		}
		var err error
		n, err = s.deleted(tx.ExecContext(ctx, `DELETE FROM friend_requests WHERE `+where, args...))
		return err
	})
	return n, err
}

// RequestRejected reports whether we remember rejecting id's request.
func (s *Store) RequestRejected(ctx context.Context, id identity.PeerID) (bool, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM rejected_requests WHERE peer_id = ?`, id[:]).Scan(&n)
	return n > 0, err
}

// ForgetRejectionsBefore forgets the requests rejected before t.
func (s *Store) ForgetRejectionsBefore(ctx context.Context, t time.Time) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM rejected_requests WHERE rejected_at < ?`, unix(t))
	return err
}

func (s *Store) deleted(res sql.Result, err error) (int, error) {
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	return int(n), err
}

// Block adds a key to the deny list and removes it as a friend, as a
// pending request and as a suggestion.
func (s *Store) Block(ctx context.Context, b BlockedPeer) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO blocked (peer_id, public_key, name, blocked_at) VALUES (?, ?, ?, ?)
			 ON CONFLICT(peer_id) DO UPDATE SET name = excluded.name`,
			b.ID[:], b.PublicKey, b.Name, unix(b.BlockedAt)); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM friends WHERE peer_id = ?`, b.ID[:]); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM friend_requests WHERE peer_id = ?`, b.ID[:]); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM suggestions WHERE peer_id = ?`, b.ID[:]); err != nil {
			return err
		}
		return forgetIntroducer(ctx, tx, b.ID)
	})
}

// Unblock removes a key from the deny list.
func (s *Store) Unblock(ctx context.Context, id identity.PeerID) error {
	return s.expectOne(s.db.ExecContext(ctx, `DELETE FROM blocked WHERE peer_id = ?`, id[:]))
}

// IsBlocked reports whether a key is on the deny list.
func (s *Store) IsBlocked(ctx context.Context, id identity.PeerID) (bool, error) {
	var one int
	err := s.db.QueryRowContext(ctx, `SELECT 1 FROM blocked WHERE peer_id = ?`, id[:]).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// BlockedPeers lists the deny list, most recently blocked first.
func (s *Store) BlockedPeers(ctx context.Context) ([]BlockedPeer, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT peer_id, public_key, name, blocked_at FROM blocked ORDER BY blocked_at DESC, peer_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []BlockedPeer
	for rows.Next() {
		var b BlockedPeer
		var id []byte
		var at int64
		if err := rows.Scan(&id, &b.PublicKey, &b.Name, &at); err != nil {
			return nil, err
		}
		b.ID, b.BlockedAt = peerID(id), fromUnix(at)
		out = append(out, b)
	}
	return out, rows.Err()
}

func (s *Store) tx(ctx context.Context, fn func(*sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		tx.Rollback()
		return err
	}
	return tx.Commit()
}
