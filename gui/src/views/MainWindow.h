// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include "client/DaemonClient.h"

#include <QMainWindow>
#include <QPointer>

class BrowsePage;
class DisconnectedPage;
class DockEvents;
class DownloadActions;
class FileActions;
class FileListService;
class FriendsPage;
class FriendsService;
class MappingHealth;
class SearchPage;
class SharesPage;
class SharesService;
class StatisticsDialog;
class TransfersPage;
class TransfersService;
class TrayIcon;
class UpdateBar;
class UpdateService;
class ProfileStore;
class QLabel;
class QStackedWidget;
class QTabWidget;

class MainWindow : public QMainWindow
{
    Q_OBJECT

public:
    MainWindow(DaemonClient *client, ProfileStore *profiles, QWidget *parent = nullptr);

    // Disconnects from the current daemon and connects to the saved profile.
    void connectToProfile(const QString &id);
    // Shows the window, or (minimized: true) starts in the notification
    // area if there is one, else minimized.
    void showAtStartup(bool minimized);
    // Quits the GUI, first stopping a daemon on this computer if the user
    // asked for that.
    void quit();
    // Shows the window, restored, in front of the others.
    void bringToFront();

protected:
    void closeEvent(QCloseEvent *event) override;
    void changeEvent(QEvent *event) override;

private:
    void createMenus();
    void createPages();
    void createStatusBar();
    void addPage(const QIcon &icon, const QString &name, QWidget *page);
    void onStateChanged();
    void showAbout();
    void showStatistics();
    void rebuildConnectMenu();
    void updateTitle();
    void addRemoteDaemon();
    // Stops the local daemon, after asking (File ▸ Stop Daemon).
    void stopDaemon();
    // Restarts the daemon in its own process (File ▸ Restart Daemon).
    void restartDaemon();
    void manageConnections();
    // Opens the path mapping editor for a profile (default: the current
    // one), optionally adding a rule suggested for daemonPath.
    void editPathMappings(const QString &profileId = {}, const QString &suggestFor = {},
                          QWidget *parent = nullptr);
    void pairAgain();
    // Try Again for a connection whose key the keychain didn't give.
    void readToken();
    // Once connected after pairing again: offers to revoke the pairing
    // that was replaced, if the daemon still has it.
    void offerRevokeOldPairing();
    void showSettings();
    void openWebPage(const QString &url);
    void showFriendsPage();
    void showPage(QWidget *page);
    void updateFriendsSummary();
    // Redraws the status bar's dots, whose grey depends on the theme.
    void updateStatusDots();
    void updateIndexSummary();
    void updateTransfersSummary();
    void copyMyCode();
    // Offers the setup wizard once per connection to a daemon that isn't
    // set up.
    void maybeOfferSetup();
    bool localDaemonAvailable() const;
    void restoreSettings();
    void saveSettings() const;
    // The current profile's page, column widths and split positions.
    void restoreLayout();
    void saveLayout() const;

    DaemonClient *m_client;
    ProfileStore *m_profiles;
    FriendsService *m_friends;
    FriendsPage *m_friendsPage = nullptr;
    SharesService *m_shares;
    SharesPage *m_sharesPage = nullptr;
    FileListService *m_lists;
    SearchPage *m_searchPage = nullptr;
    BrowsePage *m_browsePage = nullptr;
    TransfersService *m_transfers;
    UpdateService *m_updates;
    UpdateBar *m_updateBar;
    MappingHealth *m_mappingHealth;
    FileActions *m_files;
    DownloadActions *m_downloads;
    TransfersPage *m_transfersPage = nullptr;
    int m_friendsRow = -1;
    int m_transfersRow = -1;
    QList<QAction *> m_connectedActions; // enabled only while connected
    QMenu *m_connectMenu = nullptr;
    QAction *m_settingsAction = nullptr;
    QStackedWidget *m_root;          // disconnected page | tabs
    DisconnectedPage *m_disconnected;
    QTabWidget *m_tabs;              // the pages
    QLabel *m_connIcon;
    QLabel *m_connText;
    QLabel *m_friendsIcon;
    QLabel *m_friendsText;
    QLabel *m_indexText;
    QLabel *m_transferText;
    QList<QAction *> m_pageActions;
    TrayIcon *m_tray;
    QPointer<StatisticsDialog> m_statistics; // while open
    DockEvents *m_dock = nullptr; // macOS only
    bool m_started = false; // showAtStartup was called
    bool m_quitting = false;
    QString m_setupOffered; // profile the wizard was last offered for
    // The controller a profile had before pairing again.
    struct
    {
        QString profileId;
        QString controllerId;
    } m_oldPairing;
};
