// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include "client/RpcError.h"

#include <QDeadlineTimer>
#include <QHash>
#include <QJsonValue>
#include <QObject>
#include <QPointer>
#include <QTimer>

#include <functional>

class QIODevice;
class QLocalSocket;
class QSslSocket;

// Newline-delimited JSON-RPC 2.0 client, mirroring daemon/internal/control.
// Transports: a local socket (named pipe on Windows, Unix socket elsewhere)
// or TLS to a remote daemon, authenticated by certificate fingerprint.
class JsonRpcConnection : public QObject
{
    Q_OBJECT

public:
    using ResultHandler = std::function<void(const QJsonValue &result)>;
    using ErrorHandler = std::function<void(const RpcError &error)>;

    enum class ConnectError {
        NoListener,   // nothing listening / connection refused
        HostNotFound, // DNS failure
        Timeout,      // no connection within the timeout
        Tls,          // TLS handshake failed
        PinMismatch,  // the daemon's certificate isn't the pinned one
        AccessDenied, // a local endpoint exists, but its ACL doesn't let us in
        Other,
    };
    Q_ENUM(ConnectError)

    static constexpr qsizetype MaxMessageSize = 8 * 1024 * 1024;
    static constexpr int ConnectTimeoutMs = 15000;

    explicit JsonRpcConnection(QObject *parent = nullptr);
    ~JsonRpcConnection() override;

    // Connects to a local daemon endpoint (pipe name or socket path).
    void connectLocal(const QString &endpoint);
    // Connects to a remote daemon over TLS. If `pin` (SHA-256 of the
    // certificate's DER) is non-empty the certificate must match it;
    // otherwise any certificate is accepted (pairing) and its fingerprint
    // is available from peerFingerprint().
    void connectTls(const QString &host, quint16 port, const QByteArray &pin);
    void disconnectFromServer();

    // True once the transport is up (and, for TLS, the pin verified).
    bool isConnected() const { return m_ready; }
    // SHA-256 of the remote daemon's certificate (TLS only).
    QByteArray peerFingerprint() const { return m_peerFingerprint; }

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
    // Connecting failed, or the connection broke before it was ready.
    void errorOccurred(JsonRpcConnection::ConnectError error, const QString &message);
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

    void resetTransport();
    void setReady();
    void onTransportClosed();
    void connectFailed(ConnectError error, const QString &message);
    void onReadyRead();
    void handleLine(const QByteArray &line);
    void checkTimeouts();
    void failAll(const RpcError &error);
    static void deliver(const Pending &p, const QJsonValue *result, const RpcError *error);

    QLocalSocket *m_local = nullptr;
    QSslSocket *m_tls = nullptr;
    QIODevice *m_device = nullptr;
    bool m_ready = false;
    QByteArray m_pin;
    QByteArray m_peerFingerprint;
    QTimer m_connectTimer;

    QByteArray m_buffer;
    // m_buffer has no newline before this: a long message arriving in many
    // reads is searched once, not from its start on every read.
    qsizetype m_scanned = 0;
    qint64 m_nextId = 1;
    QHash<qint64, Pending> m_pending;
    QTimer m_timeoutTimer;
    int m_callTimeoutMs = 30000;
};
