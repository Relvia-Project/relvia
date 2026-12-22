// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include "client/ConnectionProfile.h"
#include "client/DaemonStatus.h"
#include "client/JsonRpcConnection.h"

#include <QElapsedTimer>
#include <QJsonValue>
#include <QObject>
#include <QTimer>

#include <functional>
#include <initializer_list>

// Manages the connection to one daemon (a connection profile): connects,
// authenticates remote sessions, optionally starts a local daemon,
// reconnects with backoff, and keeps the daemon's status.
class DaemonClient : public QObject
{
    Q_OBJECT

public:
    enum class State {
        Disconnected,   // not connected; a retry may be scheduled
        Connecting,     // connection attempt in progress
        StartingDaemon, // we launched a local daemon and are waiting for it
        Connected,      // connected, authenticated and daemon.status received
    };
    Q_ENUM(State)

    // Why the last attempt failed, when it needs the user's attention
    // rather than a retry.
    enum class Problem {
        None,
        NotAuthorized, // the daemon rejected our token (revoked): pair again
        IdentityChanged, // the certificate no longer matches the pin
        NoToken, // a remote profile without its token (the keychain didn't
                 // give it): never logs in with an empty one
        IncompatibleVersion, // the daemon's API version is outside what we
                             // support: update one side (retries slowly)
        ServiceDenied, // the Windows service runs, but its group doesn't
                       // include us: an administrator must add us, and we
                       // must sign in again
        ServiceSignIn, // we were added to the service's group since we
                       // signed in: sign in again
        Stopped, // the user stopped the local daemon (stopDaemon()): it
                 // isn't launched again until reconnectNow()
    };
    Q_ENUM(Problem)

    explicit DaemonClient(QObject *parent = nullptr);

    const ConnectionProfile &profile() const { return m_profile; }
    // Switches to another daemon (disconnects from the current one). Call
    // start() or reconnectNow() afterwards. With stopStartedDaemon, a
    // daemon this client launched (startedDaemon()) is asked to stop,
    // unless the new profile is the same local endpoint.
    void setProfile(const ConnectionProfile &profile, bool stopStartedDaemon = false);
    // Updates the current profile's path mappings without reconnecting.
    void setPathMappings(const QList<PathMapping> &mappings);
    // Translates paths for this daemon: identity for the local profile,
    // else the profile's mappings (case rules from the daemon's OS).
    PathMapper pathMapper() const;
    bool daemonIsWindows() const;

    // Local daemon binary to launch when nothing is listening on a local
    // profile. Empty means never launch one.
    QString daemonExecutable() const { return m_daemonExe; }
    void setDaemonExecutable(const QString &path) { m_daemonExe = path; }
    // Extra arguments passed to a launched daemon.
    void setDaemonArguments(const QStringList &args) { m_daemonArgs = args; }

    // The Windows service stands in for a daemon of our own
    // on the default local profile: when nothing listens on our endpoint,
    // its pipe is tried, and while it is installed no daemon of our own is
    // launched. Tests replace its endpoint (empty: no service) and the
    // check whether it is installed.
    void setServiceEndpoint(const QString &endpoint);
    void setServiceInstalledCheck(std::function<bool()> check) { m_serviceInstalled = std::move(check); }
    void setServiceGroupCheck(std::function<bool()> check) { m_inServiceGroup = std::move(check); }
    // Whether the last connection attempt (or the connection) uses the
    // service's pipe.
    bool viaService() const { return m_viaService; }
    // Whether we are connected to a daemon this client launched: its
    // process ID is the one we started. Stays true across reconnects to
    // the same process; false for a daemon started any other way (the
    // service, a systemd unit, by hand, or by another GUI).
    bool startedDaemon() const;

    // Whether stopDaemon() applies: connected to a daemon on this computer
    // that isn't the Windows service (which Windows starts and stops).
    bool canStopDaemon() const;
    // Asks the local daemon to stop, whoever started it. The connection
    // then ends with Problem::Stopped: no retries, and no daemon launched,
    // until reconnectNow(). onError gets the daemon's refusal, if any.
    void stopDaemon(std::function<void(const QString &message)> onError = {});
    // Whether restartDaemon() applies: connected to a daemon that has
    // daemon.restart, here or on another computer.
    bool canRestartDaemon() const;
    // Asks the daemon to restart in its own process, then reconnects. No
    // daemon is launched while it restarts: that would be a second one.
    // onError gets the daemon's refusal, if any.
    void restartDaemon(std::function<void(const QString &message)> onError = {});

    void start();
    // Retry immediately (e.g. the user clicked "Retry"); also re-allows
    // launching the daemon and clears a Problem.
    void reconnectNow();
    void disconnectFromDaemon();

    State state() const { return m_state; }
    Problem problem() const { return m_problem; }
    QString lastError() const { return m_lastError; }
    const DaemonStatus &status() const { return m_status; }
    // Seconds until the next automatic retry (0 if none scheduled).
    int secondsUntilRetry() const;

    JsonRpcConnection *rpc() const { return m_rpc; }

    // Finds relviad: `hint` if it exists, else $RELVIA_DAEMON, else next to
    // the GUI executable, else on PATH. Returns an empty string if not found.
    static QString findDaemonExecutable(const QString &hint = {});

    // Whether a notification is daemon.eventsDropped naming one of topics:
    // the daemon had to drop events on them (its queue for us was full),
    // so reload what they describe.
    static bool eventsDropped(const QString &method, const QJsonValue &params,
                              std::initializer_list<QLatin1StringView> topics);

Q_SIGNALS:
    void stateChanged(DaemonClient::State state);
    void statusChanged();
    void pathMappingsChanged();

private:
    void attemptConnect();
    void onConnected();
    void onDisconnected();
    void onConnectError(JsonRpcConnection::ConnectError error, const QString &message);
    void requestStatus();
    // Schedules a retry unless `problem` needs the user.
    void fail(const QString &message, Problem problem = Problem::None);
    // Explains a daemon whose API version we don't support, and what to
    // update.
    QString incompatibleMessage(const DaemonStatus &st) const;
    bool launchDaemon();
    // Asks the daemon on a local endpoint to stop if it is still process
    // pid, over a connection of its own (ours is about to be closed, which
    // would discard a request not yet written).
    void stopLocalDaemon(const QString &endpoint, qint64 pid);
    void setState(State s);
    // The service's endpoint for the current profile, or empty.
    QString serviceEndpoint() const;

    JsonRpcConnection *m_rpc;
    ConnectionProfile m_profile;
    QString m_daemonExe;
    QStringList m_daemonArgs;
    State m_state = State::Disconnected;
    Problem m_problem = Problem::None;
    QString m_lastError;
    DaemonStatus m_status;

    QTimer m_retryTimer;
    int m_retryDelayMs;
    bool m_launched = false;
    QElapsedTimer m_launchClock;
    qint64 m_launchedPid = 0; // the daemon we last launched, or 0
    bool m_stopping = false; // stopDaemon() asked it to stop
    bool m_restarting = false; // restartDaemon() asked it to restart

    QString m_serviceEndpoint;
    bool m_serviceEndpointSet = false;
    std::function<bool()> m_serviceInstalled;
    std::function<bool()> m_inServiceGroup;
    bool m_viaService = false;
};
