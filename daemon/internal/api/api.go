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
