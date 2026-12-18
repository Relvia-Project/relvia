// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include "client/DaemonClient.h"

#include <QMainWindow>

class DisconnectedPage;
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
    void pairAgain();
    void showSettings();
    bool localDaemonAvailable() const;
    void restoreSettings();
    void saveSettings() const;

    DaemonClient *m_client;
    ProfileStore *m_profiles;
    QMenu *m_connectMenu = nullptr;
    QAction *m_settingsAction = nullptr;
    QStackedWidget *m_root;          // disconnected page | main area
    DisconnectedPage *m_disconnected;
    QSplitter *m_mainArea;
    QListWidget *m_nav;
    QStackedWidget *m_pages;
    QLabel *m_connIcon;
    QLabel *m_connText;
    QList<QAction *> m_pageActions;
};
