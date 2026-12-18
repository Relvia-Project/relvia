// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include "client/Shares.h"

#include <QWidget>

class DaemonClient;
class FriendsService;
class SharesService;
class QLabel;
class QProgressBar;
class QPushButton;
class QStackedWidget;
class QTreeWidget;

// My Shares: the shared folders, their indexing totals and visibility, and
// overall hashing progress.
class SharesPage : public QWidget
{
    Q_OBJECT

public:
    SharesPage(DaemonClient *client, SharesService *shares, FriendsService *friends,
               QWidget *parent = nullptr);

    void addShare();

Q_SIGNALS:
    // The user wants a path mapping covering this daemon path.
    void pathMappingRequested(const QString &daemonPath);

private:
    void reload();
    void updateProgress();
    void updateActions();
    qint64 selectedId() const;
    void editShare();
    void removeShare();
    void rescan();
    void browseLocally();
    QString selectedPath() const;

    DaemonClient *m_client;
    SharesService *m_shares;
    FriendsService *m_friends;
    QLabel *m_progressText;
    QProgressBar *m_progress;
    QPushButton *m_pause;
    QStackedWidget *m_stack;
    QTreeWidget *m_list;
    QPushButton *m_add;
    QPushButton *m_edit;
    QPushButton *m_remove;
    QPushButton *m_rescan;
    QPushButton *m_browseLocal;
    QPushButton *m_setupMapping;
};

// Formats a byte count as "1.5 GiB".
QString formatBytes(qint64 bytes);
// One-line indexing summary for the status bar and the page ("" when idle).
QString indexSummary(const IndexStatus &status);
