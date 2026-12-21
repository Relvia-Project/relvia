// SPDX-License-Identifier: GPL-3.0-or-later
#include "client/JsonRpcConnection.h"

#include <QCryptographicHash>
#include <QJsonDocument>
#include <QJsonObject>
#include <QLocalSocket>
#include <QSslConfiguration>
#include <QSslSocket>

#include <algorithm>

#ifdef Q_OS_WIN
#include "client/Endpoint.h"

#include <qt_windows.h>

#include <aclapi.h>
#include <sddl.h>

#include <vector>
#endif

using namespace Qt::StringLiterals;

#ifdef Q_OS_WIN
namespace {

// The TOKEN_USER of a token, or empty.
std::vector<BYTE> tokenUser(HANDLE token)
{
    DWORD n = 0;
    GetTokenInformation(token, TokenUser, nullptr, 0, &n);
    if (n == 0)
        return {};
    std::vector<BYTE> buf(n);
    if (!GetTokenInformation(token, TokenUser, buf.data(), n, &n))
        return {};
    return buf;
}

// Whether the process serving a named pipe runs as the current user. Any
// local program can create the pipe's name before the daemon does.
bool pipeServerIsUs(HANDLE pipe)
{
    ULONG pid = 0;
    if (!GetNamedPipeServerProcessId(pipe, &pid))
        return false;
    HANDLE proc = OpenProcess(PROCESS_QUERY_LIMITED_INFORMATION, FALSE, pid);
    if (!proc)
        return false; // not even allowed to look at it: not ours
    HANDLE token = nullptr;
    const bool opened = OpenProcessToken(proc, TOKEN_QUERY, &token);
    CloseHandle(proc);
    if (!opened)
        return false;
    const std::vector<BYTE> theirs = tokenUser(token);
    CloseHandle(token);
    if (!OpenProcessToken(GetCurrentProcess(), TOKEN_QUERY, &token))
        return false;
    const std::vector<BYTE> ours = tokenUser(token);
    CloseHandle(token);
    return !theirs.empty() && !ours.empty()
           && EqualSid(reinterpret_cast<const TOKEN_USER *>(theirs.data())->User.Sid,
                       reinterpret_cast<const TOKEN_USER *>(ours.data())->User.Sid);
}

// Whether the Relvia service owns a pipe. Other users can't read the
// service's token, so the service sets itself as its pipe's owner, which
// only an administrator could fake (control.checkPipeOwner).
bool pipeOwnedByService(HANDLE pipe)
{
    PSID owner = nullptr;
    PSECURITY_DESCRIPTOR sd = nullptr;
    if (GetSecurityInfo(pipe, SE_KERNEL_OBJECT, OWNER_SECURITY_INFORMATION, &owner, nullptr,
                        nullptr, nullptr, &sd)
        != ERROR_SUCCESS)
        return false;
    bool ok = false;
    LPWSTR str = nullptr;
    if (owner && ConvertSidToStringSidW(owner, &str)) {
        ok = QString::fromWCharArray(str)
             == Endpoint::serviceSid(QString::fromUtf16(Endpoint::ServiceName));
        LocalFree(str);
    }
    LocalFree(sd);
    return ok;
}

} // namespace
#endif

JsonRpcConnection::JsonRpcConnection(QObject *parent)
    : QObject(parent)
{
    m_timeoutTimer.setInterval(1000);
    connect(&m_timeoutTimer, &QTimer::timeout, this, &JsonRpcConnection::checkTimeouts);

    m_connectTimer.setSingleShot(true);
    connect(&m_connectTimer, &QTimer::timeout, this, [this] {
        connectFailed(ConnectError::Timeout, tr("The connection timed out."));
    });
}

JsonRpcConnection::~JsonRpcConnection()
{
    // Don't run handlers from the destructor: their contexts may be half
    // destroyed already.
    m_pending.clear();
    if (m_local)
        m_local->disconnect(this);
    if (m_tls)
        m_tls->disconnect(this);
}

void JsonRpcConnection::resetTransport()
{
    m_connectTimer.stop();
    const bool wasReady = m_ready;
    m_ready = false;
    m_buffer.clear();
    m_scanned = 0;
    m_peerFingerprint.clear();
    for (QIODevice *d : {static_cast<QIODevice *>(m_local), static_cast<QIODevice *>(m_tls)}) {
        if (!d)
            continue;
        d->disconnect(this);
        if (auto *ls = qobject_cast<QLocalSocket *>(d))
            ls->abort();
        else if (auto *ts = qobject_cast<QSslSocket *>(d))
            ts->abort();
        d->deleteLater();
    }
    m_local = nullptr;
    m_tls = nullptr;
    m_device = nullptr;
    if (wasReady) {
        failAll({RpcError::ConnectionLost, tr("Connection to the daemon was lost."), {}});
        Q_EMIT disconnected();
    }
}

void JsonRpcConnection::connectLocal(const QString &endpoint)
{
    resetTransport();
    m_local = new QLocalSocket(this);
    m_device = m_local;
    connect(m_local, &QLocalSocket::connected, this, [this] {
#ifdef Q_OS_WIN
        // On Windows the descriptor is the pipe's HANDLE.
        const auto pipe = reinterpret_cast<HANDLE>(m_local->socketDescriptor());
        if (!pipeServerIsUs(pipe)
            && !(Endpoint::isServiceLocal(m_local->serverName()) && pipeOwnedByService(pipe))) {
            connectFailed(ConnectError::Other,
                          tr("Another program, not your Relvia daemon, is using the daemon's "
                             "connection name. Relvia won't talk to it."));
            return;
        }
#endif
        setReady();
    });
    connect(m_local, &QLocalSocket::disconnected, this, &JsonRpcConnection::onTransportClosed);
    connect(m_local, &QLocalSocket::readyRead, this, &JsonRpcConnection::onReadyRead);
    connect(m_local, &QLocalSocket::errorOccurred, this, [this](QLocalSocket::LocalSocketError e) {
        if (m_ready)
            return; // the disconnected signal handles a broken connection
        const bool noListener = e == QLocalSocket::ServerNotFoundError
                                || e == QLocalSocket::ConnectionRefusedError;
        connectFailed(noListener                               ? ConnectError::NoListener
                      : e == QLocalSocket::SocketAccessError ? ConnectError::AccessDenied
                                                               : ConnectError::Other,
                      m_local->errorString());
    });
    m_connectTimer.start(ConnectTimeoutMs);
    m_local->connectToServer(endpoint, QIODevice::ReadWrite);
}

void JsonRpcConnection::connectTls(const QString &host, quint16 port, const QByteArray &pin)
{
    resetTransport();
    m_pin = pin;
    m_tls = new QSslSocket(this);
    m_device = m_tls;

    // The daemon's certificate is self-signed; it is authenticated by its
    // fingerprint (checked in `encrypted` before anything is sent), not by
    // a CA chain or host name.
    QSslConfiguration cfg = QSslConfiguration::defaultConfiguration();
    cfg.setPeerVerifyMode(QSslSocket::VerifyNone);
    cfg.setProtocol(QSsl::TlsV1_2OrLater);
    m_tls->setSslConfiguration(cfg);

    connect(m_tls, &QSslSocket::encrypted, this, [this] {
        const QSslCertificate cert = m_tls->peerCertificate();
        m_peerFingerprint = cert.isNull() ? QByteArray() : cert.digest(QCryptographicHash::Sha256);
        if (m_peerFingerprint.isEmpty()) {
            connectFailed(ConnectError::Tls, tr("The daemon did not present a certificate."));
            return;
        }
        if (!m_pin.isEmpty() && m_peerFingerprint != m_pin) {
            connectFailed(ConnectError::PinMismatch,
                          tr("The daemon's identity has changed. This can mean someone is "
                             "intercepting the connection, or the daemon was reinstalled. "
                             "Pair again only if you know why it changed."));
            return;
        }
        setReady();
    });
    connect(m_tls, &QSslSocket::disconnected, this, &JsonRpcConnection::onTransportClosed);
    connect(m_tls, &QSslSocket::readyRead, this, &JsonRpcConnection::onReadyRead);
    connect(m_tls, &QSslSocket::errorOccurred, this, [this](QAbstractSocket::SocketError e) {
        if (m_ready)
            return;
        ConnectError ce = ConnectError::Other;
        switch (e) {
        case QAbstractSocket::ConnectionRefusedError:
            ce = ConnectError::NoListener;
            break;
        case QAbstractSocket::HostNotFoundError:
            ce = ConnectError::HostNotFound;
            break;
        case QAbstractSocket::SocketTimeoutError:
            ce = ConnectError::Timeout;
            break;
        case QAbstractSocket::SslHandshakeFailedError:
        case QAbstractSocket::SslInternalError:
        case QAbstractSocket::SslInvalidUserDataError:
            ce = ConnectError::Tls;
            break;
        case QAbstractSocket::RemoteHostClosedError:
            // Closed during the handshake: typically not a Relvia daemon.
            ce = ConnectError::Tls;
            break;
        default:
            break;
        }
        connectFailed(ce, m_tls->errorString());
    });
    m_connectTimer.start(ConnectTimeoutMs);
    m_tls->connectToHostEncrypted(host, port);
}

void JsonRpcConnection::setReady()
{
    m_connectTimer.stop();
    m_buffer.clear();
    m_scanned = 0;
    m_ready = true;
    Q_EMIT connected();
}

void JsonRpcConnection::onTransportClosed()
{
    if (m_ready)
        resetTransport(); // emits disconnected()
}

void JsonRpcConnection::connectFailed(ConnectError error, const QString &message)
{
    if (m_ready || !m_device)
        return;
    resetTransport();
    Q_EMIT errorOccurred(error, message);
}

void JsonRpcConnection::disconnectFromServer()
{
    if (!m_device)
        return;
    if (m_ready) {
        resetTransport();
        return;
    }
    // Still connecting: just drop it quietly.
    m_ready = false;
    resetTransport();
}

void JsonRpcConnection::call(const QString &method, const QJsonValue &params, QObject *context,
                             ResultHandler onResult, ErrorHandler onError)
{
    Pending p;
    p.context = context;
    p.hasContext = context != nullptr;
    p.onResult = std::move(onResult);
    p.onError = std::move(onError);
    p.deadline = QDeadlineTimer(m_callTimeoutMs);

    if (!m_ready) {
        // Keep handlers asynchronous even on immediate failure.
        QTimer::singleShot(0, this, [p] {
            RpcError e{RpcError::ConnectionLost, tr("Not connected to the daemon."), {}};
            deliver(p, nullptr, &e);
        });
        return;
    }

    const qint64 id = m_nextId++;
    QJsonObject req{
        {u"jsonrpc"_s, u"2.0"_s},
        {u"id"_s, id},
        {u"method"_s, method},
    };
    if (!params.isNull() && !params.isUndefined())
        req.insert(u"params"_s, params);

    QByteArray line = QJsonDocument(req).toJson(QJsonDocument::Compact);
    line.append('\n');
    m_pending.insert(id, std::move(p));
    m_device->write(line);
    if (!m_timeoutTimer.isActive())
        m_timeoutTimer.start();
}

void JsonRpcConnection::onReadyRead()
{
    if (!m_device)
        return;
    QIODevice *dev = m_device;
    m_buffer.append(dev->readAll());
    qsizetype start = 0;
    for (;;) {
        const qsizetype nl = m_buffer.indexOf('\n', std::max(start, m_scanned));
        if (nl < 0)
            break;
        const QByteArray line = m_buffer.mid(start, nl - start).trimmed();
        start = nl + 1;
        if (!line.isEmpty())
            handleLine(line);
        // A handler may have closed or replaced the connection.
        if (m_device != dev || !m_ready)
            return;
    }
    m_buffer.remove(0, start);
    m_scanned = m_buffer.size();
    if (m_buffer.size() > MaxMessageSize) {
        // A peer that never sends a newline: protect our memory.
        resetTransport();
    }
}

void JsonRpcConnection::handleLine(const QByteArray &line)
{
    QJsonParseError perr;
    const QJsonDocument doc = QJsonDocument::fromJson(line, &perr);
    if (perr.error != QJsonParseError::NoError || !doc.isObject())
        return;
    const QJsonObject msg = doc.object();

    const QJsonValue idVal = msg.value(u"id"_s);
    if (msg.contains(u"method"_s) && (idVal.isUndefined() || idVal.isNull())) {
        Q_EMIT notificationReceived(msg.value(u"method"_s).toString(), msg.value(u"params"_s));
        return;
    }
    if (!idVal.isDouble())
        return;

    const auto it = m_pending.find(idVal.toInteger());
    if (it == m_pending.end())
        return;
    const Pending p = std::move(it.value());
    m_pending.erase(it);
    if (m_pending.isEmpty())
        m_timeoutTimer.stop();

    if (msg.contains(u"error"_s)) {
        const QJsonObject e = msg.value(u"error"_s).toObject();
        RpcError err{e.value(u"code"_s).toInt(RpcError::InternalError),
                     e.value(u"message"_s).toString(), e.value(u"data"_s)};
        deliver(p, nullptr, &err);
    } else {
        const QJsonValue result = msg.value(u"result"_s);
        deliver(p, &result, nullptr);
    }
}

void JsonRpcConnection::checkTimeouts()
{
    QList<Pending> expired;
    for (auto it = m_pending.begin(); it != m_pending.end();) {
        if (it->deadline.hasExpired()) {
            expired.append(std::move(it.value()));
            it = m_pending.erase(it);
        } else {
            ++it;
        }
    }
    if (m_pending.isEmpty())
        m_timeoutTimer.stop();
    const RpcError e{RpcError::Timeout, tr("The daemon did not respond in time."), {}};
    for (const Pending &p : std::as_const(expired))
        deliver(p, nullptr, &e);
}

void JsonRpcConnection::failAll(const RpcError &error)
{
    // Swap first: handlers may issue new calls.
    QHash<qint64, Pending> pending;
    pending.swap(m_pending);
    m_timeoutTimer.stop();
    for (const Pending &p : std::as_const(pending))
        deliver(p, nullptr, &error);
}

void JsonRpcConnection::deliver(const Pending &p, const QJsonValue *result, const RpcError *error)
{
    if (p.hasContext && !p.context)
        return; // the receiver is gone
    if (result) {
        if (p.onResult)
            p.onResult(*result);
    } else if (p.onError) {
        p.onError(*error);
    }
}
