// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include "client/DownloadNotices.h"
#include "client/DownloadProblems.h"

#include <QElapsedTimer>
#include <QObject>
#include <QSet>
#include <QSystemTrayIcon>

#include <optional>

class DaemonClient;
class DesktopNotifications;
class FileActions;
class FriendsService;
class TransfersService;
class QAction;
class QMenu;

// The notification area icon: connection state, speeds and friends in its
// tooltip, a menu (open, pause or resume all downloads, quit), and desktop
// notifications for finished downloads (a folder download once, and
// several finishing together in one), downloads stopped by a problem, friend
// requests and friends coming online, as AppSettings allows.
class TrayIcon : public QObject
{
    Q_OBJECT

public:
    TrayIcon(DaemonClient *client, FriendsService *friends, TransfersService *transfers,
             FileActions *files, QObject *parent = nullptr);

    bool isVisible() const { return m_tray->isVisible(); }
    // Shows a one-off message (e.g. "still running here").
    void showMessage(const QString &title, const QString &text);

Q_SIGNALS:
    void showWindowRequested();
    // downloadId 0: just the page.
    void showTransfersRequested(qint64 downloadId);
    void showDownloadGroupRequested(qint64 groupId);
    void showFriendsRequested();
    void quitRequested();

private:
    enum class Clicked { Nothing, Download, Group, Downloads, Request, Friend };
    // What a notification was about, for when it's clicked.
    struct Target
    {
        Clicked what = Clicked::Nothing;
        qint64 id = 0; // the download or folder download
        QString path = {};
    };

    void updateVisibility();
    void updateState();
    void updateMenu();
    void onDownloadsFinished(const QList<DownloadNotices::Item> &items);
    void onDownloadsStopped(const QList<DownloadProblems::Item> &items);
    void onFriendsReset();
    void onFriendUpdated(int index);
    void onRequestsChanged();
    void onSuggestionsChanged();
    void open(const Target &target);
    void notify(const Target &target, const QString &title, const QString &text);
    void pauseAll(bool pause);

    DaemonClient *m_client;
    FriendsService *m_friends;
    TransfersService *m_transfers;
    FileActions *m_files;
    DownloadNotices *m_notices;
    DownloadProblems *m_problems;
    DesktopNotifications *m_notifications;
    QSystemTrayIcon *m_tray;
    QMenu *m_menu;
    QAction *m_pause;
    QAction *m_resume;
    QIcon m_icon;
    QIcon m_dimmed;

    // What's known already, so only changes are announced.
    QSet<QString> m_online;
    QSet<QString> m_requests;
    bool m_requestsKnown = false;
    QSet<QString> m_suggestions; // who by whom
    bool m_suggestionsKnown = false;
    QElapsedTimer m_connectedFor; // friends coming online right after connecting aren't news

    // The last notification shown by m_tray, which doesn't say which one was
    // clicked. Unset while m_notifications shows them: on Linux, Qt (6.8
    // to 6.11 at least) reports clicks on any program's notifications.
    std::optional<Target> m_trayTarget;
};
