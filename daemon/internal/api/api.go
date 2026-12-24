// SPDX-License-Identifier: GPL-3.0-or-later

// Package api defines the request and result types of the control API,
// shared by the daemon and the CLI. The GUI mirrors these in C++.
//
// JSON field names are camelCase. Paths are always daemon-side paths.
package api

import "time"

// Status is the result of daemon.status.
type Status struct {
	Version    string `json:"version"`
	APIVersion int    `json:"apiVersion"` // bumped for breaking changes only
	// Features added to the API since APIVersion (buildinfo.APIFeatures).
	Features      []string  `json:"features"`
	OS            string    `json:"os"`   // GOOS: windows, linux, ...
	Arch          string    `json:"arch"` // GOARCH: amd64, arm64, ...
	Hostname      string    `json:"hostname"`
	PID           int       `json:"pid"`
	StartedAt     time.Time `json:"startedAt"`
	UptimeSeconds int64     `json:"uptimeSeconds"`
	DataDir       string    `json:"dataDir"`
	LogDir        string    `json:"logDir"`
	// SetupDone is false until first-run setup is finished or skipped
	// (daemon.setupComplete); the GUI then offers its setup wizard.
	SetupDone     bool   `json:"setupDone"`
	PathSeparator string `json:"pathSeparator"`
	// Service is true when the daemon runs as the Windows service, shared
	// by the members of a local group. daemon.shutdown is then refused. Absent from older daemons: false.
	Service bool `json:"service,omitempty"`
}

// Stats is the result of stats.get: overall totals since the daemon began
// counting. They aren't broken down by friend or file, and friends never see
// them.
type Stats struct {
	Since         time.Time `json:"since"`
	SentBytes     int64     `json:"sentBytes"`     // file data sent to friends
	ReceivedBytes int64     `json:"receivedBytes"` // file data received from friends
	// RelayedBytes is what we passed on between friends who can't reach
	// each other, each byte counted once.
	RelayedBytes int64 `json:"relayedBytes"`
	// The highest overall speeds, averaged over a few seconds.
	PeakSentPerSec     int64 `json:"peakSentPerSec"`
	PeakReceivedPerSec int64 `json:"peakReceivedPerSec"`
}

// NetworkSize is the result of stats.network: what we and our friends share,
// by the lists stored here. Files with the same content count once. Friends'
// lists hold only what they share with us, and are as of their last sync.
type NetworkSize struct {
	Files int64 `json:"files"`
	Bytes int64 `json:"bytes"`
}

// OnlyCopies is the result of stats.onlyCopies: the files in our shares,
// whoever can see them, that no friend shares a copy of with us. Files with
// the same content count once, empty ones not at all. Like browse.list with
// OnlyCopies, it can fail with CodeNotReady.
type OnlyCopies struct {
	Files int64 `json:"files"`
	Bytes int64 `json:"bytes"`
}

// LogTailParams is the request of log.tail.
type LogTailParams struct {
	// After is the last line already seen (0 for the start).
	After int64 `json:"after,omitempty"`
	// Max is the most lines wanted (default and at most 1000).
	Max int `json:"max,omitempty"`
}

// LogTail is the result of log.tail: recent lines of the daemon's log.
type LogTail struct {
	Lines []LogLine `json:"lines"`
	Next  int64     `json:"next"` // pass as After next time
	// Level is the current log level: debug, info, warn or error.
	Level string `json:"level"`
}

// LogLine is one line of the daemon's log.
type LogLine struct {
	Seq  int64  `json:"seq"`
	Text string `json:"text"`
}

// LogLevelParams is the request of log.setLevel.
type LogLevelParams struct {
	Level string `json:"level"` // debug, info, warn or error
}

// SubscribeParams is the request of daemon.subscribe / daemon.unsubscribe.
// Topics are event name prefixes such as "download" or "friend"; "*" means
// every topic. Events a session can't take in time are dropped; it then
// gets daemon.eventsDropped (control.EventsDropped) naming their topics.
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
	// CodeReach says how far those addresses reach: searching (our internet
	// address is still being looked for), local (only our own network;
	// others need a friend in common, who passes their request on) or
	// internet. Absent from older daemons.
	CodeReach string `json:"codeReach,omitempty"`
	// ListenAddress is the bound peer (UDP) address; ListenError says why
	// the port couldn't be opened.
	ListenAddress string `json:"listenAddress,omitempty"`
	ListenError   string `json:"listenError,omitempty"`
}

// IdentityExportParams is the request of identity.export.
type IdentityExportParams struct {
	// Passphrase encrypts the backup (none: stored in the clear).
	Passphrase string `json:"passphrase,omitempty"`
}

// IdentityExport is the result of identity.export: a backup file of the
// identity key, display name, friends and blocked keys.
type IdentityExport struct {
	Data        string `json:"data"` // the file's content (text)
	Fingerprint string `json:"fingerprint"`
	Encrypted   bool   `json:"encrypted"`
	Friends     int    `json:"friends"`
}

// IdentityImportParams is the request of identity.import.
type IdentityImportParams struct {
	Data       string `json:"data"`
	Passphrase string `json:"passphrase,omitempty"`
	// DryRun only reads the backup and says what importing would do.
	DryRun bool `json:"dryRun,omitempty"`
}

// IdentityImport is the result of identity.import. Unless it was a dry
// run, the daemon then restarts with the imported identity: clients lose
// the connection for a moment.
type IdentityImport struct {
	// NeedsPassphrase: the backup is encrypted and no passphrase was
	// given (dry runs only; otherwise that's an error).
	NeedsPassphrase bool      `json:"needsPassphrase,omitempty"`
	ID              string    `json:"id,omitempty"`
	Fingerprint     string    `json:"fingerprint"`
	Name            string    `json:"name,omitempty"`
	CreatedAt       time.Time `json:"createdAt"`
	Friends         int       `json:"friends"`    // in the backup
	NewFriends      int       `json:"newFriends"` // not friends here yet
	Blocked         int       `json:"blocked"`
	// Same: the backup is of the identity the daemon has now (importing
	// only adds missing friends).
	Same       bool `json:"same"`
	Restarting bool `json:"restarting"`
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
	// connection was recorded as a friend request. RequestVia is the
	// friend (an ID) who passed the request on, when our connection didn't
	// reach them itself ("" otherwise; absent from older daemons).
	RequestSent bool   `json:"requestSent"`
	RequestVia  string `json:"requestVia,omitempty"`
	// SuggestedBy is the friend (an ID) who introduced them to us ("" if
	// none did). IntroducedBy, below, is about the connection instead.
	SuggestedBy string `json:"suggestedBy,omitempty"`
	// LastError is why the last connection attempt failed.
	LastError string `json:"lastError,omitempty"`
	// Version is their Relvia version, while they're online ("" if their
	// version doesn't send it).
	Version string `json:"version,omitempty"`

	// Our copy of their file list: what they share with us.
	SharedFiles int64 `json:"sharedFiles"`
	SharedBytes int64 `json:"sharedBytes"`
	// ListState: none (not received yet), syncing, synced or error (the
	// last transfer failed; ListError says why).
	ListState    string     `json:"listState"`
	ListError    string     `json:"listError,omitempty"`
	ListSyncedAt *time.Time `json:"listSyncedAt,omitempty"`

	// Speed limits for this friend, bytes per second (0: none).
	UploadLimit   int64 `json:"uploadLimit"`
	DownloadLimit int64 `json:"downloadLimit"`

	// Their reachability as they last told us: reach is a class (see
	// NetStatus.Class), reachPort a port state.
	Reach     string `json:"reach"`
	ReachPort string `json:"reachPort"`
	// Via says how the live connection was made: direct, incoming, lan,
	// introduced (by introducedBy, a friend's ID) or relayed (through
	// relayedBy, a friend's ID).
	Via          string `json:"via,omitempty"`
	IntroducedBy string `json:"introducedBy,omitempty"`
	RelayedBy    string `json:"relayedBy,omitempty"`
	// Unreachable explains why a direct connection to an offline friend
	// doesn't work ("" when there's nothing specific to say), and
	// failedAttempts counts attempts in a row that failed every method.
	Unreachable    string `json:"unreachable,omitempty"`
	FailedAttempts int    `json:"failedAttempts"`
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

// FriendLimitsParams is the request of friends.setLimits: speed limits in
// bytes per second, 0 for none; a limit left out is unchanged.
type FriendLimitsParams struct {
	ID            string `json:"id"`
	UploadLimit   *int64 `json:"uploadLimit,omitempty"`
	DownloadLimit *int64 `json:"downloadLimit,omitempty"`
}

// FriendRequest is a pending request (friends.requests).
type FriendRequest struct {
	ID          string    `json:"id"`
	Fingerprint string    `json:"fingerprint"`
	Name        string    `json:"name"`
	Addresses   []string  `json:"addresses"`
	Address     string    `json:"address"`    // where the last direct attempt came from ("" if none)
	ReceivedAt  time.Time `json:"receivedAt"` // the latest attempt: they are repeated
	// FirstReceivedAt is when the request first arrived (absent from older
	// daemons).
	FirstReceivedAt time.Time `json:"firstReceivedAt"`
	// Via is the friend (an ID) who passed the request on, when it came
	// through one rather than directly ("" otherwise; absent from older
	// daemons).
	Via string `json:"via,omitempty"`
	// Introduced: Via suggested us to them, rather than just passing on
	// their request. Note is what Via wrote about it, and Message what the
	// requester wrote. All are absent from older daemons.
	Introduced bool   `json:"introduced,omitempty"`
	Note       string `json:"note,omitempty"`
	Message    string `json:"message,omitempty"`
}

// IntroduceParams is the request of friends.introduce: suggest the friends
// To to the friend ID, who may then send them a friend request. IDs may be
// shortened as in FriendIDParams. Both the friend and To see the note.
type IntroduceParams struct {
	ID   string   `json:"id"`
	To   []string `json:"to"`
	Note string   `json:"note,omitempty"`
}

// States of an introduction.
const (
	IntroductionDelivered = "delivered" // the friend has it
	IntroductionQueued    = "queued"    // sent when they next connect
)

// IntroduceResult is the result of friends.introduce.
type IntroduceResult struct {
	State string `json:"state"`
}

// Suggestion is an entry of friends.suggestions: someone our friends think
// we may want to add.
type Suggestion struct {
	ID          string           `json:"id"`
	Fingerprint string           `json:"fingerprint"`
	Name        string           `json:"name"`
	From        []SuggestionFrom `json:"from"` // newest first
}

// SuggestionFrom is one friend's suggestion of a person.
type SuggestionFrom struct {
	By         string    `json:"by"` // the friend's ID
	Note       string    `json:"note"`
	ReceivedAt time.Time `json:"receivedAt"`
}

// AcceptSuggestionsParams is the request of friends.acceptSuggestions: add
// these people and send them a friend request with the message.
type AcceptSuggestionsParams struct {
	IDs     []string `json:"ids"`
	Message string   `json:"message,omitempty"`
}

// AcceptSuggestionsResult is the result of friends.acceptSuggestions.
type AcceptSuggestionsResult struct {
	Added int `json:"added"`
}

// DismissSuggestionsParams is the request of friends.dismissSuggestions.
type DismissSuggestionsParams struct {
	IDs []string `json:"ids"`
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

// RejectAllResult is the result of friends.rejectAll.
type RejectAllResult struct {
	Rejected int `json:"rejected"`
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

// IndexSettings is the result of index.getSettings and index.setSettings,
// and the index.settingsChanged event.
type IndexSettings struct {
	// Ignore lists extra file and folder name patterns that are never
	// shared (case-insensitive; * ? and [...] wildcards).
	Ignore []string `json:"ignore"`
	// DefaultIgnore lists the patterns always ignored. Hidden files and
	// folders (dotfiles, and the hidden attribute on Windows) are too.
	DefaultIgnore []string `json:"defaultIgnore"`
	// RescanMinutes is how often shares are fully rescanned, to catch
	// changes the watcher missed, unless a share sets its own (0 = never).
	RescanMinutes int `json:"rescanMinutes"`
}

// IndexSettingsParams is the request of index.setSettings; fields left out
// are unchanged.
type IndexSettingsParams struct {
	Ignore        *[]string `json:"ignore,omitempty"`
	RescanMinutes *int      `json:"rescanMinutes,omitempty"`
}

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
	// A page of the entries, folders first then files.
	Offset int `json:"offset,omitempty"`
	Limit  int `json:"limit,omitempty"` // default and at most MaxListPage
	// OnlyCopies leaves just the files of which this friend has the only
	// copy, as far as we can see: no other friend shares one with us, and
	// we have none. Folders without any are left out, and all totals are of
	// those files. The first request can take a while; past 20 seconds it
	// fails with CodeNotReady, and the client asks again.
	OnlyCopies bool `json:"onlyCopies,omitempty"`
}

// ShareBrowseParams is the request of shares.browse: our own shares as
// friends get them in our file list. ShareID 0 lists the shares.
type ShareBrowseParams struct {
	// AsFriend limits it to the shares that friend can see (empty: all).
	AsFriend string `json:"asFriend,omitempty"`
	ShareID  int64  `json:"shareId,omitempty"`
	Path     string `json:"path,omitempty"`
	Offset   int    `json:"offset,omitempty"`
	Limit    int    `json:"limit,omitempty"` // default and at most MaxListPage
	// OnlyCopies leaves just the files no friend shares a copy of with us,
	// as in BrowseParams.
	OnlyCopies bool `json:"onlyCopies,omitempty"`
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
	// Downloading is set while we're downloading this content.
	Downloading *DownloadRef `json:"downloading,omitempty"`
}

// DownloadRef points at an unfinished download of a file in a listing.
type DownloadRef struct {
	ID        int64  `json:"id"`
	State     string `json:"state"`
	DoneBytes int64  `json:"doneBytes"`
}

// LocalCopy is our own copy of a friend's file: same content, found in one
// of our shares (including ones shared with nobody).
type LocalCopy struct {
	ShareID   int64  `json:"shareId"`
	ShareName string `json:"shareName"`
	Path      string `json:"path"` // within the share, '/'-separated, with the file name
}

// BrowseListing is the result of browse.list. Lists are kept locally, so
// browsing works while the friend is offline. shares.browse returns one
// too, with Friend set to its AsFriend and Online false.
type BrowseListing struct {
	Friend    string         `json:"friend"`
	ShareID   int64          `json:"shareId"`
	ShareName string         `json:"shareName,omitempty"`
	Path      string         `json:"path"`
	Online    bool           `json:"online"`
	Folders   []BrowseFolder `json:"folders"` // of the page asked for
	Files     []BrowseFile   `json:"files"`   // of the page asked for
	// Total is the entries in the folder, folders and files.
	Total int `json:"total"`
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
	// Limit is for results and folders each; default 200, at most 1000.
	Limit int `json:"limit,omitempty"`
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
	// Downloading is set while we're downloading this content.
	Downloading *DownloadRef `json:"downloading,omitempty"`
}

// SearchFolder is a folder of a friend found by its name. With a filter for
// kinds or sizes, only folders with such a file are found.
type SearchFolder struct {
	Friend    string `json:"friend"`
	Online    bool   `json:"online"`
	ShareID   int64  `json:"shareId"`
	ShareName string `json:"shareName"`
	// Path is the folder itself, within the share; empty for the whole
	// share. browse.list and downloads.addFolder take it as it is.
	Path string `json:"path"`
	Name string `json:"name"`
	// Files and Bytes are of everything in it and below, whatever the
	// filter.
	Files int64 `json:"files"`
	Bytes int64 `json:"bytes"`
	// Score compares with SearchResult.Score.
	Score float64 `json:"score"`
}

// SearchResults is the result of search.query.
type SearchResults struct {
	Results    []SearchResult `json:"results"`
	Total      int            `json:"total"`      // results before the limit
	TotalFiles int            `json:"totalFiles"` // matching files
	// Folders are those whose name matches, best first. Results and Total
	// don't count them.
	Folders      []SearchFolder `json:"folders"`
	TotalFolders int            `json:"totalFolders"` // before the limit
	ElapsedMs    float64        `json:"elapsedMs"`
}

// NewsFilter selects new files, as SearchParams does for a search.
type NewsFilter struct {
	Kinds      []string `json:"kinds,omitempty"` // empty: all
	MinSize    int64    `json:"minSize,omitempty"`
	MaxSize    int64    `json:"maxSize,omitempty"` // 0: no limit
	Friends    []string `json:"friends,omitempty"` // empty: everyone
	OnlineOnly bool     `json:"onlineOnly,omitempty"`
}

// NewsListParams is the request of news.list: what friends added lately.
type NewsListParams struct {
	NewsFilter
	Limit int `json:"limit,omitempty"` // entries; default 100, at most 1000
}

// NewsEntry is something a friend added: a folder that is new as a whole
// (Whole; with an empty Path it's the whole share), or the new files
// directly in a folder that had others already.
type NewsEntry struct {
	Friend    string    `json:"friend"`
	Online    bool      `json:"online"`
	ShareID   int64     `json:"shareId"`
	ShareName string    `json:"shareName"`
	Path      string    `json:"path"` // folder within the share
	Whole     bool      `json:"whole"`
	SeenAt    time.Time `json:"seenAt"` // when the latest file appeared
	// Files and Bytes are of the files matching the filter; Filtered says
	// that the entry has others.
	Files    int64 `json:"files"`
	Bytes    int64 `json:"bytes"`
	Filtered bool  `json:"filtered,omitempty"`
	// Have is how many of Files we have. Absent when there are too many to
	// check.
	Have *int64 `json:"have,omitempty"`
	// File is the only matching file, if there's just one.
	File *NewsFile `json:"file,omitempty"`
	// From and To are passed back in news.files.
	From int64 `json:"from"`
	To   int64 `json:"to"`
}

// NewsList is the result of news.list, latest first.
type NewsList struct {
	Entries []NewsEntry `json:"entries"`
}

// NewsFilesParams is the request of news.files: the files of an entry of
// news.list, with the filter it was asked with.
type NewsFilesParams struct {
	NewsFilter
	Friend  string `json:"friend"`
	ShareID int64  `json:"shareId"`
	Path    string `json:"path,omitempty"`
	Whole   bool   `json:"whole,omitempty"`
	From    int64  `json:"from"`
	To      int64  `json:"to"`
	Offset  int    `json:"offset,omitempty"`
	Limit   int    `json:"limit,omitempty"` // default and at most MaxListPage
}

// NewsFile is a file of a NewsEntry; Path is its folder, relative to the
// entry's.
type NewsFile struct {
	Path string `json:"path,omitempty"`
	BrowseFile
}

// NewsFiles is the result of news.files.
type NewsFiles struct {
	Files []NewsFile `json:"files"` // the page asked for
	Total int        `json:"total"`
}

// FileListChanged is the filelist.changed event: a friend's list (or its
// sync state) changed.
type FileListChanged struct {
	Friend string `json:"friend"`
}

// Download states.
const (
	DownloadQueued    = "queued"
	DownloadActive    = "active"
	DownloadPaused    = "paused"
	DownloadCompleted = "completed"
	DownloadFailed    = "failed"
)

// Download is one file in downloads.list, and the download.state event.
type Download struct {
	ID      int64  `json:"id"`
	GroupID int64  `json:"groupId,omitempty"` // its folder download, if any
	Name    string `json:"name"`              // as the friend names it
	Hash    string `json:"hash"`
	Size    int64  `json:"size"`
	// RelDir is the folder within a folder download ('/'-separated).
	RelDir string `json:"relDir,omitempty"`
	Dir    string `json:"dir"`            // daemon-side folder it goes to
	Path   string `json:"path,omitempty"` // daemon-side file, once completed
	Friend string `json:"friend"`         // who it was added from
	// Current is the fastest friend it's coming from right now.
	Current string `json:"current,omitempty"`
	// Sources is how many friends it's coming from right now.
	Sources int `json:"sources"`
	// State: queued, active, paused, completed or failed.
	State string `json:"state"`
	// Status details a queued or active download: waiting (no friend with
	// the file is online), connecting, checking, downloading or finishing.
	Status string `json:"status,omitempty"`
	// Error is why it's paused or failed, or the last problem while queued.
	Error       string  `json:"error,omitempty"`
	DoneBytes   int64   `json:"doneBytes"`
	BytesPerSec float64 `json:"bytesPerSec"`
	EtaSeconds  int64   `json:"etaSeconds"` // -1: unknown
	Chunks      int64   `json:"chunks"`
	ChunksDone  int64   `json:"chunksDone"`
	Position    int64   `json:"position"` // in the queue, from 1
	// Sequential fetches the file in order, so media can be previewed.
	Sequential  bool       `json:"sequential,omitempty"`
	AddedAt     time.Time  `json:"addedAt"`
	CompletedAt *time.Time `json:"completedAt,omitempty"`
}

// DownloadGroup is a folder download.
type DownloadGroup struct {
	ID      int64     `json:"id"`
	Name    string    `json:"name"`
	Dir     string    `json:"dir"` // where its folder was created
	AddedAt time.Time `json:"addedAt"`
}

// MaxListPage is the most entries downloads.list and browse.list return
// at once, and their default page size: a page stays well under
// control.MaxMessageSize. Clients fetch the rest with Offset.
const MaxListPage = 5000

// DownloadListParams is the request of downloads.list: a page of the
// downloads, in queue order.
type DownloadListParams struct {
	Offset int `json:"offset,omitempty"`
	Limit  int `json:"limit,omitempty"` // default and at most MaxListPage
}

// DownloadList is the result of downloads.list.
type DownloadList struct {
	Downloads []Download      `json:"downloads"` // the page asked for
	Groups    []DownloadGroup `json:"groups"`    // all of them
	Total     int             `json:"total"`     // downloads in all
	// Revision changes with every download.listChanged: pages of different
	// revisions don't fit together, so start over.
	Revision int64 `json:"revision"`
	// Seq is the download.state sequence number this page is current to:
	// events with a higher Seq are newer than it.
	Seq int64 `json:"seq"`
}

// DownloadStateEvent is the download.state event: a download changed.
type DownloadStateEvent struct {
	Download
	// Seq numbers these events, in the order sent (see DownloadList.Seq).
	Seq int64 `json:"seq"`
}

// DownloadAddParams is the request of downloads.add: a file from a
// friend's list (browse or search).
type DownloadAddParams struct {
	Friend string `json:"friend"`
	Hash   string `json:"hash"`
	Size   int64  `json:"size"`
	Name   string `json:"name"`
	// Dir is the daemon-side folder to save it in (default: the download
	// folder).
	Dir string `json:"dir,omitempty"`
	// Sequential fetches it in order (see Download).
	Sequential bool `json:"sequential,omitempty"`
}

// DownloadAddFolderParams is the request of downloads.addFolder: a folder
// of a friend's share (Path "" for the whole share), with everything in it.
type DownloadAddFolderParams struct {
	Friend  string `json:"friend"`
	ShareID int64  `json:"shareId"`
	Path    string `json:"path,omitempty"`
	Dir     string `json:"dir,omitempty"`
	// OnlyCopies adds just the files browse.list shows with it.
	OnlyCopies bool `json:"onlyCopies,omitempty"`
}

// DownloadAddFolderResult is the result of downloads.addFolder.
type DownloadAddFolderResult struct {
	Group DownloadGroup `json:"group"`
	Files int           `json:"files"`
	Bytes int64         `json:"bytes"`
}

// DownloadIDsParams selects downloads, individually or by folder download.
type DownloadIDsParams struct {
	IDs    []int64 `json:"ids,omitempty"`
	Groups []int64 `json:"groups,omitempty"`
	// KeepPartial (downloads.cancel) keeps unfinished downloads' part
	// files, so adding the same file again resumes it.
	KeepPartial bool `json:"keepPartial,omitempty"`
}

// DownloadMoveParams is the request of downloads.move.
type DownloadMoveParams struct {
	IDs    []int64 `json:"ids,omitempty"`
	Groups []int64 `json:"groups,omitempty"`
	To     string  `json:"to"` // top, up, down or bottom
}

// DownloadSequentialParams is the request of downloads.setSequential.
type DownloadSequentialParams struct {
	IDs        []int64 `json:"ids,omitempty"`
	Groups     []int64 `json:"groups,omitempty"`
	Sequential bool    `json:"sequential"`
}

// DownloadProgress is one running download in a download.progress event.
type DownloadProgress struct {
	ID          int64   `json:"id"`
	Status      string  `json:"status,omitempty"`
	DoneBytes   int64   `json:"doneBytes"`
	ChunksDone  int64   `json:"chunksDone"`
	BytesPerSec float64 `json:"bytesPerSec"`
	EtaSeconds  int64   `json:"etaSeconds"`
	Sources     int     `json:"sources"`
	Current     string  `json:"current,omitempty"`
}

// DownloadProgressEvent is the download.progress event, sent about twice a
// second while downloads run (and once when they stop).
type DownloadProgressEvent struct {
	Downloads   []DownloadProgress `json:"downloads"`
	BytesPerSec float64            `json:"bytesPerSec"` // all downloads
}

// DownloadSettings is the result of downloads.getSettings.
type DownloadSettings struct {
	// Dir is the download folder. It's always indexed, so finished
	// downloads count as files we have.
	Dir string `json:"dir"`
	// ShareDownloads: friends can see the download folder.
	ShareDownloads bool `json:"shareDownloads"`
	MaxActive      int  `json:"maxActive"` // downloads running at once
	// ShareID is the share covering the download folder (0 until the
	// folder is first used). SharePath differs from Dir when the folder is
	// inside another share, whose visibility then applies.
	ShareID   int64  `json:"shareId,omitempty"`
	SharePath string `json:"sharePath,omitempty"`
	// ShareError says why the folder couldn't be made a share.
	ShareError string `json:"shareError,omitempty"`
	// Speed limits for all transfers together, bytes per second (0: none).
	UploadLimit   int64 `json:"uploadLimit"`
	DownloadLimit int64 `json:"downloadLimit"`
	// UploadSlots is how many chunks are sent at once, to all friends.
	UploadSlots int `json:"uploadSlots"`
	// Alternate limits, used instead of the ones above while Schedule
	// says so (AltActive: now).
	AltUploadLimit   int64         `json:"altUploadLimit"`
	AltDownloadLimit int64         `json:"altDownloadLimit"`
	Schedule         LimitSchedule `json:"schedule"`
	AltActive        bool          `json:"altActive"`
}

// LimitSchedule says when the alternate speed limits apply, in the
// daemon's local time: from From to To (minutes after midnight) on Days
// (0 = Sunday … 6 = Saturday). A window ending before it starts runs past
// midnight, from the days listed; From == To means all day.
type LimitSchedule struct {
	Enabled bool  `json:"enabled"`
	From    int   `json:"from"`
	To      int   `json:"to"`
	Days    []int `json:"days"`
}

// DownloadSettingsParams is the request of downloads.setSettings.
type DownloadSettingsParams struct {
	Dir            *string `json:"dir,omitempty"`
	ShareDownloads *bool   `json:"shareDownloads,omitempty"`
	MaxActive      *int    `json:"maxActive,omitempty"`
	UploadLimit    *int64  `json:"uploadLimit,omitempty"`
	DownloadLimit  *int64  `json:"downloadLimit,omitempty"`
	UploadSlots    *int    `json:"uploadSlots,omitempty"`

	AltUploadLimit   *int64         `json:"altUploadLimit,omitempty"`
	AltDownloadLimit *int64         `json:"altDownloadLimit,omitempty"`
	Schedule         *LimitSchedule `json:"schedule,omitempty"`
}

// DownloadDetailParams is the request of downloads.detail.
type DownloadDetailParams struct {
	ID int64 `json:"id"`
	// Cells is the most chunk map cells wanted (default 1024, at most
	// 4096).
	Cells int `json:"cells,omitempty"`
}

// Chunk map cells in DownloadDetail.Map.
const (
	CellMissing   = 0
	CellRequested = 1 // being fetched
	CellPartly    = 2 // some of the cell's chunks are done
	CellDone      = 3 // done, source unknown (an earlier run)
	CellFrom      = 4 // CellFrom+k: done, from Peers[k]
)

// DownloadDetail is the result of downloads.detail: a download with the
// friends it's coming from and a chunk map.
type DownloadDetail struct {
	Download Download         `json:"download"`
	Sources  []DownloadSource `json:"sources"`
	// Map is the chunk map, base64: one byte per cell, each cell one
	// chunk or an equal run of chunks.
	Map string `json:"map"`
	// Cells is the number of cells in Map.
	Cells int `json:"cells"`
	// Peers are the friends CellFrom cells refer to.
	Peers []string `json:"peers"`
}

// Source states in DownloadSource.
const (
	SourceActive  = "active"  // chunks are coming
	SourceBusy    = "busy"    // it asked us to wait
	SourceIdle    = "idle"    // has nothing we still need
	SourceDropped = "dropped" // not used now; Error says why
)

// DownloadSource is one friend a running download gets chunks from.
type DownloadSource struct {
	Friend      string  `json:"friend"`
	State       string  `json:"state"`
	Complete    bool    `json:"complete"`  // has the whole file
	Available   int64   `json:"available"` // chunks it has
	BytesPerSec float64 `json:"bytesPerSec"`
	InFlight    int     `json:"inFlight"` // requests outstanding
	Pipeline    int     `json:"pipeline"` // requests it may have outstanding
	Chunks      int64   `json:"chunks"`   // received from it in this run
	Bytes       int64   `json:"bytes"`
	Strikes     int     `json:"strikes"` // damaged chunks it sent
	Error       string  `json:"error,omitempty"`
}

// Upload is a file a friend is downloading from us (or did recently).
type Upload struct {
	Friend      string  `json:"friend"`
	Name        string  `json:"name"`
	Hash        string  `json:"hash"`
	Size        int64   `json:"size"`
	ShareID     int64   `json:"shareId"`
	ShareName   string  `json:"shareName"`
	Path        string  `json:"path"` // within the share, '/'-separated
	Bytes       int64   `json:"bytes"`
	BytesPerSec float64 `json:"bytesPerSec"`
	Active      bool    `json:"active"`
	// Partial: served from a download of ours still in progress.
	Partial      bool      `json:"partial,omitempty"`
	StartedAt    time.Time `json:"startedAt"`
	LastActiveAt time.Time `json:"lastActiveAt"`
}

// UploadsEvent is the upload.progress event: the uploads list, sent every
// second while uploads are active (and once when they stop).
type UploadsEvent struct {
	Uploads     []Upload `json:"uploads"`
	BytesPerSec float64  `json:"bytesPerSec"`
}

// --- Network and reachability ------------------------------------------------

// NetSettings is the result of net.getSettings and the request of
// net.setSettings (where every field is optional).
type NetSettings struct {
	// ListenPort is the UDP port friends connect to; ListenAddress the full
	// bind address (":47530" for all interfaces).
	ListenPort    *int    `json:"listenPort,omitempty"`
	ListenAddress *string `json:"listenAddress,omitempty"`
	// ListenManaged: the address is set on the daemon's command line
	// (--peer-listen) and can't be changed here.
	ListenManaged bool `json:"listenManaged"`
	// PortMapping asks the router to forward the port (UPnP, PCP, NAT-PMP).
	PortMapping *bool `json:"portMapping,omitempty"`
	// LANDiscovery finds friends on the local network.
	LANDiscovery *bool `json:"lanDiscovery,omitempty"`
	// Introductions lets friends introduce you to each other and you them.
	Introductions *bool `json:"introductions,omitempty"`
	// Addresses are put first in the friend code: a dynamic DNS name or a
	// forwarded public address, as host:port.
	Addresses *[]string `json:"addresses,omitempty"`
	// STUN asks public STUN servers for our internet address.
	STUN *bool `json:"stun,omitempty"`
	// STUNServers are the servers asked, as host:port. Setting an empty
	// list restores the defaults.
	STUNServers *[]string `json:"stunServers,omitempty"`
	// Relay carries connections between friends who can't reach each other
	// otherwise; RelayLimit caps them all together, bytes per second (0:
	// no cap).
	Relay      *bool  `json:"relay,omitempty"`
	RelayLimit *int64 `json:"relayLimit,omitempty"`
}

// RelayStatus is net.status.relay: whether we relay for friends and the
// connections we carry now.
type RelayStatus struct {
	Enabled  bool           `json:"enabled"`
	Limit    int64          `json:"limit"` // bytes per second, 0: no cap
	Circuits []RelayCircuit `json:"circuits"`
}

// RelayCircuit is a connection between two friends we relay: from asked
// for it, to is the friend they reach.
type RelayCircuit struct {
	From     string    `json:"from"`
	FromName string    `json:"fromName"`
	To       string    `json:"to"`
	ToName   string    `json:"toName"`
	Since    time.Time `json:"since"`
	Bytes    int64     `json:"bytes"`
}

// PortMapping is the state of automatic port mapping.
type PortMapping struct {
	// State: off, probing, mapped, unavailable (no router answered) or
	// failed (a router answered but refused).
	State    string `json:"state"`
	Protocol string `json:"protocol,omitempty"` // upnp, pcp, natpmp
	External string `json:"external,omitempty"` // the mapped address
	// RouterExternalIP is what the router says its internet address is.
	RouterExternalIP string     `json:"routerExternalIp,omitempty"`
	Gateway          string     `json:"gateway,omitempty"`
	Error            string     `json:"error,omitempty"`
	Expires          *time.Time `json:"expires,omitempty"`
}

// Observation is where a connected friend, or a STUN server, sees us.
type Observation struct {
	// Source: friend or stun.
	Source  string `json:"source"`
	Friend  string `json:"friend,omitempty"` // ID
	Server  string `json:"server,omitempty"` // the STUN server, host:port
	Name    string `json:"name"`             // the friend's name or the server
	Address string `json:"address"`
	// Outside: the friend reaches us over the internet, not the LAN.
	Outside bool `json:"outside"`
}

// PortTest is the latest test of whether a friend's fresh connection
// reaches us.
type PortTest struct {
	// State: open, mapped (through the router's mapping), closed or
	// unknown (no test, or the friend didn't answer).
	State      string     `json:"state"`
	Address    string     `json:"address,omitempty"`
	Friend     string     `json:"friend,omitempty"`
	FriendName string     `json:"friendName,omitempty"`
	At         *time.Time `json:"at,omitempty"`
	Error      string     `json:"error,omitempty"`
	Running    bool       `json:"running"`
}

// STUNStatus is the latest round of STUN queries.
type STUNStatus struct {
	// State: off, pending (not asked yet), ok (a server answered), failed
	// (none answered) or unavailable (no server could be asked, e.g. when
	// the daemon listens on loopback only).
	State   string       `json:"state"`
	Servers []string     `json:"servers"`
	Answers []STUNAnswer `json:"answers"`
	At      *time.Time   `json:"at,omitempty"`
	Error   string       `json:"error,omitempty"`
	Running bool         `json:"running"`
}

// STUNAnswer is one server's answer.
type STUNAnswer struct {
	Server string `json:"server"`
	// Address is where the server was asked, Mapped where it saw us.
	Address string `json:"address,omitempty"`
	Mapped  string `json:"mapped,omitempty"`
	Error   string `json:"error,omitempty"`
}

// NetStatus is the result of net.status and the net.reachability event.
type NetStatus struct {
	ListenAddress string `json:"listenAddress"`
	ListenError   string `json:"listenError,omitempty"`
	ListenPort    int    `json:"listenPort"`
	// Addresses are what the friend code advertises.
	Addresses []string `json:"addresses"`
	// Class: unknown, public, mapped, nat, symmetric or cgnat. Port: open,
	// mapped, closed or unknown.
	Class     string `json:"class"`
	Port      string `json:"port"`
	Symmetric bool   `json:"symmetric"`
	CGNAT     bool   `json:"cgnat"`
	DoubleNAT bool   `json:"doubleNat"`
	// External lists the public addresses friends can reach us at.
	External     []string      `json:"external"`
	Observations []Observation `json:"observations"`
	PortMapping  PortMapping   `json:"portMapping"`
	PortTest     PortTest      `json:"portTest"`
	STUN         STUNStatus    `json:"stun"`
	Relay        RelayStatus   `json:"relay"`
	// Plain-language diagnosis.
	Summary     string   `json:"summary"`
	Explanation string   `json:"explanation"`
	Suggestions []string `json:"suggestions"`
	// UnreachableFriends counts offline friends whose recent attempts all
	// failed every method.
	UnreachableFriends int `json:"unreachableFriends"`

	Settings NetSettings `json:"settings"`
}

// UpdateStatus is the result of update.status and update.checkNow, and the
// payload of update.changed.
type UpdateStatus struct {
	// Check: the daemon checks once a day whether a newer Relvia exists
	// (off until the user turns it on).
	Check bool `json:"check"`
	// ManifestURL is the manifest the daemon reads.
	ManifestURL string `json:"manifestUrl"`
	// Current is the daemon's version, Packaging how it was installed:
	// windows, appimage, dmg (macOS), docker, package (.deb/.rpm), archive (tarball or
	// zip), or "" for a build from source.
	Current   string `json:"current"`
	Packaging string `json:"packaging"`
	// Latest is the newest release the last successful check found ("" if
	// none yet), released on Released (YYYY-MM-DD, may be ""). URL is its
	// page, always on the manifest's own site. Security marks a release
	// that fixes a security problem.
	Latest   string `json:"latest"`
	Released string `json:"released,omitempty"`
	URL      string `json:"url,omitempty"`
	Security bool   `json:"security"`
	// Available: Latest is newer than Current. Never true for a build
	// whose version isn't a release version.
	Available bool `json:"available"`
	// CheckedAt is the last successful check. Error is the last attempt's
	// error ("" if it succeeded), from ErrorAt.
	CheckedAt *time.Time `json:"checkedAt,omitempty"`
	Error     string     `json:"error,omitempty"`
	ErrorAt   *time.Time `json:"errorAt,omitempty"`
	// NextCheck is when the next scheduled check is due, while Check is on.
	NextCheck *time.Time `json:"nextCheck,omitempty"`
}

// UpdateSettings is the request of update.setSettings.
type UpdateSettings struct {
	Check *bool `json:"check,omitempty"`
}
