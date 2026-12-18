// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include "client/DaemonClient.h"

#include <QMainWindow>

class BrowsePage;
class DisconnectedPage;
class FileListService;
class FriendsPage;
class FriendsService;
class SearchPage;
class SharesPage;
class SharesService;
class ProfileStore;
class QLabel;
class QListWidget;
class QSplitter;
class QStackedWidget;

class MainWindow : public QMainWindow
{
    Q_OBJECT

public:
    MainWindow(DaemonClient *client, ProfileStore *profiles, QWidget *parent = nullptr);

    // Disconnects from the current daemon and connects to the saved profile.
    void connectToProfile(const QString &id);

protected:
    void closeEvent(QCloseEvent *event) override;

private:
    void createMenus();
    void createPages();
    void createStatusBar();
    void addPage(const QIcon &icon, const QString &name, QWidget *page);
    void onStateChanged();
    void showAbout();
    void rebuildConnectMenu();
    void updateTitle();
    void addRemoteDaemon();
    void manageConnections();
    // Opens the path mapping editor for a profile (default: the current
    // one), optionally adding a rule suggested for daemonPath.
    void editPathMappings(const QString &profileId = {}, const QString &suggestFor = {},
                          QWidget *parent = nullptr);
    void pairAgain();
    void showSettings();
    void showFriendsPage();
    void showPage(QWidget *page);
    void updateFriendsSummary();
    void updateIndexSummary();
    void copyMyCode();
    bool localDaemonAvailable() const;
    void restoreSettings();
    void saveSettings() const;

    DaemonClient *m_client;
    ProfileStore *m_profiles;
    FriendsService *m_friends;
    FriendsPage *m_friendsPage = nullptr;
    SharesService *m_shares;
    SharesPage *m_sharesPage = nullptr;
    FileListService *m_lists;
    SearchPage *m_searchPage = nullptr;
    BrowsePage *m_browsePage = nullptr;
    int m_friendsRow = -1;
    QList<QAction *> m_connectedActions; // enabled only while connected
    QMenu *m_connectMenu = nullptr;
    QAction *m_settingsAction = nullptr;
    QStackedWidget *m_root;          // disconnected page | main area
    DisconnectedPage *m_disconnected;
    QSplitter *m_mainArea;
    QListWidget *m_nav;
    QStackedWidget *m_pages;
    QLabel *m_connIcon;
    QLabel *m_connText;
    QLabel *m_friendsIcon;
    QLabel *m_friendsText;
    QLabel *m_indexText;
    QList<QAction *> m_pageActions;
};
