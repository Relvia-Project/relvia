// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include "client/RpcError.h"

#include <QDateTime>
#include <QJsonObject>
#include <QObject>
#include <QString>

#include <functional>

class DaemonClient;

// Result of update.status (daemon/internal/api.UpdateStatus).
struct UpdateStatus
{
    bool check = false; // the daemon checks once a day
    QString manifestUrl;
    QString current;   // the daemon's version
    QString packaging; // how the daemon was installed (buildinfo.Packaging)
    QString latest;    // "" until a check succeeded
    QString released;  // YYYY-MM-DD or ""
    QString url;       // the release's page, on the project's site
    bool security = false;
    bool available = false; // latest is newer than the daemon
    QDateTime checkedAt;
    QString error;
    QDateTime errorAt;
    QDateTime nextCheck;

    static UpdateStatus fromJson(const QJsonObject &o);
};

// Release versions (MAJOR.MINOR.PATCH), compared as the daemon does
// (daemon/internal/update): anything else, such as "0.0.0-dev", is not a
// release and is never older or newer than another version.
namespace ReleaseVersion {
bool isRelease(const QString &v);
// Whether latest is a newer release than current.
bool isNewer(const QString &latest, const QString &current);
} // namespace ReleaseVersion

// What to tell the user about updates, from the daemon's last check: this
// app and its daemon are compared with the latest release.
struct UpdateNotice
{
    bool show = false;
    QString latest;   // the version the notice is about
    bool security = false;
    QString text;     // one or two sentences
    QString url;      // where Download… goes

    // appVersion: this GUI's version. localDaemon: the daemon runs on this
    // computer (installed with the app, so one update covers both).
    static UpdateNotice from(const UpdateStatus &st, const QString &appVersion, bool localDaemon,
                             const QString &daemonName);
    // How to update a daemon installed this way, as a sentence.
    static QString howToUpdate(const QString &packaging);
};

// Keeps the connected daemon's update status (update.status, the
// update.changed event) and wraps update.setSettings and update.checkNow.
// Daemons without the "update" feature have none: isSupported() is false.
class UpdateService : public QObject
{
    Q_OBJECT

public:
    using Done = std::function<void(const RpcError *error)>;

    explicit UpdateService(DaemonClient *client, QObject *parent = nullptr);

    bool isSupported() const;
    // True once the status was loaded after connecting.
    bool isLoaded() const { return m_loaded; }
    const UpdateStatus &status() const { return m_status; }

    void setCheck(bool on, QObject *context, Done done);
    void checkNow(QObject *context, Done done);

Q_SIGNALS:
    void changed();

private:
    void onClientState();
    void onNotification(const QString &method, const QJsonValue &params);
    void refresh();
    void apply(const QJsonValue &v);
    void call(const QString &method, const QJsonObject &params, QObject *context, Done done);

    DaemonClient *m_client;
    bool m_connected = false;
    bool m_loaded = false;
    quint64 m_generation = 0;
    UpdateStatus m_status;
};
