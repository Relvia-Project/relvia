// SPDX-License-Identifier: GPL-3.0-or-later

// Package buildinfo holds version information stamped in at link time.
package buildinfo

// Version is the daemon version. Release builds override it with
// -ldflags "-X git.drakia.xyz/Relvia/relvia/daemon/internal/buildinfo.Version=1.2.3".
var Version = "0.0.0-dev"

// Packaging says how this build is installed, so an update notice can say
// how to update: windows (the installer), appimage, dmg (the macOS disk
// image), docker, package (.deb or .rpm), archive (tarball or zip). Release builds set it with -X like
// Version; it is empty for a build from source.
var Packaging = ""

// APIVersion is the version of the JSON-RPC control API. It is bumped only
// for a breaking change: a method, parameter, field or event removed or
// changed in meaning. Clients refuse a daemon whose version they don't
// support. Additions don't bump it (see APIFeatures).
const APIVersion = 1

// APIFeatures lists what was added to the control API since APIVersion
// was last bumped: one name per new method, parameter or event that a
// client must not use with a daemon that lacks it (daemon.status reports
// them). A field added to a result needs no entry: clients default it when
// it's absent. Names are never removed or reused within an APIVersion.
var APIFeatures = []string{
	"friends.rejectAll", // friends.rejectAll
	"update",            // update.status, update.setSettings, update.checkNow, update.changed
	"shares.browse",     // shares.browse
	"daemon.restart",    // daemon.restart
	"stats",             // stats.get
	"stats.network",     // stats.network
	// friends.introduce, friends.suggestions, friends.acceptSuggestions,
	// friends.dismissSuggestions, friend.suggestionsChanged
	"friends.introduce",
	"news", // news.list, news.files
	// onlyCopies in browse.list, shares.browse and downloads.addFolder;
	// stats.onlyCopies
	"onlyCopies",
}
