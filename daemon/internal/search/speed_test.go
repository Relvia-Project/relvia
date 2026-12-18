// SPDX-License-Identifier: GPL-3.0-or-later

package search

import "os"

// speedCheck enables the 500k-entry timing check (RELVIA_SEARCH_SPEED=1).
var speedCheck = os.Getenv("RELVIA_SEARCH_SPEED") == "1"
