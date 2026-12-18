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
