// SPDX-License-Identifier: GPL-3.0-or-later
#include "client/DaemonClient.h"

#include "client/Endpoint.h"

#include <QCoreApplication>
#include <QDir>
#include <QFileInfo>
#include <QJsonObject>
#include <QProcess>
#include <QStandardPaths>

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
} // namespace

DaemonClient::DaemonClient(QObject *parent)
    : QObject(parent)
    , m_rpc(new JsonRpcConnection(this))
    , m_endpoint(Endpoint::defaultLocal())
    , m_retryDelayMs(InitialRetryMs)
{
    m_retryTimer.setSingleShot(true);
    connect(&m_retryTimer, &QTimer::timeout, this, &DaemonClient::attemptConnect);
    connect(m_rpc, &JsonRpcConnection::connected, this, &DaemonClient::onConnected);
    connect(m_rpc, &JsonRpcConnection::disconnected, this, &DaemonClient::onDisconnected);
    connect(m_rpc, &JsonRpcConnection::errorOccurred, this, &DaemonClient::onSocketError);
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
    attemptConnect();
}

int DaemonClient::secondsUntilRetry() const
{
    return m_retryTimer.isActive() ? (m_retryTimer.remainingTime() + 999) / 1000 : 0;
}

void DaemonClient::attemptConnect()
{
    if (m_state != State::StartingDaemon)
        setState(State::Connecting);
    m_rpc->connectToServer(m_endpoint);
}

void DaemonClient::onConnected()
{
    m_retryDelayMs = InitialRetryMs;
    m_rpc->call(
        u"daemon.status"_s, {}, this,
        [this](const QJsonValue &result) {
            m_status = DaemonStatus::fromJson(result.toObject());
            if (!m_status.isValid()) {
                fail(tr("The daemon sent an invalid status reply."));
                m_rpc->disconnectFromServer();
                return;
            }
            m_lastError.clear();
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
    if (m_state == State::Connected) {
        m_status = {};
        Q_EMIT statusChanged();
        // The daemon went away (crash, shutdown, upgrade). Allow launching
        // it again, but only if the last launch wasn't moments ago, to avoid
        // a restart loop with a daemon that dies on startup.
        if (!m_launchClock.isValid() || m_launchClock.elapsed() > 30000)
            m_launched = false;
        fail(tr("The connection to the daemon was lost."));
    }
}

void DaemonClient::onSocketError(QLocalSocket::LocalSocketError error, const QString &message)
{
    if (m_state == State::Connected)
        return; // onDisconnected handles a broken connection

    const bool nobodyListening = error == QLocalSocket::ServerNotFoundError
                                 || error == QLocalSocket::ConnectionRefusedError;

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
}

void DaemonClient::fail(const QString &message)
{
    m_lastError = message;
    m_retryTimer.start(m_retryDelayMs);
    m_retryDelayMs = qMin(m_retryDelayMs * 2, MaxRetryMs);
    setState(State::Disconnected);
}

bool DaemonClient::launchDaemon()
{
    m_launched = true;
    m_launchClock.start();

    QProcess proc;
    proc.setProgram(m_daemonExe);
    QStringList args{u"--quiet"_s};
    if (m_endpoint != Endpoint::defaultLocal())
        args << u"--endpoint"_s << m_endpoint;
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
    return proc.startDetached();
}

void DaemonClient::setState(State s)
{
    if (m_state == s)
        return;
    m_state = s;
    Q_EMIT stateChanged(s);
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
