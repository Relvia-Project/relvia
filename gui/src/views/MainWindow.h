// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include "client/DaemonClient.h"

#include <QMainWindow>

class DisconnectedPage;
class QLabel;
class QListWidget;
class QSplitter;
class QStackedWidget;

class MainWindow : public QMainWindow
{
    Q_OBJECT

public:
    explicit MainWindow(DaemonClient *client, QWidget *parent = nullptr);

protected:
    void closeEvent(QCloseEvent *event) override;

private:
    void createMenus();
    void createPages();
    void createStatusBar();
    void addPage(const QIcon &icon, const QString &name, QWidget *page);
    void onStateChanged();
    void showAbout();
    void restoreSettings();
    void saveSettings() const;

    DaemonClient *m_client;
    QStackedWidget *m_root;          // disconnected page | main area
    DisconnectedPage *m_disconnected;
    QSplitter *m_mainArea;
    QListWidget *m_nav;
    QStackedWidget *m_pages;
    QLabel *m_connIcon;
    QLabel *m_connText;
    QList<QAction *> m_pageActions;
};
