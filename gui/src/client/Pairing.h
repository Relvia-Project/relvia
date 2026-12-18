// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include "client/ConnectionProfile.h"
#include "client/DaemonStatus.h"

#include <QObject>

class JsonRpcConnection;

// Pairing with a remote daemon. See daemon/internal/remote/pairing.go for
// the protocol; the functions here must produce identical bytes.
namespace Pairing {

// Canonical form of a user-typed code (12 chars), or empty if malformed.
QString normalizeCode(const QString &input);
QByteArray controllerProof(const QString &normalizedCode, const QByteArray &fingerprint);
QByteArray daemonProof(const QString &normalizedCode, const QByteArray &fingerprint);
// AA:BB:... form of a fingerprint, matching the daemon's display.
QString formatFingerprint(const QByteArray &fingerprint);

} // namespace Pairing

// Runs one pairing attempt: connect, prove the code, verify the daemon's
// proof, and produce a remote connection profile.
class PairingSession : public QObject
{
    Q_OBJECT

public:
    explicit PairingSession(QObject *parent = nullptr);

    // `controllerName` is how this computer appears on the daemon.
    void start(const QString &host, quint16 port, const QString &code, const QString &controllerName);
    void cancel();

Q_SIGNALS:
    // `profile` has a new id and the daemon's host name as its name.
    void succeeded(const ConnectionProfile &profile, const DaemonStatus &status);
    void failed(const QString &message);

private:
    void onConnected();
    void fail(const QString &message);

    JsonRpcConnection *m_rpc;
    QString m_host;
    quint16 m_port = 0;
    QString m_code;
    QString m_name;
    bool m_active = false;
};
