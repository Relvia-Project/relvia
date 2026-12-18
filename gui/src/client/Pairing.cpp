// SPDX-License-Identifier: GPL-3.0-or-later
#include "client/Pairing.h"

#include "client/JsonRpcConnection.h"

#include <QJsonObject>
#include <QMessageAuthenticationCode>

using namespace Qt::StringLiterals;

namespace Pairing {

namespace {
constexpr qsizetype CodeLength = 12;
constexpr QLatin1StringView Alphabet("0123456789ABCDEFGHJKMNPQRSTVWXYZ");

QByteArray proof(QByteArrayView label, const QString &code, const QByteArray &fingerprint)
{
    QMessageAuthenticationCode mac(QCryptographicHash::Sha256, code.toLatin1());
    mac.addData(label);
    mac.addData(fingerprint);
    return mac.result();
}
} // namespace

QString normalizeCode(const QString &input)
{
    QString out;
    for (QChar c : input.toUpper()) {
        if (c == u'-' || c == u' ' || c == u'\t')
            continue;
        if (c == u'I' || c == u'L')
            c = u'1';
        else if (c == u'O')
            c = u'0';
        if (!Alphabet.contains(c))
            return {};
        out.append(c);
    }
    return out.size() == CodeLength ? out : QString();
}

QByteArray controllerProof(const QString &code, const QByteArray &fingerprint)
{
    return proof(QByteArrayView("relvia-pair-v1/controller\0", 26), code, fingerprint);
}

QByteArray daemonProof(const QString &code, const QByteArray &fingerprint)
{
    return proof(QByteArrayView("relvia-pair-v1/daemon\0", 22), code, fingerprint);
}

QString formatFingerprint(const QByteArray &fingerprint)
{
    return QString::fromLatin1(fingerprint.toHex(':').toUpper());
}

} // namespace Pairing

PairingSession::PairingSession(QObject *parent)
    : QObject(parent)
    , m_rpc(new JsonRpcConnection(this))
{
    connect(m_rpc, &JsonRpcConnection::connected, this, &PairingSession::onConnected);
    connect(m_rpc, &JsonRpcConnection::errorOccurred, this,
            [this](JsonRpcConnection::ConnectError e, const QString &msg) {
                using CE = JsonRpcConnection::ConnectError;
                switch (e) {
                case CE::NoListener:
                    fail(tr("Nothing is accepting connections at %1:%2. Check the address, and that "
                            "remote control is enabled on the daemon.")
                             .arg(m_host)
                             .arg(m_port));
                    break;
                case CE::HostNotFound:
                    fail(tr("The address “%1” could not be found.").arg(m_host));
                    break;
                case CE::Timeout:
                    fail(tr("The connection timed out. Check the address and any firewall."));
                    break;
                case CE::Tls:
                    fail(tr("A secure connection could not be set up. Is this a Relvia daemon? (%1)")
                             .arg(msg));
                    break;
                default:
                    fail(msg);
                    break;
                }
            });
    connect(m_rpc, &JsonRpcConnection::disconnected, this, [this] {
        fail(tr("The daemon closed the connection."));
    });
}

void PairingSession::start(const QString &host, quint16 port, const QString &code,
                           const QString &controllerName)
{
    m_host = host.trimmed();
    m_port = port;
    m_code = Pairing::normalizeCode(code);
    m_name = controllerName.trimmed();
    if (m_code.isEmpty()) {
        m_active = true;
        fail(tr("The pairing code should be 12 letters and digits, like 7KQ2-MD4X-9HFA."));
        return;
    }
    m_active = true;
    m_rpc->connectTls(m_host, m_port, {}); // pin learned during pairing
}

void PairingSession::cancel()
{
    m_active = false;
    m_rpc->disconnectFromServer();
}

void PairingSession::onConnected()
{
    const QByteArray fp = m_rpc->peerFingerprint();
    const QJsonObject params{
        {u"proof"_s, QString::fromLatin1(Pairing::controllerProof(m_code, fp).toBase64())},
        {u"name"_s, m_name},
    };
    m_rpc->call(
        u"pair.prove"_s, params, this,
        [this, fp](const QJsonValue &v) {
            const QJsonObject r = v.toObject();
            const QByteArray daemonProof =
                QByteArray::fromBase64(r.value(u"daemonProof"_s).toString().toLatin1());
            if (daemonProof != Pairing::daemonProof(m_code, fp)) {
                // The other end accepted our proof but can't prove it knows
                // the code: don't trust anything it sent.
                fail(tr("The daemon could not prove it issued this pairing code. The connection "
                        "may be intercepted."));
                return;
            }
            ConnectionProfile p;
            p.id = ConnectionProfile::newId();
            p.kind = ConnectionProfile::Kind::Remote;
            p.host = m_host;
            p.port = m_port;
            p.certPin = fp;
            p.controllerId = r.value(u"controllerId"_s).toString();
            p.token = r.value(u"token"_s).toString();
            p.name = m_host;
            if (!p.isValid()) {
                fail(tr("The daemon sent an incomplete pairing reply."));
                return;
            }
            // The session is now authorized: fetch the daemon's host name.
            m_rpc->call(
                u"daemon.status"_s, {}, this,
                [this, p](const QJsonValue &sv) mutable {
                    const DaemonStatus st = DaemonStatus::fromJson(sv.toObject());
                    if (!st.hostname.isEmpty())
                        p.name = st.hostname;
                    m_active = false;
                    m_rpc->disconnectFromServer();
                    Q_EMIT succeeded(p, st);
                },
                [this, p](const RpcError &) {
                    m_active = false;
                    m_rpc->disconnectFromServer();
                    Q_EMIT succeeded(p, {});
                });
        },
        [this](const RpcError &e) { fail(e.message); });
}

void PairingSession::fail(const QString &message)
{
    if (!m_active)
        return;
    m_active = false;
    m_rpc->disconnectFromServer();
    Q_EMIT failed(message);
}
