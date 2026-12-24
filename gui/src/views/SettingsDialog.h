// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include <QDateTime>
#include <QDialog>
#include <QJsonArray>
#include <QJsonObject>
#include <QWidget>

#include "client/Friends.h"
#include "client/Transfers.h"

#include <optional>

class DaemonClient;
class FriendsService;
class TransfersService;
class UpdateService;
class QSpinBox;
class QCheckBox;
class QComboBox;
class QLabel;
class QLineEdit;
class QPlainTextEdit;
class QPushButton;
class QTimer;
class QTreeWidget;
class QTreeWidgetItem;
class QTimeEdit;

// Settings ▸ Remote Control: lets other computers control this daemon.
class RemoteControlPage : public QWidget
{
    Q_OBJECT

public:
    explicit RemoteControlPage(DaemonClient *client, QWidget *parent = nullptr);
    ~RemoteControlPage() override;

protected:
    void changeEvent(QEvent *event) override;

private:
    void onClientState();
    void refresh();
    void applyStatus(const QJsonObject &status);
    void applyControllers(const QJsonArray &controllers);
    static void showConnected(QTreeWidgetItem *item);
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

// Settings ▸ Downloads: the download folder, sharing it, downloads at once.
class DownloadsSettingsPage : public QWidget
{
    Q_OBJECT

public:
    DownloadsSettingsPage(DaemonClient *client, TransfersService *transfers, QWidget *parent = nullptr);

private:
    void refresh();
    void chooseFolder();
    void apply(const DownloadSettingsChange &change);

    DaemonClient *m_client;
    TransfersService *m_transfers;
    QLineEdit *m_dir;
    QPushButton *m_change;
    QCheckBox *m_share;
    QLabel *m_shareNote;
    QSpinBox *m_maxActive;
    QSpinBox *m_uploadLimit;
    QSpinBox *m_downloadLimit;
    QSpinBox *m_uploadSlots;
    // Alternate limits on a schedule.
    QCheckBox *m_scheduled;
    QSpinBox *m_altUpload;
    QSpinBox *m_altDownload;
    QTimeEdit *m_from;
    QTimeEdit *m_to;
    QList<QCheckBox *> m_days; // index = day, 0 for Sunday
    QLabel *m_altState;
    bool m_updating = false;

    LimitSchedule scheduleFromUi() const;
    void applySchedule();
};

// Settings ▸ General: this computer's GUI preferences (start at sign-in,
// notification area, notifications, quitting) and the identity (export and
// import).
class GeneralSettingsPage : public QWidget
{
    Q_OBJECT

public:
    GeneralSettingsPage(DaemonClient *client, FriendsService *friends, UpdateService *updates,
                        QWidget *parent = nullptr);

private:
    void refresh();
    void exportIdentity();
    void importIdentity();
    void readBackup(const QByteArray &data, const QString &passphrase);
    void confirmImport(const QByteArray &data, const QString &passphrase, const IdentityImport &r);
    QWidget *createAppBox();
    void refreshApp();
    QWidget *createUpdatesBox();
    void refreshUpdates();

    DaemonClient *m_client;
    FriendsService *m_friends;
    QCheckBox *m_autostart = nullptr;
    QCheckBox *m_showTray = nullptr;
    QCheckBox *m_closeToTray = nullptr;
    QCheckBox *m_notifyDownloads = nullptr;
    QCheckBox *m_notifyRequests = nullptr;
    QCheckBox *m_notifyProblems = nullptr;
    QSpinBox *m_newsLimit = nullptr;
    QCheckBox *m_notifyOnline = nullptr;
    QCheckBox *m_stopDaemon = nullptr;
    QLabel *m_trayNote = nullptr;
    UpdateService *m_updates;
    QCheckBox *m_checkUpdates = nullptr;
    QLabel *m_updatesNote = nullptr;
    QLabel *m_updatesState = nullptr;
    QLabel *m_download = nullptr; // link to the newer release's page
    QLabel *m_olderApp = nullptr;
    QPushButton *m_checkNow = nullptr;
    bool m_checking = false;
    QLabel *m_identity;
    QPushButton *m_export;
    QPushButton *m_import;
};

// Settings ▸ Sharing: names never shared and how often shares are fully
// rescanned (index.getSettings / index.setSettings).
class SharingSettingsPage : public QWidget
{
    Q_OBJECT

public:
    explicit SharingSettingsPage(DaemonClient *client, QWidget *parent = nullptr);

private:
    void refresh();
    void showSettings(const QJsonObject &settings);
    void apply(const QJsonObject &change);

    DaemonClient *m_client;
    QPlainTextEdit *m_ignore;
    QPushButton *m_applyIgnore;
    QLabel *m_defaults;
    QSpinBox *m_rescan;
    QStringList m_savedIgnore;
    bool m_updating = false;
};

// Settings ▸ Advanced: where the daemon keeps its data and logs, the log
// level and log viewer, and versions for bug reports.
class AdvancedSettingsPage : public QWidget
{
    Q_OBJECT

public:
    explicit AdvancedSettingsPage(DaemonClient *client, QWidget *parent = nullptr);

    // Opens the log viewer (also Help ▸ View Log).
    static void showLog(DaemonClient *client, QWidget *parent);

private:
    void refresh();
    void showLevel(const QString &level);
    void setLevel();

    DaemonClient *m_client;
    QLineEdit *m_dataDir;
    QLineEdit *m_logDir;
    QComboBox *m_level;
    QLabel *m_versions;
};

// Settings ▸ Network: the peer port, port mapping, LAN discovery,
// introductions, extra addresses and relaying for friends, with the
// reachability diagnosis.
class NetworkSettingsPage : public QWidget
{
    Q_OBJECT

public:
    explicit NetworkSettingsPage(DaemonClient *client, QWidget *parent = nullptr);
    ~NetworkSettingsPage() override;

private:
    void onClientState();
    void refresh();
    void applyStatus(const QJsonObject &status);
    void applyEdits();
    void setFlag(const QString &key, bool on);
    void applyRelayLimit();
    void check();
    void showError(const QString &what, const QString &message);

    DaemonClient *m_client;

    QLabel *m_icon;
    QLabel *m_summary;
    QLabel *m_explanation;
    QLabel *m_suggestions;
    QLabel *m_portTest;
    QPushButton *m_check;
    QLabel *m_mapping;
    QLabel *m_observed;
    QLabel *m_stunStatus;
    QPlainTextEdit *m_addresses; // one per line, scrolls past a few
    QLabel *m_unreachable;

    QSpinBox *m_port;
    QLabel *m_portNote;
    QLineEdit *m_extra;
    QPushButton *m_apply;
    QCheckBox *m_portMapping;
    QCheckBox *m_lan;
    QCheckBox *m_intros;
    QCheckBox *m_stun;
    QLabel *m_stunNote;
    QCheckBox *m_relay;
    QSpinBox *m_relayLimit;
    QLabel *m_relayStatus;
    qint64 m_relayLimitValue = -1; // as the daemon last reported it

    bool m_subscribed = false;
    bool m_updating = false;
    bool m_edited = false;
};

class SettingsDialog : public QDialog
{
    Q_OBJECT

public:
    SettingsDialog(DaemonClient *client, FriendsService *friends, TransfersService *transfers,
                   UpdateService *updates, QWidget *parent = nullptr);
};
