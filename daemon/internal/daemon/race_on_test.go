// SPDX-License-Identifier: GPL-3.0-or-later

//go:build race

package daemon

// raceEnabled: built with -race, which makes big tests too slow.
const raceEnabled = true
