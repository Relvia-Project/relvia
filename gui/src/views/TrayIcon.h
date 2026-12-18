// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include <QElapsedTimer>
#include <QObject>
#include <QSet>
#include <QSystemTrayIcon>

class DaemonClient;
class FileActions;
class FriendsService;
class TransfersService;
class QAction;
class QMenu;
struct Download;

// The notification area icon: connection state, speeds and friends in its
// tooltip, a menu (open, pause or resume all downloads, quit), and desktop
// notifications for finished downloads, friend requests and friends coming
// online, as AppSettings allows.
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
    void showTransfersRequested(qint64 downloadId);
    void showFriendsRequested();
    void quitRequested();

private:
    enum class Clicked { Nothing, Download, Request, Friend };

    void updateVisibility();
    void updateState();
    void updateMenu();
    void onDownloadCompleted(const Download &d);
    void onFriendsReset();
    void onFriendUpdated(int index);
    void onRequestsChanged();
    void onMessageClicked();
    void notify(Clicked what, const QString &title, const QString &text, qint64 downloadId = 0,
                const QString &path = {});
    void pauseAll(bool pause);

    DaemonClient *m_client;
    FriendsService *m_friends;
    TransfersService *m_transfers;
    FileActions *m_files;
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
    QElapsedTimer m_connectedFor; // friends coming online right after connecting aren't news

    // What the last notification was about, for when it's clicked.
    Clicked m_clicked = Clicked::Nothing;
    qint64 m_clickedDownload = 0;
    QString m_clickedPath;
};
