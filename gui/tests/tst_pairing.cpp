// SPDX-License-Identifier: GPL-3.0-or-later
#include "DaemonProcess.h"
#include "client/ConnectionProfile.h"
#include "client/Pairing.h"

#include <QSettings>
#include <QSignalSpy>
#include <QTemporaryDir>
#include <QTest>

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
