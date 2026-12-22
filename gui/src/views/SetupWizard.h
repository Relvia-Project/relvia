// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include <QWizard>

class DaemonClient;
class FriendsService;
class SharesService;
class TransfersService;
class UpdateService;

// First-run setup for a daemon that hasn't been set up (local or remote):
// name → download folder and whether to share it → other folders to share
// → network check and the update check → friend code. Each page applies its choices when left
// (the first three wait for the daemon to accept them);
// finishing or cancelling marks setup done (daemon.setupComplete).
class SetupWizard : public QWizard
{
    Q_OBJECT

public:
    SetupWizard(DaemonClient *client, FriendsService *friends, SharesService *shares,
                TransfersService *transfers, UpdateService *updates, QWidget *parent = nullptr);

    // The user chose "Add a Friend" on the last page.
    bool addFriendRequested() const { return m_addFriend; }
    void requestAddFriend();

    void done(int result) override;

private:
    DaemonClient *m_client;
    QString m_profile; // the daemon being set up
    bool m_addFriend = false;
};
