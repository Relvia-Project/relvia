// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include "client/DaemonStatus.h"
#include "client/JsonRpcConnection.h"

#include <QElapsedTimer>
#include <QObject>
#include <QTimer>

// Manages the connection to one daemon: connects, optionally starts a local
// daemon, reconnects with backoff, and keeps the daemon's status.
class DaemonClient : public QObject
{
    Q_OBJECT

public:
    enum class State {
        Disconnected,   // not connected; a retry may be scheduled
        Connecting,     // connection attempt in progress
        StartingDaemon, // we launched a local daemon and are waiting for it
        Connected,      // connected and daemon.status received
    };
    Q_ENUM(State)

    explicit DaemonClient(QObject *parent = nullptr);

    QString endpoint() const { return m_endpoint; }
    void setEndpoint(const QString &endpoint) { m_endpoint = endpoint; }

    // Local daemon binary to launch when nothing is listening. Empty means
    // never launch one (GUI-only use).
    QString daemonExecutable() const { return m_daemonExe; }
    void setDaemonExecutable(const QString &path) { m_daemonExe = path; }

    // Extra arguments passed to a launched daemon.
    void setDaemonArguments(const QStringList &args) { m_daemonArgs = args; }

    void start();
    // Retry immediately (e.g. the user clicked "Retry"); also re-allows
    // launching the daemon.
    void reconnectNow();

    State state() const { return m_state; }
    QString lastError() const { return m_lastError; }
    const DaemonStatus &status() const { return m_status; }
    // Seconds until the next automatic retry (0 if none scheduled).
    int secondsUntilRetry() const;

    JsonRpcConnection *rpc() const { return m_rpc; }

    // Finds relviad: `hint` if it exists, else $RELVIA_DAEMON, else next to
    // the GUI executable, else on PATH. Returns an empty string if not found.
    static QString findDaemonExecutable(const QString &hint = {});

Q_SIGNALS:
    void stateChanged(DaemonClient::State state);
    void statusChanged();

private:
    void attemptConnect();
    void onConnected();
    void onDisconnected();
    void onSocketError(QLocalSocket::LocalSocketError error, const QString &message);
    void fail(const QString &message);
    bool launchDaemon();
    void setState(State s);

    JsonRpcConnection *m_rpc;
    QString m_endpoint;
    QString m_daemonExe;
    QStringList m_daemonArgs;
    State m_state = State::Disconnected;
    QString m_lastError;
    DaemonStatus m_status;

    QTimer m_retryTimer;
    int m_retryDelayMs;
    bool m_launched = false;
    QElapsedTimer m_launchClock;
};
