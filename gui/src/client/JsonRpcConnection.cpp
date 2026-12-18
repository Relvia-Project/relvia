// SPDX-License-Identifier: GPL-3.0-or-later
#include "client/JsonRpcConnection.h"

#include <QJsonDocument>
#include <QJsonObject>

using namespace Qt::StringLiterals;

JsonRpcConnection::JsonRpcConnection(QObject *parent)
    : QObject(parent)
    , m_socket(new QLocalSocket(this))
{
    connect(m_socket, &QLocalSocket::connected, this, [this] {
        m_buffer.clear();
        Q_EMIT connected();
    });
    connect(m_socket, &QLocalSocket::disconnected, this, [this] {
        failAll({RpcError::ConnectionLost, tr("Connection to the daemon was lost."), {}});
        Q_EMIT disconnected();
    });
    connect(m_socket, &QLocalSocket::errorOccurred, this,
            [this](QLocalSocket::LocalSocketError err) {
                Q_EMIT errorOccurred(err, m_socket->errorString());
            });
    connect(m_socket, &QLocalSocket::readyRead, this, &JsonRpcConnection::onReadyRead);

    m_timeoutTimer.setInterval(1000);
    connect(&m_timeoutTimer, &QTimer::timeout, this, &JsonRpcConnection::checkTimeouts);
}

JsonRpcConnection::~JsonRpcConnection()
{
    // Don't run handlers from the destructor: their contexts may be half
    // destroyed already.
    m_pending.clear();
    m_socket->disconnect(this);
}

void JsonRpcConnection::connectToServer(const QString &endpoint)
{
    if (m_socket->state() != QLocalSocket::UnconnectedState)
        m_socket->abort();
    m_socket->connectToServer(endpoint, QIODevice::ReadWrite);
}

void JsonRpcConnection::disconnectFromServer()
{
    m_socket->disconnectFromServer();
}

bool JsonRpcConnection::isConnected() const
{
    return m_socket->state() == QLocalSocket::ConnectedState;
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

    if (!isConnected()) {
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
    m_socket->write(line);
    if (!m_timeoutTimer.isActive())
        m_timeoutTimer.start();
}

void JsonRpcConnection::onReadyRead()
{
    m_buffer.append(m_socket->readAll());
    qsizetype start = 0;
    for (;;) {
        const qsizetype nl = m_buffer.indexOf('\n', start);
        if (nl < 0)
            break;
        const QByteArray line = m_buffer.mid(start, nl - start).trimmed();
        start = nl + 1;
        if (!line.isEmpty())
            handleLine(line);
        // A handler may have disconnected us (which clears the buffer).
        if (!isConnected())
            return;
    }
    m_buffer.remove(0, start);
    if (m_buffer.size() > MaxMessageSize) {
        // A peer that never sends a newline: protect our memory.
        m_buffer.clear();
        m_socket->abort();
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
