// SPDX-License-Identifier: GPL-3.0-or-later

// Package api defines the request and result types of the control API,
// shared by the daemon and the CLI. The GUI mirrors these in C++.
//
// JSON field names are camelCase. Paths are always daemon-side paths.
package api

import "time"

// Status is the result of daemon.status.
type Status struct {
	Version       string    `json:"version"`
	APIVersion    int       `json:"apiVersion"`
	OS            string    `json:"os"`   // GOOS: windows, linux, ...
	Arch          string    `json:"arch"` // GOARCH: amd64, arm64, ...
	Hostname      string    `json:"hostname"`
	PID           int       `json:"pid"`
	StartedAt     time.Time `json:"startedAt"`
	UptimeSeconds int64     `json:"uptimeSeconds"`
	DataDir       string    `json:"dataDir"`
	PathSeparator string    `json:"pathSeparator"`
}

// SubscribeParams is the request of daemon.subscribe / daemon.unsubscribe.
// Topics are event name prefixes such as "download" or "friend"; "*" means
// every topic.
type SubscribeParams struct {
	Topics []string `json:"topics"`
}

// SubscribeResult lists the session's topics after the change.
type SubscribeResult struct {
	Topics []string `json:"topics"`
}

// RemoteStatus is the result of remote.status.
type RemoteStatus struct {
	Enabled bool   `json:"enabled"`
	Listen  string `json:"listen"` // configured address, e.g. ":47531"
	// Listening is true when the listener is up; Address is the actual
	// address (with the real port if Listen used port 0).
	Listening bool   `json:"listening"`
	Address   string `json:"address,omitempty"`
	Error     string `json:"error,omitempty"` // why the listener isn't up
	// ManagedByCommandLine means --remote-listen / RELVIA_REMOTE_LISTEN
	// controls the listener and remote.configure is refused.
	ManagedByCommandLine bool   `json:"managedByCommandLine"`
	Fingerprint          string `json:"fingerprint"` // SHA-256 of the control certificate, AA:BB:...
	ActivePairingCodes   int    `json:"activePairingCodes"`
}

// RemoteConfigureParams is the request of remote.configure.
type RemoteConfigureParams struct {
	Enabled bool   `json:"enabled"`
	Listen  string `json:"listen"`
}

// PairingCode is the result of remote.createPairingCode.
type PairingCode struct {
	Code      string    `json:"code"`
	ExpiresAt time.Time `json:"expiresAt"`
	Listening bool      `json:"listening"` // false: the code is useless until remote control is enabled
}

// PairProveParams is the request of pair.prove (public method).
type PairProveParams struct {
	Proof string `json:"proof"` // base64 HMAC(code, "relvia-pair-v1/controller\0" || fingerprint)
	Name  string `json:"name"`  // controller display name, e.g. the GUI machine's host name
}

// PairProveResult is the result of pair.prove.
type PairProveResult struct {
	ControllerID string `json:"controllerId"`
	Token        string `json:"token"`
	DaemonProof  string `json:"daemonProof"` // base64 HMAC(code, "relvia-pair-v1/daemon\0" || fingerprint)
}

// LoginParams is the request of auth.login (public method).
type LoginParams struct {
	ControllerID string `json:"controllerId"`
	Token        string `json:"token"`
}

// Controller describes a paired GUI (controllers.list).
type Controller struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	CreatedAt  time.Time  `json:"createdAt"`
	LastSeenAt *time.Time `json:"lastSeenAt,omitempty"`
	LastAddr   string     `json:"lastAddr,omitempty"`
	Connected  bool       `json:"connected"` // has a live session now
	Current    bool       `json:"current"`   // is the caller
}

// ControllerIDParams identifies a controller (controllers.revoke).
type ControllerIDParams struct {
	ID string `json:"id"`
}

// ControllerRenameParams is the request of controllers.rename.
type ControllerRenameParams struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// FSRoot is a starting point for browsing the daemon's filesystem.
type FSRoot struct {
	Path string `json:"path"`
	Name string `json:"name"`
}

// FSListParams is the request of fs.listDirectory.
type FSListParams struct {
	Path     string `json:"path"`
	DirsOnly bool   `json:"dirsOnly"`
}

// FSEntry is one directory entry.
type FSEntry struct {
	Name    string    `json:"name"`
	IsDir   bool      `json:"isDir"`
	Size    int64     `json:"size"`
	ModTime time.Time `json:"modTime"`
	Hidden  bool      `json:"hidden"`
}

// FSListing is the result of fs.listDirectory.
type FSListing struct {
	Path      string    `json:"path"`             // cleaned absolute path
	Parent    string    `json:"parent,omitempty"` // empty at a root
	Entries   []FSEntry `json:"entries"`
	Truncated bool      `json:"truncated"` // more than the listing limit
}

// Identity is the result of identity.get.
type Identity struct {
	ID          string   `json:"id"`          // full peer ID (base32)
	Fingerprint string   `json:"fingerprint"` // RLV-XXXX-XXXX-XXXX
	Name        string   `json:"name"`        // display name sent to friends
	FriendCode  string   `json:"friendCode"`
	Addresses   []string `json:"addresses"` // what the friend code advertises
	// ListenAddress is the bound peer (UDP) address; ListenError says why
	// the port couldn't be opened.
	ListenAddress string `json:"listenAddress,omitempty"`
	ListenError   string `json:"listenError,omitempty"`
}

// SetNameParams is the request of identity.setName.
type SetNameParams struct {
	Name string `json:"name"`
}

// FriendCode is the result of identity.friendCode.
type FriendCode struct {
	Code        string `json:"code"`
	Fingerprint string `json:"fingerprint"`
}

// Friend states.
const (
	FriendOffline    = "offline"
	FriendConnecting = "connecting"
	FriendOnline     = "online"
)

// Friend is one entry of friends.list (and the friend.status event).
type Friend struct {
	ID          string `json:"id"`
	Fingerprint string `json:"fingerprint"`
	Name        string `json:"name"`     // the name they chose
	Nickname    string `json:"nickname"` // our local name for them ("" if none)
	State       string `json:"state"`    // offline, connecting, online
	// Address is the remote address of the live connection.
	Address     string     `json:"address,omitempty"`
	Addresses   []string   `json:"addresses"` // known addresses to dial
	LatencyMs   *float64   `json:"latencyMs,omitempty"`
	ConnectedAt *time.Time `json:"connectedAt,omitempty"`
	LastSeenAt  *time.Time `json:"lastSeenAt,omitempty"`
	AddedAt     time.Time  `json:"addedAt"`
	// RequestSent: we reached them, but they haven't added us yet, so our
	// connection was recorded as a friend request.
	RequestSent bool `json:"requestSent"`
	// LastError is why the last connection attempt failed.
	LastError string `json:"lastError,omitempty"`

	// Our copy of their file list: what they share with us.
	SharedFiles int64 `json:"sharedFiles"`
	SharedBytes int64 `json:"sharedBytes"`
	// ListState: none (not received yet), syncing, synced or error (the
	// last transfer failed; ListError says why).
	ListState    string     `json:"listState"`
	ListError    string     `json:"listError,omitempty"`
	ListSyncedAt *time.Time `json:"listSyncedAt,omitempty"`
}

// FriendCodeParams is the request of friends.parseCode and friends.add.
type FriendCodeParams struct {
	Code     string `json:"code"`
	Nickname string `json:"nickname,omitempty"` // friends.add only
}

// FriendCodeInfo is the result of friends.parseCode: what a pasted code
// contains, for the Add Friend dialog's live validation.
type FriendCodeInfo struct {
	ID          string    `json:"id"`
	Fingerprint string    `json:"fingerprint"`
	Name        string    `json:"name"`
	Addresses   []string  `json:"addresses"`
	CreatedAt   time.Time `json:"createdAt"`
	IsSelf      bool      `json:"isSelf"`
	IsFriend    bool      `json:"isFriend"`
	IsBlocked   bool      `json:"isBlocked"`  // adding them lifts the block
	HasRequest  bool      `json:"hasRequest"` // they already sent us a request
}

// FriendIDParams identifies a friend, request or blocked peer. The ID may
// be the full ID, a fingerprint, or an unambiguous prefix of either.
type FriendIDParams struct {
	ID string `json:"id"`
}

// FriendRenameParams is the request of friends.rename.
type FriendRenameParams struct {
	ID       string `json:"id"`
	Nickname string `json:"nickname"` // "" clears it
}

// FriendRequest is a pending request (friends.requests).
type FriendRequest struct {
	ID          string    `json:"id"`
	Fingerprint string    `json:"fingerprint"`
	Name        string    `json:"name"`
	Addresses   []string  `json:"addresses"`
	Address     string    `json:"address"` // where the request came from
	ReceivedAt  time.Time `json:"receivedAt"`
}

// BlockedPeer is an entry of friends.blocked.
type BlockedPeer struct {
	ID          string    `json:"id"`
	Fingerprint string    `json:"fingerprint"`
	Name        string    `json:"name"`
	BlockedAt   time.Time `json:"blockedAt"`
}

// FriendSettings is the result of friends.getSettings and the request of
// friends.setSettings.
type FriendSettings struct {
	// AcceptRequests lets people who added us ask to be added back.
	AcceptRequests bool `json:"acceptRequests"`
}

// RequestsChanged is the friend.requestsChanged event.
type RequestsChanged struct {
	Count int `json:"count"`
}

// Share is an entry of shares.list.
type Share struct {
	ID         int64    `json:"id"`
	Path       string   `json:"path"` // daemon-side absolute path
	Name       string   `json:"name"` // name friends see
	AllFriends bool     `json:"allFriends"`
	Friends    []string `json:"friends"` // friend IDs, when allFriends is false
	Threads    int      `json:"threads"` // hashing threads; 0 = automatic
	Files      int64    `json:"files"`   // fully indexed files
	Bytes      int64    `json:"bytes"`
	// Error is set when the share can't be scanned (e.g. folder missing).
	Error string `json:"error,omitempty"`
	// WatchEnabled is the share's "watch for changes" setting.
	WatchEnabled bool `json:"watchEnabled"`
	// Watch is whether changes are seen live: "watching", "off" (setting),
	// "tooManyFolders" (found by rescans instead) or "unavailable".
	Watch string `json:"watch"`
	// RescanMinutes is the full-rescan interval; 0 = the daemon default
	// (DefaultRescanMinutes says what that is).
	RescanMinutes        int       `json:"rescanMinutes"`
	DefaultRescanMinutes int       `json:"defaultRescanMinutes"` // 0 = periodic rescans off
	CreatedAt            time.Time `json:"createdAt"`
}

// ShareAddParams is the request of shares.add.
type ShareAddParams struct {
	Path       string   `json:"path"`
	Name       string   `json:"name,omitempty"`       // default: folder name
	AllFriends *bool    `json:"allFriends,omitempty"` // default true
	Friends    []string `json:"friends,omitempty"`
	Threads    int      `json:"threads,omitempty"`
	Watch      *bool    `json:"watch,omitempty"` // default true
	// RescanMinutes: full-rescan interval, 0 = the daemon default.
	RescanMinutes int `json:"rescanMinutes,omitempty"`
}

// ShareUpdateParams is the request of shares.update; absent fields are
// unchanged.
type ShareUpdateParams struct {
	ID         int64     `json:"id"`
	Name       *string   `json:"name,omitempty"`
	AllFriends *bool     `json:"allFriends,omitempty"`
	Friends    *[]string `json:"friends,omitempty"`
	Threads    *int      `json:"threads,omitempty"`
	Watch      *bool     `json:"watch,omitempty"`
	// RescanMinutes: full-rescan interval, 0 = the daemon default.
	RescanMinutes *int `json:"rescanMinutes,omitempty"`
}

// ShareIDParams identifies a share (shares.remove). For shares.rescan, an
// absent or zero ID means every share.
type ShareIDParams struct {
	ID int64 `json:"id"`
}

// Index states.
const (
	IndexIdle     = "idle"
	IndexScanning = "scanning"
	IndexHashing  = "hashing"
	IndexPaused   = "paused"
)

// IndexStatus is the result of index.status and the index.progress event.
// Counters cover the current burst of work and reset once it's idle.
type IndexStatus struct {
	State       string  `json:"state"`
	FilesTotal  int64   `json:"filesTotal"`
	FilesDone   int64   `json:"filesDone"`
	BytesTotal  int64   `json:"bytesTotal"`
	BytesDone   int64   `json:"bytesDone"`
	BytesPerSec float64 `json:"bytesPerSec"`
	EtaSeconds  int64   `json:"etaSeconds"` // -1 if unknown
	CurrentPath string  `json:"currentPath,omitempty"`
	Errors      int64   `json:"errors"`   // files that couldn't be read
	Revision    int64   `json:"revision"` // index revision; changes when files do
}

// BrowseParams is the request of browse.list. ShareID 0 lists the
// friend's shares; Path is '/'-separated within the share.
type BrowseParams struct {
	Friend  string `json:"friend"`
	ShareID int64  `json:"shareId,omitempty"`
	Path    string `json:"path,omitempty"`
}

// BrowseFolder is a subfolder in a listing (a share at the top).
type BrowseFolder struct {
	ShareID int64  `json:"shareId"`
	Name    string `json:"name"`
	Files   int64  `json:"files"` // in it and below
	Bytes   int64  `json:"bytes"`
	// HasFolders says whether it has subfolders of its own.
	HasFolders bool `json:"hasFolders"`
}

// BrowseFile is a file in a listing.
type BrowseFile struct {
	Name    string     `json:"name"`
	Size    int64      `json:"size"`
	ModTime time.Time  `json:"modTime"`
	Hash    string     `json:"hash"` // root hash, hex
	Kind    string     `json:"kind"` // video, audio, image, archive, document, other
	Have    *LocalCopy `json:"have,omitempty"`
}

// LocalCopy is our own copy of a friend's file: same content, found in one
// of our shares (including ones shared with nobody).
type LocalCopy struct {
	ShareID   int64  `json:"shareId"`
	ShareName string `json:"shareName"`
	Path      string `json:"path"` // within the share, '/'-separated, with the file name
}

// BrowseListing is the result of browse.list. Lists are kept locally, so
// browsing works while the friend is offline.
type BrowseListing struct {
	Friend    string         `json:"friend"`
	ShareID   int64          `json:"shareId"`
	ShareName string         `json:"shareName,omitempty"`
	Path      string         `json:"path"`
	Online    bool           `json:"online"`
	Folders   []BrowseFolder `json:"folders"`
	Files     []BrowseFile   `json:"files"`
}

// SearchParams is the request of search.query.
type SearchParams struct {
	Text string `json:"text"`
	// Kinds: video, audio, image, archive, document, other (empty: all).
	Kinds      []string `json:"kinds,omitempty"`
	MinSize    int64    `json:"minSize,omitempty"`
	MaxSize    int64    `json:"maxSize,omitempty"` // 0: no limit
	Friends    []string `json:"friends,omitempty"` // empty: everyone
	OnlineOnly bool     `json:"onlineOnly,omitempty"`
	Limit      int      `json:"limit,omitempty"` // results; default 200, at most 1000
}

// SearchLocation is one copy of a found file.
type SearchLocation struct {
	Friend    string    `json:"friend"`
	ShareID   int64     `json:"shareId"`
	ShareName string    `json:"shareName"`
	Path      string    `json:"path"` // folder within the share
	Name      string    `json:"name"`
	ModTime   time.Time `json:"modTime"`
	Online    bool      `json:"online"`
}

// SearchResult groups every copy of the same content (hash and size).
type SearchResult struct {
	Hash    string  `json:"hash"`
	Size    int64   `json:"size"`
	Name    string  `json:"name"` // of the best-matching copy
	Kind    string  `json:"kind"`
	Score   float64 `json:"score"`
	Sources int     `json:"sources"` // friends with a copy
	Online  int     `json:"online"`  // of those, connected now
	Copies  int     `json:"copies"`  // matching copies (Locations may list fewer)
	// Locations lists the copies, best match first.
	Locations []SearchLocation `json:"locations"`
	Have      *LocalCopy       `json:"have,omitempty"` // we already have it
}

// SearchResults is the result of search.query.
type SearchResults struct {
	Results    []SearchResult `json:"results"`
	Total      int            `json:"total"`      // results before the limit
	TotalFiles int            `json:"totalFiles"` // matching files
	ElapsedMs  float64        `json:"elapsedMs"`
}

// FileListChanged is the filelist.changed event: a friend's list (or its
// sync state) changed.
type FileListChanged struct {
	Friend string `json:"friend"`
}
