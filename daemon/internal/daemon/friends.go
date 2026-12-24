// SPDX-License-Identifier: GPL-3.0-or-later

package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/user"
	"slices"
	"strings"
	"time"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/api"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/control"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/filelist"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/identity"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/peer"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/store"
)

const (
	settingName           = "identity.name"
	settingAcceptRequests = "friends.acceptRequests"
)

// friends serves the identity.* and friends.* methods and turns peer
// events into notifications.
type friends struct {
	id  *identity.Identity
	db  *store.Store
	pm  *peer.Manager
	fl  *filelist.Service
	srv *control.Server
}

// defaultName picks a display name until the user sets one: the OS user
// name (without a Windows domain), else the host name.
func defaultName() string {
	if u, err := user.Current(); err == nil {
		name := u.Username
		if i := strings.LastIndexAny(name, `\/`); i >= 0 {
			name = name[i+1:]
		}
		if n := identity.CleanName(name); n != "" {
			return n
		}
	}
	if h, err := os.Hostname(); err == nil {
		return identity.CleanName(h)
	}
	return "Relvia user"
}

// loadFriendSettings reads the saved display name and request setting.
func loadFriendSettings(ctx context.Context, db *store.Store) (name string, acceptRequests bool, err error) {
	name, ok, err := db.Setting(ctx, settingName)
	if err != nil {
		return "", false, err
	}
	if !ok || name == "" {
		name = defaultName()
	}
	v, ok, err := db.Setting(ctx, settingAcceptRequests)
	if err != nil {
		return "", false, err
	}
	// Friend requests are on unless turned off.
	return name, !ok || v != "false", nil
}

func (f *friends) register(srv *control.Server) {
	srv.Register("identity.get", f.identityGet)
	srv.Register("identity.setName", f.setName)
	srv.Register("identity.friendCode", f.friendCode)
	srv.Register("friends.list", f.list)
	srv.Register("friends.parseCode", f.parseCode)
	srv.Register("friends.add", f.add)
	srv.Register("friends.remove", f.remove)
	srv.Register("friends.rename", f.rename)
	srv.Register("friends.block", f.block)
	srv.Register("friends.unblock", f.unblock)
	srv.Register("friends.blocked", f.blockedList)
	srv.Register("friends.requests", f.requests)
	srv.Register("friends.acceptRequest", f.acceptRequest)
	srv.Register("friends.rejectRequest", f.rejectRequest)
	srv.Register("friends.rejectAll", f.rejectAll)
	srv.Register("friends.introduce", f.introduce)
	srv.Register("friends.suggestions", f.suggestions)
	srv.Register("friends.acceptSuggestions", f.acceptSuggestions)
	srv.Register("friends.dismissSuggestions", f.dismissSuggestions)
	srv.Register("friends.getSettings", f.getSettings)
	srv.Register("friends.setSettings", f.setSettings)
}

// onEvent forwards peer events as control notifications (topic "friend").
func (f *friends) onEvent(ev peer.Event) {
	switch ev.Kind {
	case peer.FriendChanged:
		if st, ok := f.pm.Friend(ev.ID); ok {
			f.srv.Broadcast("friend.status", f.toAPI(st))
		}
	case peer.FriendsChanged:
		f.srv.Broadcast("friend.listChanged", struct{}{})
	case peer.RequestsChanged:
		n, err := f.db.CountFriendRequests(context.Background())
		if err == nil {
			f.srv.Broadcast("friend.requestsChanged", api.RequestsChanged{Count: n})
		}
	case peer.BlockedChanged:
		f.srv.Broadcast("friend.blockedChanged", struct{}{})
	case peer.SuggestionsChanged:
		f.srv.Broadcast("friend.suggestionsChanged", struct{}{})
	}
}

func timePtr(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}

// toAPI is a friend for the API, with what we have of their file list.
func (f *friends) toAPI(st peer.FriendStatus) api.Friend {
	out := toAPIFriend(st)
	if f.fl != nil {
		info := f.fl.Info(st.ID)
		out.SharedFiles, out.SharedBytes = info.Files, info.Bytes
		out.ListState, out.ListError = info.State, info.Error
		out.ListSyncedAt = timePtr(info.SyncedAt)
	} else {
		out.ListState = filelist.StateNone
	}
	return out
}

func toAPIFriend(st peer.FriendStatus) api.Friend {
	out := api.Friend{
		ID:          st.ID.String(),
		Fingerprint: st.ID.Fingerprint(),
		Name:        st.Name,
		Nickname:    st.Nickname,
		State:       string(st.State),
		Address:     st.Address,
		Addresses:   st.Addresses,
		ConnectedAt: timePtr(st.ConnectedAt),
		LastSeenAt:  timePtr(st.LastSeenAt),
		AddedAt:     st.AddedAt,
		RequestSent: st.RequestSent,
		LastError:   st.LastError,
		Version:     st.Version,

		UploadLimit:   st.UploadLimit,
		DownloadLimit: st.DownloadLimit,

		Reach:          string(st.Reach),
		ReachPort:      string(st.ReachPort),
		Via:            st.Via,
		Unreachable:    st.Unreachable,
		FailedAttempts: st.ReachFails,
	}
	if st.IntroducedBy != (identity.PeerID{}) {
		out.IntroducedBy = st.IntroducedBy.String()
	}
	if st.RelayedBy != (identity.PeerID{}) {
		out.RelayedBy = st.RelayedBy.String()
	}
	if st.RequestVia != (identity.PeerID{}) {
		out.RequestVia = st.RequestVia.String()
	}
	if st.SuggestedBy != (identity.PeerID{}) {
		out.SuggestedBy = st.SuggestedBy.String()
	}
	if out.Addresses == nil {
		out.Addresses = []string{}
	}
	if st.RTT > 0 {
		ms := float64(st.RTT.Microseconds()) / 1000
		out.LatencyMs = &ms
	}
	return out
}

func (f *friends) identity() (api.Identity, error) {
	code, err := f.pm.FriendCode()
	if err != nil {
		return api.Identity{}, err
	}
	out := api.Identity{
		ID:            f.id.ID.String(),
		Fingerprint:   f.id.ID.Fingerprint(),
		Name:          f.pm.Name(),
		FriendCode:    code,
		Addresses:     f.pm.Addresses(),
		CodeReach:     string(f.pm.CodeReach()),
		ListenAddress: f.pm.ListenAddress(),
	}
	if out.Addresses == nil {
		out.Addresses = []string{}
	}
	if err := f.pm.ListenError(); err != nil {
		out.ListenError = err.Error()
	}
	return out, nil
}

func (f *friends) identityGet(context.Context, *control.Session, json.RawMessage) (any, error) {
	return f.identity()
}

func (f *friends) setName(ctx context.Context, _ *control.Session, p json.RawMessage) (any, error) {
	var req api.SetNameParams
	if err := control.DecodeParams(p, &req); err != nil {
		return nil, err
	}
	name := identity.CleanName(req.Name)
	if name == "" {
		return nil, control.InvalidParams("the name can't be empty")
	}
	if err := f.db.SetSetting(ctx, settingName, name); err != nil {
		return nil, err
	}
	f.pm.SetName(name)
	id, err := f.identity()
	if err != nil {
		return nil, err
	}
	f.srv.Broadcast("identity.changed", id)
	return id, nil
}

func (f *friends) friendCode(context.Context, *control.Session, json.RawMessage) (any, error) {
	code, err := f.pm.FriendCode()
	if err != nil {
		return nil, err
	}
	return api.FriendCode{Code: code, Fingerprint: f.id.ID.Fingerprint()}, nil
}

func (f *friends) list(context.Context, *control.Session, json.RawMessage) (any, error) {
	out := []api.Friend{}
	for _, st := range f.pm.Friends() {
		out = append(out, f.toAPI(st))
	}
	return out, nil
}

func decodeCode(p json.RawMessage) (*identity.FriendCode, api.FriendCodeParams, error) {
	var req api.FriendCodeParams
	if err := control.DecodeParams(p, &req); err != nil {
		return nil, req, err
	}
	code, err := identity.ParseFriendCode(req.Code)
	if err != nil {
		return nil, req, control.InvalidParams("%v", err)
	}
	return code, req, nil
}

func (f *friends) parseCode(ctx context.Context, _ *control.Session, p json.RawMessage) (any, error) {
	code, _, err := decodeCode(p)
	if err != nil {
		return nil, err
	}
	info := api.FriendCodeInfo{
		ID:          code.ID.String(),
		Fingerprint: code.ID.Fingerprint(),
		Name:        code.DisplayName,
		Addresses:   code.Addresses,
		CreatedAt:   code.CreatedAt,
		IsSelf:      code.ID == f.id.ID,
	}
	_, info.IsFriend = f.pm.Friend(code.ID)
	if info.IsBlocked, err = f.db.IsBlocked(ctx, code.ID); err != nil {
		return nil, err
	}
	if _, err := f.db.FriendRequest(ctx, code.ID); err == nil {
		info.HasRequest = true
	} else if !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	return info, nil
}

func (f *friends) add(ctx context.Context, _ *control.Session, p json.RawMessage) (any, error) {
	code, req, err := decodeCode(p)
	if err != nil {
		return nil, err
	}
	st, err := f.pm.AddFriend(ctx, code, req.Nickname)
	if err != nil {
		return nil, peerError(err)
	}
	return f.toAPI(st), nil
}

// peerError maps manager errors to control errors.
func peerError(err error) error {
	switch {
	case errors.Is(err, peer.ErrNotFound):
		return &control.Error{Code: control.CodeNotFound, Message: err.Error()}
	case errors.Is(err, peer.ErrSelf), errors.Is(err, peer.ErrExists),
		errors.Is(err, peer.ErrIntroductionsOff), errors.Is(err, peer.ErrNeverConnected),
		errors.Is(err, peer.ErrSuggestVersion), errors.Is(err, peer.ErrNoRequests),
		errors.Is(err, peer.ErrBadIntroduction):
		return control.InvalidParams("%v", err)
	}
	return err
}

// resolve turns a full ID, fingerprint or unambiguous prefix into a peer ID
// among the given candidates. A full ID must be one of them too.
func resolve(s string, candidates []identity.PeerID) (identity.PeerID, error) {
	if id, err := identity.ParsePeerID(s); err == nil {
		if !slices.Contains(candidates, id) {
			return identity.PeerID{}, &control.Error{Code: control.CodeNotFound, Message: "no friend or request matches " + s}
		}
		return id, nil
	}
	prefix := identity.NormalizeFingerprint(s)
	if len(prefix) < 4 {
		return identity.PeerID{}, control.InvalidParams("give a friend ID or fingerprint (at least 4 characters)")
	}
	var found []identity.PeerID
	for _, c := range candidates {
		if strings.HasPrefix(c.String(), prefix) {
			found = append(found, c)
		}
	}
	switch len(found) {
	case 0:
		return identity.PeerID{}, &control.Error{Code: control.CodeNotFound, Message: "no friend or request matches " + s}
	case 1:
		return found[0], nil
	}
	return identity.PeerID{}, control.InvalidParams("%q matches more than one; give more characters", s)
}

func (f *friends) friendIDs() []identity.PeerID { return f.pm.FriendIDs() }

func (f *friends) requestIDs(ctx context.Context) ([]identity.PeerID, error) {
	reqs, err := f.db.FriendRequests(ctx)
	var ids []identity.PeerID
	for _, r := range reqs {
		ids = append(ids, r.ID)
	}
	return ids, err
}

func (f *friends) blockedIDs(ctx context.Context) ([]identity.PeerID, error) {
	bl, err := f.db.BlockedPeers(ctx)
	var ids []identity.PeerID
	for _, b := range bl {
		ids = append(ids, b.ID)
	}
	return ids, err
}

// target decodes {"id": ...} and resolves it among the IDs from sources.
func target(p json.RawMessage, sources ...func() ([]identity.PeerID, error)) (identity.PeerID, error) {
	var req api.FriendIDParams
	if err := control.DecodeParams(p, &req); err != nil {
		return identity.PeerID{}, err
	}
	var all []identity.PeerID
	for _, src := range sources {
		ids, err := src()
		if err != nil {
			return identity.PeerID{}, err
		}
		all = append(all, ids...)
	}
	return resolve(req.ID, all)
}

func (f *friends) friendsSrc() ([]identity.PeerID, error) { return f.friendIDs(), nil }

func (f *friends) remove(ctx context.Context, _ *control.Session, p json.RawMessage) (any, error) {
	id, err := target(p, f.friendsSrc)
	if err != nil {
		return nil, err
	}
	return true, peerError(f.pm.RemoveFriend(ctx, id))
}

func (f *friends) rename(ctx context.Context, _ *control.Session, p json.RawMessage) (any, error) {
	var req api.FriendRenameParams
	if err := control.DecodeParams(p, &req); err != nil {
		return nil, err
	}
	id, err := resolve(req.ID, f.friendIDs())
	if err != nil {
		return nil, err
	}
	if err := f.pm.RenameFriend(ctx, id, req.Nickname); err != nil {
		return nil, peerError(err)
	}
	st, _ := f.pm.Friend(id)
	return f.toAPI(st), nil
}

func (f *friends) block(ctx context.Context, _ *control.Session, p json.RawMessage) (any, error) {
	id, err := target(p, f.friendsSrc, func() ([]identity.PeerID, error) { return f.requestIDs(ctx) })
	if err != nil {
		return nil, err
	}
	return true, peerError(f.pm.Block(ctx, id))
}

func (f *friends) unblock(ctx context.Context, _ *control.Session, p json.RawMessage) (any, error) {
	id, err := target(p, func() ([]identity.PeerID, error) { return f.blockedIDs(ctx) })
	if err != nil {
		return nil, err
	}
	return true, peerError(f.pm.Unblock(ctx, id))
}

func (f *friends) blockedList(ctx context.Context, _ *control.Session, _ json.RawMessage) (any, error) {
	bl, err := f.db.BlockedPeers(ctx)
	if err != nil {
		return nil, err
	}
	out := []api.BlockedPeer{}
	for _, b := range bl {
		out = append(out, api.BlockedPeer{ID: b.ID.String(), Fingerprint: b.ID.Fingerprint(), Name: b.Name, BlockedAt: b.BlockedAt})
	}
	return out, nil
}

func (f *friends) requests(ctx context.Context, _ *control.Session, _ json.RawMessage) (any, error) {
	reqs, err := f.db.FriendRequests(ctx)
	if err != nil {
		return nil, err
	}
	out := []api.FriendRequest{}
	for _, r := range reqs {
		out = append(out, toAPIRequest(r))
	}
	return out, nil
}

func toAPIRequest(r store.FriendRequest) api.FriendRequest {
	out := api.FriendRequest{
		ID: r.ID.String(), Fingerprint: r.ID.Fingerprint(), Name: r.Name,
		Addresses: r.Addresses, Address: r.LastAddr, ReceivedAt: r.ReceivedAt,
		FirstReceivedAt: r.FirstReceivedAt,
		Introduced:      r.Introduced, Note: r.Note, Message: r.Message,
	}
	if r.Via != (identity.PeerID{}) {
		out.Via = r.Via.String()
	}
	return out
}

func (f *friends) acceptRequest(ctx context.Context, _ *control.Session, p json.RawMessage) (any, error) {
	id, err := target(p, func() ([]identity.PeerID, error) { return f.requestIDs(ctx) })
	if err != nil {
		return nil, err
	}
	st, err := f.pm.AcceptRequest(ctx, id)
	if err != nil {
		return nil, peerError(err)
	}
	return f.toAPI(st), nil
}

func (f *friends) rejectRequest(ctx context.Context, _ *control.Session, p json.RawMessage) (any, error) {
	id, err := target(p, func() ([]identity.PeerID, error) { return f.requestIDs(ctx) })
	if err != nil {
		return nil, err
	}
	return true, peerError(f.pm.RejectRequest(ctx, id))
}

func (f *friends) rejectAll(ctx context.Context, _ *control.Session, _ json.RawMessage) (any, error) {
	n, err := f.pm.RejectAllRequests(ctx)
	if err != nil {
		return nil, err
	}
	return api.RejectAllResult{Rejected: n}, nil
}

// resolveAll resolves each of list among candidates.
func resolveAll(list []string, candidates []identity.PeerID) ([]identity.PeerID, error) {
	var out []identity.PeerID
	for _, s := range list {
		id, err := resolve(s, candidates)
		if err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, nil
}

func (f *friends) introduce(ctx context.Context, _ *control.Session, p json.RawMessage) (any, error) {
	var req api.IntroduceParams
	if err := control.DecodeParams(p, &req); err != nil {
		return nil, err
	}
	all := f.friendIDs()
	id, err := resolve(req.ID, all)
	if err != nil {
		return nil, err
	}
	to, err := resolveAll(req.To, all)
	if err != nil {
		return nil, err
	}
	delivered, err := f.pm.Introduce(ctx, id, to, req.Note)
	if err != nil {
		return nil, peerError(err)
	}
	if delivered {
		return api.IntroduceResult{State: api.IntroductionDelivered}, nil
	}
	return api.IntroduceResult{State: api.IntroductionQueued}, nil
}

func (f *friends) suggestions(ctx context.Context, _ *control.Session, _ json.RawMessage) (any, error) {
	list, err := f.db.Suggestions(ctx)
	if err != nil {
		return nil, err
	}
	out := []api.Suggestion{}
	at := map[identity.PeerID]int{} // where each person is in out
	for _, g := range list {
		i, ok := at[g.ID]
		if !ok {
			i = len(out)
			at[g.ID] = i
			out = append(out, api.Suggestion{ID: g.ID.String(), Fingerprint: g.ID.Fingerprint(), Name: g.Name})
		}
		out[i].From = append(out[i].From, api.SuggestionFrom{By: g.By.String(), Note: g.Note, ReceivedAt: g.ReceivedAt})
	}
	return out, nil
}

// resolveSuggested resolves IDs among the people suggested to us.
func (f *friends) resolveSuggested(ctx context.Context, ids []string) ([]identity.PeerID, error) {
	list, err := f.db.Suggestions(ctx)
	if err != nil {
		return nil, err
	}
	var all []identity.PeerID
	for _, g := range list {
		if !slices.Contains(all, g.ID) {
			all = append(all, g.ID)
		}
	}
	return resolveAll(ids, all)
}

func (f *friends) acceptSuggestions(ctx context.Context, _ *control.Session, p json.RawMessage) (any, error) {
	var req api.AcceptSuggestionsParams
	if err := control.DecodeParams(p, &req); err != nil {
		return nil, err
	}
	ids, err := f.resolveSuggested(ctx, req.IDs)
	if err != nil {
		return nil, err
	}
	n, err := f.pm.AcceptSuggestions(ctx, ids, req.Message)
	if err != nil {
		return nil, peerError(err)
	}
	return api.AcceptSuggestionsResult{Added: n}, nil
}

func (f *friends) dismissSuggestions(ctx context.Context, _ *control.Session, p json.RawMessage) (any, error) {
	var req api.DismissSuggestionsParams
	if err := control.DecodeParams(p, &req); err != nil {
		return nil, err
	}
	ids, err := f.resolveSuggested(ctx, req.IDs)
	if err != nil {
		return nil, err
	}
	return true, f.pm.DismissSuggestions(ctx, ids)
}

func (f *friends) getSettings(context.Context, *control.Session, json.RawMessage) (any, error) {
	return api.FriendSettings{AcceptRequests: f.pm.AcceptRequests()}, nil
}

func (f *friends) setSettings(ctx context.Context, _ *control.Session, p json.RawMessage) (any, error) {
	var req api.FriendSettings
	if err := control.DecodeParams(p, &req); err != nil {
		return nil, err
	}
	v := "false"
	if req.AcceptRequests {
		v = "true"
	}
	if err := f.db.SetSetting(ctx, settingAcceptRequests, v); err != nil {
		return nil, err
	}
	f.pm.SetAcceptRequests(req.AcceptRequests)
	f.srv.Broadcast("friend.settingsChanged", req)
	return req, nil
}
