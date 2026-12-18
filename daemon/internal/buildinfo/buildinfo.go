// SPDX-License-Identifier: GPL-3.0-or-later

// Package buildinfo holds version information stamped in at link time.
package buildinfo

// Version is the daemon version. Release builds override it with
// -ldflags "-X git.drakia.xyz/Relvia/slop/daemon/internal/buildinfo.Version=1.2.3".
var Version = "0.0.0-dev"

// APIVersion is the version of the JSON-RPC control API. It is bumped on
// incompatible changes so GUIs can tell the user to upgrade one side.
const APIVersion = 1
