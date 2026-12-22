// SPDX-License-Identifier: GPL-3.0-or-later
#include "client/DaemonClient.h"

#include "client/Endpoint.h"

#include <QCoreApplication>
#include <QDir>
#include <QFileInfo>
#include <QJsonArray>
#include <QJsonObject>
#include <QProcess>
#include <QStandardPaths>

#include <algorithm>
#include <utility>

#ifdef Q_OS_WIN
#ifndef NOMINMAX
#define NOMINMAX
#endif
#include <windows.h>
#endif

using namespace Qt::StringLiterals;

namespace {
constexpr int InitialRetryMs = 1000;
constexpr int MaxRetryMs = 30000;
constexpr int LaunchPollMs = 250;
constexpr int LaunchTimeoutMs = 15000;
constexpr int CodeUnauthorized = -32010; // control.CodeUnauthorized
} // namespace

DaemonClient::DaemonClient(QObject *parent)
    : QObject(parent)
    , m_rpc(new JsonRpcConnection(this))
    , m_profile(ConnectionProfile::makeLocal())
    , m_retryDelayMs(InitialRetryMs)
    , m_serviceInstalled(&Endpoint::serviceInstalled)
    , m_inServiceGroup(&Endpoint::inServiceGroup)
{
    m_retryTimer.setSingleShot(true);
    connect(&m_retryTimer, &QTimer::timeout, this, &DaemonClient::attemptConnect);
    connect(m_rpc, &JsonRpcConnection::connected, this, &DaemonClient::onConnected);
    connect(m_rpc, &JsonRpcConnection::disconnected, this, &DaemonClient::onDisconnected);
    connect(m_rpc, &JsonRpcConnection::errorOccurred, this, &DaemonClient::onConnectError);
}

void DaemonClient::setProfile(const ConnectionProfile &profile, bool stopStartedDaemon)
{
    const bool sameDaemon = profile.isLocal() && profile.target() == m_profile.target();
    if (stopStartedDaemon && !sameDaemon && startedDaemon())
        stopLocalDaemon(m_profile.target(), m_launchedPid);
    disconnectFromDaemon();
    m_profile = profile;
    m_launched = false;
    m_launchedPid = 0;
    m_stopping = false;
    m_restarting = false;
    m_problem = Problem::None;
    m_lastError.clear();
}

void DaemonClient::setServiceEndpoint(const QString &endpoint)
{
    m_serviceEndpoint = endpoint;
    m_serviceEndpointSet = true;
}

QString DaemonClient::serviceEndpoint() const
{
    if (!m_profile.isLocal())
        return {};
    if (m_serviceEndpointSet)
        return m_serviceEndpoint;
    // Only for the default endpoint: one chosen on purpose is used alone.
    return m_profile.endpoint.isEmpty() ? Endpoint::serviceLocal() : QString();
}

void DaemonClient::setPathMappings(const QList<PathMapping> &mappings)
{
    m_profile.mappings = mappings;
    Q_EMIT pathMappingsChanged();
}

bool DaemonClient::daemonIsWindows() const
{
    if (!m_status.os.isEmpty())
        return m_status.os == QLatin1String("windows");
    return m_status.pathSeparator == QLatin1String("\\");
}

PathMapper DaemonClient::pathMapper() const
{
    if (m_profile.isLocal())
        return PathMapper::identity();
    return PathMapper(m_profile.mappings, daemonIsWindows());
}

void DaemonClient::start()
{
    attemptConnect();
}

void DaemonClient::reconnectNow()
{
    m_retryTimer.stop();
    m_retryDelayMs = InitialRetryMs;
    m_launched = false;
    m_stopping = false;
    m_restarting = false;
    m_problem = Problem::None;
    attemptConnect();
}

bool DaemonClient::canRestartDaemon() const
{
    return m_state == State::Connected && m_status.has("daemon.restart"_L1);
}

void DaemonClient::restartDaemon(std::function<void(const QString &message)> onError)
{
    if (!canRestartDaemon())
        return;
    m_restarting = true;
    m_rpc->call(
        u"daemon.restart"_s, QJsonValue(), this, [](const QJsonValue &) {},
        [this, onError](const RpcError &e) {
            if (e.code == RpcError::ConnectionLost)
                return; // it restarted before the reply reached us
            m_restarting = false;
            if (onError)
                onError(e.message);
        });
}

bool DaemonClient::canStopDaemon() const
{
    return m_state == State::Connected && m_profile.isLocal() && !m_viaService && !m_status.service;
}

void DaemonClient::stopDaemon(std::function<void(const QString &message)> onError)
{
    if (!canStopDaemon())
        return;
    m_stopping = true;
    m_rpc->call(
        u"daemon.shutdown"_s, QJsonValue(), this, [](const QJsonValue &) {},
        [this, onError](const RpcError &e) {
            if (e.code == RpcError::ConnectionLost)
                return; // it stopped before the reply reached us
            m_stopping = false;
            if (onError)
                onError(e.message);
        });
}

void DaemonClient::disconnectFromDaemon()
{
    m_retryTimer.stop();
    const bool wasConnected = m_state == State::Connected;
    setState(State::Disconnected); // before disconnecting: not a "lost" connection
    m_rpc->disconnectFromServer();
    if (wasConnected) {
        m_status = {};
        Q_EMIT statusChanged();
    }
}

bool DaemonClient::startedDaemon() const
{
    return m_state == State::Connected && m_profile.isLocal() && !m_viaService && !m_status.service
           && m_launchedPid > 0 && m_status.pid == m_launchedPid;
}

int DaemonClient::secondsUntilRetry() const
{
    return m_retryTimer.isActive() ? (m_retryTimer.remainingTime() + 999) / 1000 : 0;
}

void DaemonClient::attemptConnect()
{
    if (m_state != State::StartingDaemon)
        setState(State::Connecting);
    if (!m_profile.isLocal() && m_profile.token.isEmpty()) {
        // An empty token would be refused as "revoked", and counted as a
        // failed login against our address.
        fail(tr("Relvia can't read this connection's key."), Problem::NoToken);
        return;
    }
    m_viaService = false;
    if (m_profile.isLocal()) {
        m_rpc->connectLocal(m_profile.target());
    } else {
        m_rpc->connectTls(m_profile.host, m_profile.port, m_profile.certPin);
    }
}

void DaemonClient::onConnected()
{
    m_retryDelayMs = InitialRetryMs;
    if (m_profile.isLocal()) {
        requestStatus();
        return;
    }
    const QJsonObject params{
        {u"controllerId"_s, m_profile.controllerId},
        {u"token"_s, m_profile.token},
    };
    m_rpc->call(
        u"auth.login"_s, params, this, [this](const QJsonValue &) { requestStatus(); },
        [this](const RpcError &e) {
            if (e.code == CodeUnauthorized)
                fail(e.message, Problem::NotAuthorized);
            else
                fail(tr("Logging in to the daemon failed: %1").arg(e.message));
            m_rpc->disconnectFromServer();
        });
}

void DaemonClient::requestStatus()
{
    m_rpc->call(
        u"daemon.status"_s, {}, this,
        [this](const QJsonValue &result) {
            m_status = DaemonStatus::fromJson(result.toObject());
            if (!m_status.isValid()) {
                fail(tr("The daemon sent an invalid status reply."));
                m_rpc->disconnectFromServer();
                return;
            }
            if (!m_status.isCompatible()) {
                // Between us lies a breaking change: don't guess.
                const DaemonStatus st = std::exchange(m_status, {});
                fail(incompatibleMessage(st), Problem::IncompatibleVersion);
                m_rpc->disconnectFromServer();
                return;
            }
            m_lastError.clear();
            m_problem = Problem::None;
            setState(State::Connected);
            Q_EMIT statusChanged();
        },
        [this](const RpcError &e) {
            fail(tr("The daemon did not answer the status request: %1").arg(e.message));
            m_rpc->disconnectFromServer();
        });
}

void DaemonClient::onDisconnected()
{
    if (m_state != State::Connected)
        return;
    m_status = {};
    Q_EMIT statusChanged();
    if (std::exchange(m_stopping, false)) {
        m_launched = true; // so it isn't started again at once
        fail(tr("You stopped the daemon."), Problem::Stopped);
        return;
    }
    if (std::exchange(m_restarting, false)) {
        // Nothing listens for a moment: don't launch another daemon then.
        m_launched = true;
        m_retryDelayMs = InitialRetryMs;
        fail(tr("The daemon is restarting."));
        return;
    }
    // The daemon went away (crash, shutdown, upgrade, revoked us). Allow
    // launching a local daemon again, but not if the last launch was
    // moments ago, to avoid a restart loop with a daemon that dies on start.
    if (!m_launchClock.isValid() || m_launchClock.elapsed() > 30000)
        m_launched = false;
    fail(tr("The connection to the daemon was lost."));
}

void DaemonClient::onConnectError(JsonRpcConnection::ConnectError error, const QString &message)
{
    using CE = JsonRpcConnection::ConnectError;
    if (m_state == State::Disconnected)
        return; // we disconnected on purpose
    const bool nobodyListening = error == CE::NoListener;

    if (m_profile.isLocal()) {
        const QString service = serviceEndpoint();
        if (!m_viaService && nobodyListening && !service.isEmpty()) {
            m_viaService = true;
            m_rpc->connectLocal(service);
            return;
        }
        if (m_viaService) {
            if (error == CE::AccessDenied && m_inServiceGroup && m_inServiceGroup()) {
                fail(tr("Your Windows account may use the Relvia service now, but Windows applies "
                        "that only from your next sign-in. Sign out of Windows and back in."),
                     Problem::ServiceSignIn);
                return;
            }
            if (error == CE::AccessDenied) {
                fail(tr("The Relvia service runs on this computer, but your Windows account may "
                        "not use it. An administrator can add you to the “Relvia Users” group, "
                        "for example with “relvia service allow-user %1”. Then sign out of "
                        "Windows and back in.")
                         .arg(qEnvironmentVariable("USERNAME")),
                     Problem::ServiceDenied);
                return;
            }
            if (!nobodyListening) {
                fail(message);
                return;
            }
            m_viaService = false; // it isn't running either
        }
        if (!service.isEmpty() && m_serviceInstalled && m_serviceInstalled()) {
            // The service replaces a daemon of our own: never start one
            // beside it, which would be a second identity.
            fail(tr("The Relvia service on this computer isn't running. Windows starts it "
                    "shortly after it starts up; an administrator can also start it in "
                    "Services."));
            return;
        }
        if (m_state == State::StartingDaemon) {
            if (nobodyListening && m_launchClock.elapsed() < LaunchTimeoutMs) {
                m_retryTimer.start(LaunchPollMs);
                return;
            }
            fail(tr("The daemon was started but did not become reachable: %1").arg(message));
            return;
        }
        if (nobodyListening && !m_launched && !m_daemonExe.isEmpty()) {
            if (launchDaemon()) {
                setState(State::StartingDaemon);
                m_retryTimer.start(LaunchPollMs);
                return;
            }
            fail(tr("Could not start the daemon (%1).").arg(QDir::toNativeSeparators(m_daemonExe)));
            return;
        }
        fail(nobodyListening ? tr("The Relvia daemon is not running.") : message);
        return;
    }

    switch (error) {
    case CE::PinMismatch:
        fail(message, Problem::IdentityChanged);
        break;
    case CE::NoListener:
        fail(tr("%1 is not accepting connections. The daemon may be stopped, or remote control "
                "turned off.")
                 .arg(m_profile.target()));
        break;
    case CE::HostNotFound:
        fail(tr("The address “%1” could not be found.").arg(m_profile.host));
        break;
    case CE::Timeout:
        fail(tr("Connecting to %1 timed out.").arg(m_profile.target()));
        break;
    default:
        fail(message);
        break;
    }
}

QString DaemonClient::incompatibleMessage(const DaemonStatus &st) const
{
    const QString app = QCoreApplication::applicationVersion();
    if (st.apiVersion < DaemonStatus::MinApiVersion) {
        if (m_profile.isLocal())
            return tr("It runs Relvia %1, which is too old for this app (Relvia %2). Update the "
                      "Relvia daemon on this computer.")
                .arg(st.version, app);
        return tr("It runs Relvia %1, which is too old for this app (Relvia %2). Update Relvia "
                  "on %3.")
            .arg(st.version, app, m_profile.name);
    }
    return tr("It runs Relvia %1, which is newer than this app (Relvia %2) can work with. Update "
              "Relvia on this computer.")
        .arg(st.version, app);
}

void DaemonClient::fail(const QString &message, Problem problem)
{
    m_lastError = message;
    m_problem = problem;
    // A version mismatch goes away when one side is updated: keep checking
    // (the delay grows to MaxRetryMs).
    if (problem == Problem::None || problem == Problem::IncompatibleVersion) {
        m_retryTimer.start(m_retryDelayMs);
        m_retryDelayMs = qMin(m_retryDelayMs * 2, MaxRetryMs);
    } else {
        m_retryTimer.stop(); // retrying won't help; the user must act
    }
    setState(State::Disconnected);
}

bool DaemonClient::launchDaemon()
{
    m_launched = true;
    m_launchClock.start();

    QProcess proc;
    proc.setProgram(m_daemonExe);
    QStringList args{u"--quiet"_s};
    if (!m_profile.endpoint.isEmpty() && m_profile.endpoint != Endpoint::defaultLocal())
        args << u"--endpoint"_s << m_profile.endpoint;
    args << m_daemonArgs;
    proc.setArguments(args);
    proc.setStandardInputFile(QProcess::nullDevice());
    proc.setStandardOutputFile(QProcess::nullDevice());
    proc.setStandardErrorFile(QProcess::nullDevice());
#ifdef Q_OS_WIN
    // relviad is a console program; don't flash a console window.
    proc.setCreateProcessArgumentsModifier([](QProcess::CreateProcessArguments *a) {
        a->flags &= ~DWORD(CREATE_NEW_CONSOLE);
        a->flags |= CREATE_NO_WINDOW;
    });
#endif
    qint64 pid = 0;
    if (!proc.startDetached(&pid))
        return false;
    m_launchedPid = pid;
    return true;
}

void DaemonClient::stopLocalDaemon(const QString &endpoint, qint64 pid)
{
    auto *conn = new JsonRpcConnection(this);
    conn->setCallTimeout(5000);
    const auto done = [conn] { conn->deleteLater(); };
    QTimer::singleShot(15000, conn, done); // in case nothing ever answers
    connect(conn, &JsonRpcConnection::errorOccurred, conn, done);
    connect(conn, &JsonRpcConnection::connected, conn, [conn, pid, done] {
        conn->call(
            u"daemon.status"_s, QJsonValue(), conn,
            [conn, pid, done](const QJsonValue &result) {
                // Another daemon may have taken the endpoint since.
                if (DaemonStatus::fromJson(result.toObject()).pid != pid) {
                    done();
                    return;
                }
                conn->call(
                    u"daemon.shutdown"_s, QJsonValue(), conn,
                    [done](const QJsonValue &) { done(); }, [done](const RpcError &) { done(); });
            },
            [done](const RpcError &) { done(); });
    });
    conn->connectLocal(endpoint);
}

void DaemonClient::setState(State s)
{
    if (m_state == s)
        return;
    m_state = s;
    Q_EMIT stateChanged(s);
}

bool DaemonClient::eventsDropped(const QString &method, const QJsonValue &params,
                                 std::initializer_list<QLatin1StringView> topics)
{
    if (method != "daemon.eventsDropped"_L1)
        return false;
    const QJsonArray dropped = params.toObject().value("topics"_L1).toArray();
    for (const QJsonValue &t : dropped) {
        if (std::ranges::find(topics, t.toString()) != topics.end())
            return true;
    }
    return false;
}

QString DaemonClient::findDaemonExecutable(const QString &hint)
{
    auto usable = [](const QString &p) {
        const QFileInfo fi(p);
        return fi.isFile() && fi.isExecutable();
    };
    if (!hint.isEmpty())
        return usable(hint) ? QFileInfo(hint).absoluteFilePath() : QString();

    const QString env = qEnvironmentVariable("RELVIA_DAEMON");
    if (!env.isEmpty() && usable(env))
        return QFileInfo(env).absoluteFilePath();

#ifdef Q_OS_WIN
    const QString exeName = u"relviad.exe"_s;
#else
    const QString exeName = u"relviad"_s;
#endif
    const QString bundled = QDir(QCoreApplication::applicationDirPath()).filePath(exeName);
    if (usable(bundled))
        return bundled;

    return QStandardPaths::findExecutable(u"relviad"_s);
}
