// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include "client/DaemonClient.h"

#include <QWidget>

class QLabel;
class QProgressBar;
class QPushButton;
class QTimer;

// Shown instead of the main content while the GUI has no daemon connection.
class DisconnectedPage : public QWidget
{
    Q_OBJECT

public:
    explicit DisconnectedPage(DaemonClient *client, QWidget *parent = nullptr);

Q_SIGNALS:
    void manageConnectionsRequested();
    void pairAgainRequested();

private:
    void refresh();

    DaemonClient *m_client;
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
