// SPDX-License-Identifier: GPL-3.0-or-later
#include "FakeDaemon.h"
#include "client/DaemonClient.h"

#include <QFileInfo>
#include <QJsonArray>
#include <QSignalSpy>
#include <QTemporaryDir>
#include <QTest>
#include <QUuid>

using namespace Qt::StringLiterals;

class TestDaemonClient : public QObject
{
    Q_OBJECT

private:
    static QJsonObject statusJson()
    {
        return {{"version", "9.9.9"}, {"apiVersion", 1},       {"os", "linux"},
                {"arch", "arm64"},    {"hostname", "nas"},     {"pid", 1234},
                {"startedAt", "2026-12-17T10:00:00Z"},         {"uptimeSeconds", 5},
                {"dataDir", "/config"}, {"pathSeparator", "/"}};
    }

private Q_SLOTS:
    void connectsAndReadsStatus()
    {
        FakeDaemon d;
        d.on("daemon.status", [](const QJsonValue &, bool &) { return statusJson(); });
        QVERIFY(d.listen());

        DaemonClient c;
        c.setProfile(ConnectionProfile::makeLocal(d.name()));
        c.start();
        QTRY_COMPARE(c.state(), DaemonClient::State::Connected);
        QCOMPARE(c.status().version, QStringLiteral("9.9.9"));
        QCOMPARE(c.status().hostname, QStringLiteral("nas"));
        QCOMPARE(c.status().startedAt, QDateTime(QDate(2026, 12, 17), QTime(10, 0), QTimeZone::UTC));
        QVERIFY(c.status().features.isEmpty()); // not reported: none
    }

    void readsFeatures()
    {
        FakeDaemon d;
        d.on("daemon.status", [](const QJsonValue &, bool &) {
            QJsonObject st = statusJson();
            st.insert("features", QJsonArray{"newThing"});
            return st;
        });
        QVERIFY(d.listen());
        DaemonClient c;
        c.setProfile(ConnectionProfile::makeLocal(d.name()));
        c.start();
        QTRY_COMPARE(c.state(), DaemonClient::State::Connected);
        QVERIFY(c.status().has("newThing"_L1));
        QVERIFY(!c.status().has("otherThing"_L1));
    }

    // A daemon whose API version we don't support (a breaking change
    // between us) is never treated as connected, so no page calls into it.
    // It's checked again now and then: updating it fixes things.
    void incompatibleVersionRefused()
    {
        int api = DaemonStatus::MaxApiVersion + 1;
        FakeDaemon d;
        d.on("daemon.status", [&](const QJsonValue &, bool &) {
            QJsonObject st = statusJson();
            st.insert("apiVersion", api);
            return st;
        });
        QVERIFY(d.listen());
        DaemonClient c;
        QSignalSpy states(&c, &DaemonClient::stateChanged);
        c.setProfile(ConnectionProfile::makeLocal(d.name()));
        c.start();
        QTRY_COMPARE(c.problem(), DaemonClient::Problem::IncompatibleVersion);
        QCOMPARE(c.state(), DaemonClient::State::Disconnected);
        QVERIFY2(c.lastError().contains("9.9.9"_L1) && c.lastError().contains("newer"_L1),
                 qPrintable(c.lastError()));
        QVERIFY(!c.status().isValid());
        QVERIFY(c.secondsUntilRetry() > 0);
        for (const QList<QVariant> &s : states)
            QVERIFY(s.first().value<DaemonClient::State>() != DaemonClient::State::Connected);

        api = DaemonStatus::MaxApiVersion; // the daemon was updated
        QTRY_COMPARE_WITH_TIMEOUT(c.state(), DaemonClient::State::Connected, 5000);
        QCOMPARE(c.problem(), DaemonClient::Problem::None);
    }

    void reconnectsAfterDrop()
    {
        FakeDaemon d;
        d.on("daemon.status", [](const QJsonValue &, bool &) { return statusJson(); });
        QVERIFY(d.listen());

        DaemonClient c;
        c.setProfile(ConnectionProfile::makeLocal(d.name()));
        c.start();
        QTRY_COMPARE(c.state(), DaemonClient::State::Connected);

        d.dropClients();
        QTRY_COMPARE(c.state(), DaemonClient::State::Disconnected);
        QVERIFY(!c.lastError().isEmpty());
        QVERIFY(!c.status().isValid());
        // First automatic retry is after ~1 s.
        QTRY_COMPARE_WITH_TIMEOUT(c.state(), DaemonClient::State::Connected, 5000);
        QCOMPARE(d.callCount("daemon.status"), 2);
    }

    void noDaemonNoLaunch()
    {
        DaemonClient c;
        c.setProfile(ConnectionProfile::makeLocal(QStringLiteral("relvia-test-missing-") + QUuid::createUuid().toString(QUuid::Id128)));
        c.setDaemonExecutable({});
        c.start();
        QTRY_COMPARE(c.state(), DaemonClient::State::Disconnected);
        QVERIFY(c.lastError().contains(QStringLiteral("not running")));
        QVERIFY(c.secondsUntilRetry() > 0);
    }

    void invalidStatusIsRejected()
    {
        FakeDaemon d;
        d.on("daemon.status", [](const QJsonValue &, bool &) { return QJsonObject{{"version", "x"}}; });
        QVERIFY(d.listen());
        DaemonClient c;
        c.setProfile(ConnectionProfile::makeLocal(d.name()));
        c.start();
        QTRY_COMPARE(c.state(), DaemonClient::State::Disconnected);
        QVERIFY(c.lastError().contains(QStringLiteral("invalid")));
    }

    // End-to-end with the real daemon: set RELVIA_DAEMON to the relviad
    // binary (CI does). The GUI launches it, connects and shuts it down.
    void launchesRealDaemon()
    {
        const QString exe = qEnvironmentVariable("RELVIA_DAEMON");
        if (exe.isEmpty() || !QFileInfo(exe).isExecutable())
            QSKIP("RELVIA_DAEMON not set; skipping real-daemon test");

        QTemporaryDir home;
        QVERIFY(home.isValid());
        DaemonClient c;
#ifdef Q_OS_WIN
        c.setProfile(ConnectionProfile::makeLocal(QStringLiteral("relvia-test-") + QUuid::createUuid().toString(QUuid::Id128)));
#else
        c.setProfile(ConnectionProfile::makeLocal(home.filePath(QStringLiteral("d.sock"))));
#endif
        c.setDaemonExecutable(exe);
        // Loopback peer port: tests must not bind the real one (47530), map it
        // on the router or send LAN beacons.
        c.setDaemonArguments({QStringLiteral("--home"), home.path(), QStringLiteral("--peer-listen"),
                              QStringLiteral("127.0.0.1:0")});
        c.start();
        QTRY_COMPARE_WITH_TIMEOUT(c.state(), DaemonClient::State::Connected, 20000);
        QVERIFY(c.status().isValid());
        QCOMPARE(QFileInfo(c.status().dataDir).canonicalFilePath(), QFileInfo(home.path()).canonicalFilePath());

        bool shutdown = false;
        c.rpc()->call(QStringLiteral("daemon.shutdown"), {}, nullptr, [&](const QJsonValue &) { shutdown = true; });
        QTRY_VERIFY(shutdown);
        QTRY_COMPARE_WITH_TIMEOUT(c.state(), DaemonClient::State::Disconnected, 5000);
        // Prevent the client from relaunching the daemon during teardown.
        c.setDaemonExecutable({});
    }
};

QTEST_GUILESS_MAIN(TestDaemonClient)
#include "tst_daemonclient.moc"
