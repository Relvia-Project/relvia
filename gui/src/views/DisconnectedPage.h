// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include "client/DaemonClient.h"

#include <QWidget>

class ProfileStore;
class QLabel;
class QProgressBar;
class QPushButton;
class QTimer;

// Shown instead of the main content while the GUI has no daemon connection.
class DisconnectedPage : public QWidget
{
    Q_OBJECT

public:
    DisconnectedPage(DaemonClient *client, ProfileStore *profiles, QWidget *parent = nullptr);

Q_SIGNALS:
    void manageConnectionsRequested();
    void pairAgainRequested();
    // Try Again for a connection whose key the keychain didn't give.
    void readTokenRequested();

private:
    void refresh();

    DaemonClient *m_client;
    ProfileStore *m_profiles;
    QLabel *m_icon;
    QProgressBar *m_busy;
    QLabel *m_title;
    QLabel *m_detail;
    QLabel *m_endpoint;
    QPushButton *m_retry;
    QPushButton *m_pairAgain;
    QPushButton *m_manage;
    QTimer *m_countdown;
};
