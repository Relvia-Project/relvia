// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

class ProfileStore;

namespace FirstRun {

// Makes sure the store has at least one connection, asking the user when it
// has none: run the daemon on this computer (offered only when one is
// installed) or pair with a daemon elsewhere. Returns false if the user quit.
bool ensureProfile(ProfileStore &store, bool localDaemonAvailable);

} // namespace FirstRun
