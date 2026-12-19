// SPDX-License-Identifier: GPL-3.0-or-later
#include "DaemonProcess.h"
#include "client/ConnectionProfile.h"
#include "client/Pairing.h"
#include "client/SecretStore.h"

#include <QSettings>
#include <QTcpServer>
#include <QSignalSpy>
#include <QTemporaryDir>
#include <QTest>

namespace {
using Status = SecretStore::Secret::Status;

// An in-memory keychain, which can be "locked".
class FakeSecrets : public SecretStore
{
public:
    explicit FakeSecrets(QHash<QString, QString> *data, const bool *locked = nullptr)
        : m_data(data)
        , m_locked(locked)
    {
    }
    QString name() const override { return QStringLiteral("fake"); }
    Secret read(const QString &key) override
    {
        if (m_locked && *m_locked)
            return {Status::Unavailable, {}};
        if (!m_data->contains(key))
            return {Status::NotFound, {}};
        return {Status::Found, m_data->value(key)};
    }
    bool write(const QString &key, const QString &, const QString &value) override
    {
        ++writes;
        m_data->insert(key, value);
        return true;
    }
    void remove(const QString &key) override { m_data->remove(key); }
    int writes = 0;

private:
    QHash<QString, QString> *m_data;
    const bool *m_locked;
};

ConnectionProfile makeRemote()
{
    ConnectionProfile remote;
    remote.id = ConnectionProfile::newId();
    remote.name = QStringLiteral("NAS");
    remote.kind = ConnectionProfile::Kind::Remote;
    remote.host = QStringLiteral("nas.lan");
    remote.port = 40000;
    remote.certPin = QByteArray(32, char(7));
    remote.controllerId = QStringLiteral("abc");
    remote.token = QStringLiteral("secret");
    return remote;
}
} // namespace

class TestPairing : public QObject
{
    Q_OBJECT

private Q_SLOTS:
    void normalizeCode_data()
    {
        QTest::addColumn<QString>("input");
        QTest::addColumn<QString>("expected");
        // Same vectors as daemon/internal/remote TestNormalizeCode.
        QTest::newRow("formatted") << "7KQ2-MD4X-9HFA" << "7KQ2MD4X9HFA";
        QTest::newRow("lower+spaces") << "7kq2 md4x 9hfa" << "7KQ2MD4X9HFA";
        QTest::newRow("bare") << "7KQ2MD4X9HFA" << "7KQ2MD4X9HFA";
        QTest::newRow("lookalikes") << "IL0O-0000-0000" << "110000000000";
        QTest::newRow("padded") << " 7KQ2-MD4X-9HFA\t" << "7KQ2MD4X9HFA";
        QTest::newRow("short") << "7KQ2-MD4X-9HF" << "";
        QTest::newRow("long") << "7KQ2-MD4X-9HFAA" << "";
        QTest::newRow("U not allowed") << "7KQ2-MD4X-9HFU" << "";
        QTest::newRow("underscore") << "7KQ2_MD4X_9HFA" << "";
    }

    void normalizeCode()
    {
        QFETCH(QString, input);
        QFETCH(QString, expected);
        QCOMPARE(Pairing::normalizeCode(input), expected);
    }

    void proofVectors()
    {
        // Same vectors as daemon/internal/remote TestProofVectors (computed
        // independently with openssl).
        const QByteArray fp(32, char(0xAB));
        QCOMPARE(Pairing::controllerProof(QStringLiteral("7KQ2MD4X9HFA"), fp).toHex(),
                 QByteArray("7e33fa7d7cc4ad247d3de612212ce58dfc611ca18f73ae1be3a6258ec0f15828"));
        QCOMPARE(Pairing::daemonProof(QStringLiteral("7KQ2MD4X9HFA"), fp).toHex(),
                 QByteArray("6a410e8d3b493955e1270026f6c889bf77491744ecf0c124efe77eb5306311cc"));
        QCOMPARE(Pairing::formatFingerprint(QByteArray::fromHex("ab01ff")), QStringLiteral("AB:01:FF"));
    }

    void profileStoreRoundTrip()
    {
        QTemporaryDir dir;
        QSettings settings(dir.filePath(QStringLiteral("t.ini")), QSettings::IniFormat);
        ProfileStore store(&settings);
        store.load();
        QVERIFY(store.isEmpty());
        QVERIFY(store.startupProfile() == nullptr);

        ConnectionProfile local = ConnectionProfile::makeLocal();
        ConnectionProfile remote;
        remote.id = ConnectionProfile::newId();
        remote.name = QStringLiteral("NAS");
        remote.kind = ConnectionProfile::Kind::Remote;
        remote.host = QStringLiteral("nas.lan");
        remote.port = 40000;
        remote.certPin = QByteArray(32, char(7));
        remote.controllerId = QStringLiteral("abc");
        remote.token = QStringLiteral("secret");
        store.upsert(local);
        store.upsert(remote);
        store.setDefaultId(local.id);
        store.setLastUsedId(remote.id);
        store.setLocalOffered(true);
        store.save();

        ProfileStore again(&settings);
        again.load();
        QCOMPARE(again.profiles().size(), 2);
        QVERIFY(again.hasLocal());
        QVERIFY(again.localOffered());
        const ConnectionProfile *r = again.find(remote.id);
        QVERIFY(r);
        QCOMPARE(r->host, remote.host);
        QCOMPARE(r->port, remote.port);
        QCOMPARE(r->certPin, remote.certPin);
        QCOMPARE(r->token, remote.token);
        QCOMPARE(r->target(), QStringLiteral("nas.lan:40000"));
        QCOMPARE(again.startupProfile()->id, remote.id);

        again.remove(remote.id);
        QCOMPARE(again.startupProfile()->id, local.id); // falls back to default
        QVERIFY(again.lastUsedId().isEmpty());
    }

    // Tokens go to the keychain, move there from the settings, and leave
    // it with their profile.
    void profileTokensInKeychain()
    {
        QTemporaryDir dir;
        QSettings settings(dir.filePath(QStringLiteral("t.ini")), QSettings::IniFormat);
        ConnectionProfile remote;
        remote.id = ConnectionProfile::newId();
        remote.name = QStringLiteral("NAS");
        remote.kind = ConnectionProfile::Kind::Remote;
        remote.host = QStringLiteral("nas.lan");
        remote.port = 40000;
        remote.certPin = QByteArray(32, char(7));
        remote.controllerId = QStringLiteral("abc");
        remote.token = QStringLiteral("secret");
        {
            // Saved before there was a keychain: in the settings.
            ProfileStore old(&settings);
            old.upsert(remote);
            old.save();
        }
        QVERIFY(settings.allKeys().join(u',').contains(QStringLiteral("token")));

        QHash<QString, QString> keychain;
        {
            ProfileStore store(&settings, std::make_unique<FakeSecrets>(&keychain));
            store.load();
            QCOMPARE(store.find(remote.id)->token, remote.token);
            store.save();
            store.save(); // unchanged: not written again
        }
        QCOMPARE(keychain.size(), 1);
        QCOMPARE(keychain.value(QStringLiteral("controller/") + remote.id), remote.token);
        settings.sync();
        QVERIFY(!settings.allKeys().join(u',').contains(QStringLiteral("token")));

        {
            ProfileStore store(&settings, std::make_unique<FakeSecrets>(&keychain));
            store.load();
            QCOMPARE(store.find(remote.id)->token, remote.token);
            // A keychain that lost the token keeps the profile (Pair Again
            // fixes it).
            keychain.clear();
            ProfileStore lost(&settings, std::make_unique<FakeSecrets>(&keychain));
            lost.load();
            QVERIFY(lost.find(remote.id));
            QVERIFY(lost.find(remote.id)->token.isEmpty());
            QCOMPARE(lost.tokenStatus(remote.id), Status::NotFound);
            QCOMPARE(store.tokenStatus(remote.id), Status::Found);
            keychain.insert(QStringLiteral("controller/") + remote.id, remote.token);
            store.remove(remote.id);
            store.save();
        }
        QVERIFY(keychain.isEmpty());
    }

    // A locked or refusing keychain leaves the profile without its token,
    // says so, and gives it once it's unlocked; meanwhile saving neither
    // drops the keychain's copy nor writes an empty one.
    void lockedKeychain()
    {
        QTemporaryDir dir;
        QSettings settings(dir.filePath(QStringLiteral("t.ini")), QSettings::IniFormat);
        const ConnectionProfile remote = makeRemote();
        QHash<QString, QString> keychain;
        bool locked = false;
        {
            ProfileStore store(&settings, std::make_unique<FakeSecrets>(&keychain, &locked));
            store.upsert(remote);
            store.save();
        }
        QCOMPARE(keychain.size(), 1);

        locked = true;
        ProfileStore store(&settings, std::make_unique<FakeSecrets>(&keychain, &locked));
        store.load();
        QVERIFY(store.find(remote.id));
        QVERIFY(store.find(remote.id)->token.isEmpty());
        QCOMPARE(store.tokenStatus(remote.id), Status::Unavailable);
        QVERIFY(!store.reloadToken(remote.id));
        QCOMPARE(store.tokenStatus(remote.id), Status::Unavailable);
        store.save();
        QCOMPARE(keychain.value(QStringLiteral("controller/") + remote.id), remote.token);
        QVERIFY(!settings.allKeys().join(u',').contains(QStringLiteral("token")));

        locked = false;
        QVERIFY(store.reloadToken(remote.id));
        QCOMPARE(store.find(remote.id)->token, remote.token);
        QCOMPARE(store.tokenStatus(remote.id), Status::Found);

        // Pairing again (a new token) clears it too.
        locked = true;
        store.load();
        QCOMPARE(store.tokenStatus(remote.id), Status::Unavailable);
        ConnectionProfile paired = remote;
        paired.token = QStringLiteral("new");
        store.upsert(paired);
        QCOMPARE(store.tokenStatus(remote.id), Status::Found);
    }

    // A remote profile without a token never logs in with an empty one
    // (the daemon would take it for a revoked pairing and count a failed
    // login): it doesn't even connect, and waits for the user.
    void noTokenNoLogin()
    {
        QTcpServer server;
        QVERIFY(server.listen(QHostAddress::LocalHost));
        ConnectionProfile p = makeRemote();
        p.host = QStringLiteral("127.0.0.1");
        p.port = server.serverPort();
        p.token.clear();

        DaemonClient c;
        QSignalSpy states(&c, &DaemonClient::stateChanged);
        c.setProfile(p);
        c.start();
        QCOMPARE(c.problem(), DaemonClient::Problem::NoToken);
        QCOMPARE(c.state(), DaemonClient::State::Disconnected);
        QVERIFY(!states.isEmpty()); // the page hears of it
        QCOMPARE(c.secondsUntilRetry(), 0);
        c.reconnectNow();
        QCOMPARE(c.problem(), DaemonClient::Problem::NoToken);
        QTest::qWait(300);
        QVERIFY(!server.hasPendingConnections());
    }

    // The real keychain, if this system has one.
    void systemKeychain()
    {
        std::unique_ptr<SecretStore> s = SecretStore::system();
        if (!s)
            QSKIP("no keychain here");
        const QString key = QStringLiteral("test/") + QUuid::createUuid().toString(QUuid::Id128);
        QCOMPARE(s->read(key).status, Status::NotFound);
        QVERIFY(s->write(key, QStringLiteral("Relvia test (safe to delete)"), QStringLiteral("t0ken")));
        QCOMPARE(s->read(key).status, Status::Found);
        QCOMPARE(s->read(key).value, QStringLiteral("t0ken"));
        QVERIFY(s->write(key, QStringLiteral("Relvia test (safe to delete)"), QStringLiteral("other")));
        QCOMPARE(s->read(key).value, QStringLiteral("other"));
        s->remove(key);
        QCOMPARE(s->read(key).status, Status::NotFound);
    }

    // End to end against a real daemon: pair over TLS, connect with the
    // resulting profile, detect a wrong pin, and lose access on revoke.
    void pairConnectRevoke()
    {
        if (DaemonProcess::executable().isEmpty())
            QSKIP("RELVIA_DAEMON not set; skipping real-daemon test");
        DaemonProcess daemon;
        QVERIFY(daemon.start({QStringLiteral("--remote-listen"), QStringLiteral("127.0.0.1:0")}));

        const auto status = daemon.call(QStringLiteral("remote.status"));
        QVERIFY(status);
        const QString address = status->toObject().value("address").toString();
        const quint16 port = quint16(address.section(u':', -1).toUInt());
        QVERIFY(port != 0);
        const auto codeReply = daemon.call(QStringLiteral("remote.createPairingCode"));
        QVERIFY(codeReply);
        const QString code = codeReply->toObject().value("code").toString();

        // A wrong code fails cleanly.
        {
            PairingSession bad;
            QSignalSpy failed(&bad, &PairingSession::failed);
            bad.start(QStringLiteral("127.0.0.1"), port, QStringLiteral("0000-0000-0000"), QStringLiteral("x"));
            QVERIFY(failed.wait(10000));
            QVERIFY(failed.first().first().toString().contains(QStringLiteral("wrong")));
        }

        PairingSession session;
        QSignalSpy ok(&session, &PairingSession::succeeded);
        QSignalSpy failed(&session, &PairingSession::failed);
        session.start(QStringLiteral("127.0.0.1"), port, code.toLower(), QStringLiteral("Test GUI"));
        QVERIFY2(ok.wait(15000), failed.isEmpty() ? "timeout" : qPrintable(failed.first().first().toString()));
        const ConnectionProfile profile = ok.first().first().value<ConnectionProfile>();
        QVERIFY(profile.isValid());
        QCOMPARE(Pairing::formatFingerprint(profile.certPin),
                 status->toObject().value("fingerprint").toString());

        // Connect with the paired profile.
        DaemonClient remote;
        remote.setProfile(profile);
        remote.start();
        QTRY_COMPARE_WITH_TIMEOUT(remote.state(), DaemonClient::State::Connected, 10000);
        QVERIFY(remote.status().isValid());

        // A profile whose pin doesn't match is refused, without retrying.
        {
            ConnectionProfile wrong = profile;
            wrong.certPin = QByteArray(32, char(1));
            DaemonClient c;
            c.setProfile(wrong);
            c.start();
            QTRY_COMPARE_WITH_TIMEOUT(c.problem(), DaemonClient::Problem::IdentityChanged, 10000);
            QCOMPARE(c.secondsUntilRetry(), 0);
        }

        // Revoke from the local side: the remote client is cut off and, on
        // reconnecting, told it's no longer authorized.
        QVERIFY(daemon.call(QStringLiteral("controllers.revoke"), QJsonObject{{"id", profile.controllerId}}));
        QTRY_COMPARE_WITH_TIMEOUT(remote.problem(), DaemonClient::Problem::NotAuthorized, 15000);
        QCOMPARE(remote.state(), DaemonClient::State::Disconnected);
    }
};


QTEST_GUILESS_MAIN(TestPairing)
#include "tst_pairing.moc"
