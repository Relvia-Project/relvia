// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include "client/RpcError.h"

#include <QDeadlineTimer>
#include <QHash>
#include <QJsonValue>
#include <QLocalSocket>
#include <QObject>
#include <QPointer>
#include <QTimer>

#include <functional>

// Newline-delimited JSON-RPC 2.0 client over a QLocalSocket (named pipe on
// Windows, Unix socket elsewhere). Mirrors daemon/internal/control.
class JsonRpcConnection : public QObject
{
    Q_OBJECT

public:
    using ResultHandler = std::function<void(const QJsonValue &result)>;
    using ErrorHandler = std::function<void(const RpcError &error)>;

    static constexpr qsizetype MaxMessageSize = 8 * 1024 * 1024;

    explicit JsonRpcConnection(QObject *parent = nullptr);
    ~JsonRpcConnection() override;

    void connectToServer(const QString &endpoint);
    void disconnectFromServer();
    bool isConnected() const;

    int callTimeout() const { return m_callTimeoutMs; }
    void setCallTimeout(int ms) { m_callTimeoutMs = ms; }

    // Calls a daemon method. Exactly one handler runs, asynchronously, unless
    // `context` is destroyed first (then neither runs). `context` may be
    // null, in which case the handlers always run.
    void call(const QString &method, const QJsonValue &params, QObject *context,
              ResultHandler onResult, ErrorHandler onError = {});

Q_SIGNALS:
    void connected();
    void disconnected();
    // Connecting failed, or the connection broke.
    void errorOccurred(QLocalSocket::LocalSocketError error, const QString &message);
    void notificationReceived(const QString &method, const QJsonValue &params);

private:
    struct Pending
    {
        QPointer<QObject> context;
        bool hasContext = false;
        ResultHandler onResult;
        ErrorHandler onError;
        QDeadlineTimer deadline;
    };

    void onReadyRead();
    void handleLine(const QByteArray &line);
    void checkTimeouts();
    void failAll(const RpcError &error);
    static void deliver(const Pending &p, const QJsonValue *result, const RpcError *error);

    QLocalSocket *m_socket;
    QByteArray m_buffer;
    qint64 m_nextId = 1;
    QHash<qint64, Pending> m_pending;
    QTimer m_timeoutTimer;
    int m_callTimeoutMs = 30000;
};
