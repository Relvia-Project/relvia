// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include <QDateTime>
#include <QDialog>
#include <QJsonArray>
#include <QJsonObject>
#include <QWidget>

class DaemonClient;
class FriendsService;
class QCheckBox;
class QLabel;
class QLineEdit;
class QPushButton;
class QTimer;
class QTreeWidget;

// Settings ▸ Remote Control: lets other computers control this daemon.
class RemoteControlPage : public QWidget
{
    Q_OBJECT

public:
    explicit RemoteControlPage(DaemonClient *client, QWidget *parent = nullptr);
    ~RemoteControlPage() override;

private:
    void onClientState();
    void refresh();
    void applyStatus(const QJsonObject &status);
    void applyControllers(const QJsonArray &controllers);
    void applyConfig();
    void createCode();
    void updateCodeExpiry();
    void updateControllerButtons();
    void renameController();
    void revokeController();
    void showError(const QString &what, const QString &message);

    DaemonClient *m_client;

    QCheckBox *m_enabled;
    QLineEdit *m_listen;
    QPushButton *m_apply;
    QLabel *m_statusIcon;
    QLabel *m_status;
    QLabel *m_fingerprint;

    QPushButton *m_createCode;
    QLabel *m_code;
    QLabel *m_codeInfo;
    QPushButton *m_copyCode;
    QTimer *m_codeTimer;
    QDateTime m_codeExpires;
    bool m_listening = false;

    QTreeWidget *m_controllers;
    QPushButton *m_rename;
    QPushButton *m_revoke;

    QJsonObject m_lastStatus;
    bool m_subscribed = false;
};

// Settings ▸ Privacy: friend requests and blocked people.
class PrivacyPage : public QWidget
{
    Q_OBJECT

public:
    explicit PrivacyPage(FriendsService *friends, QWidget *parent = nullptr);

private:
    void refreshBlocked();
    void unblock();

    FriendsService *m_friends;
    QCheckBox *m_acceptRequests;
    QTreeWidget *m_blocked;
    QPushButton *m_unblock;
};

class SettingsDialog : public QDialog
{
    Q_OBJECT

public:
    SettingsDialog(DaemonClient *client, FriendsService *friends, QWidget *parent = nullptr);
};
