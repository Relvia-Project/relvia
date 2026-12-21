// SPDX-License-Identifier: GPL-3.0-or-later
#include "views/FirstRun.h"

#include "client/ConnectionProfile.h"
#include "views/PairDialog.h"
#include "views/WelcomeDialog.h"

#include <QCoreApplication>

namespace FirstRun {

bool ensureProfile(ProfileStore &store, bool localDaemonAvailable)
{
    if (!store.isEmpty())
        return true;

    // Always ask, even with a daemon installed here: someone who only wants
    // to control a NAS shouldn't get a local daemon (and its open peer port)
    // just for opening the app.
    for (;;) {
        WelcomeDialog welcome(localDaemonAvailable);
        if (welcome.exec() != QDialog::Accepted)
            return false;
        if (welcome.choice() == WelcomeDialog::Choice::ThisComputer) {
            ConnectionProfile p = ConnectionProfile::makeLocal();
            p.name = QCoreApplication::translate("FirstRun", "This Computer");
            store.upsert(p);
            store.save();
            return true;
        }
        PairDialog pair;
        if (pair.exec() == QDialog::Accepted) {
            store.upsert(pair.profile());
            store.save();
            return true;
        }
        // Cancelled pairing: back to the welcome dialog.
    }
}

} // namespace FirstRun
