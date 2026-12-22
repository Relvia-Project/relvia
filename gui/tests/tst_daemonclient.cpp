// SPDX-License-Identifier: GPL-3.0-or-later
#include "FakeDaemon.h"
#include "client/DaemonClient.h"

#include <QFileInfo>
#include <QDeadlineTimer>
#include <QJsonArray>
#include <QScopeGuard>
#include <QSignalSpy>
#include <QTemporaryDir>
#include <QTest>
#include <QTimer>
#include <QUuid>

#include <functional>

#ifdef Q_OS_WIN
#include <qt_windows.h>

#include <sddl.h>

#include <string>
#endif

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
        // It was running already: not ours to stop.
        QVERIFY(!c.startedDaemon());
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

    static QString missingEndpoint()
    {
        return QStringLiteral("relvia-test-missing-") + QUuid::createUuid().toString(QUuid::Id128);
    }

    // With nothing listening on our endpoint, the Windows service's pipe
    // is used.
    void fallsBackToService()
    {
        FakeDaemon service;
        service.on("daemon.status", [](const QJsonValue &, bool &) {
            QJsonObject st = statusJson();
            st.insert("service", true);
            return st;
        });
        QVERIFY(service.listen());
        DaemonClient c;
        c.setProfile(ConnectionProfile::makeLocal(missingEndpoint()));
        c.setServiceEndpoint(service.name());
        c.setDaemonExecutable({});
        c.start();
        QTRY_COMPARE(c.state(), DaemonClient::State::Connected);
        QVERIFY(c.viaService());
        QVERIFY(c.status().service);

        // Our own daemon comes first when it runs.
        FakeDaemon own;
        own.on("daemon.status", [](const QJsonValue &, bool &) { return statusJson(); });
        QVERIFY(own.listen());
        c.setProfile(ConnectionProfile::makeLocal(own.name()));
        c.start();
        QTRY_COMPARE(c.state(), DaemonClient::State::Connected);
        QVERIFY(!c.viaService());
        QVERIFY(!c.status().service);
        QCOMPARE(service.callCount("daemon.status"), 1);
    }

    // While the service is installed, even stopped (it starts a little
    // after Windows does), no daemon of our own is launched: it would be a
    // second identity.
    void installedServiceBlocksLaunch()
    {
        for (const bool installed : {true, false}) {
            DaemonClient c;
            c.setProfile(ConnectionProfile::makeLocal(missingEndpoint()));
            c.setServiceEndpoint(missingEndpoint());
            c.setServiceInstalledCheck([installed] { return installed; });
            // Doesn't exist: an attempt to launch it fails, which shows.
            c.setDaemonExecutable(QStringLiteral("relviad-test-missing.exe"));
            c.start();
            QTRY_COMPARE(c.state(), DaemonClient::State::Disconnected);
            if (installed) {
                QVERIFY2(c.lastError().contains("service"_L1), qPrintable(c.lastError()));
                QCOMPARE(c.problem(), DaemonClient::Problem::None); // retries until it runs
                QVERIFY(c.secondsUntilRetry() > 0);
            } else {
                QVERIFY2(c.lastError().contains("Could not start"_L1), qPrintable(c.lastError()));
            }
        }
    }

#ifdef Q_OS_WIN
    // The service runs, but its group doesn't include us: say how to get
    // access, and don't keep retrying (membership changes need a new
    // sign-in).
    void serviceDenied()
    {
        const QString name = missingEndpoint();
        PSECURITY_DESCRIPTOR sd = nullptr;
        QVERIFY(ConvertStringSecurityDescriptorToSecurityDescriptorW(L"D:P(A;;GA;;;SY)", SDDL_REVISION_1,
                                                                     &sd, nullptr));
        SECURITY_ATTRIBUTES sa{sizeof(sa), sd, FALSE};
        const std::wstring path = (QStringLiteral("\\\\.\\pipe\\") + name).toStdWString();
        HANDLE pipe = CreateNamedPipeW(path.c_str(), PIPE_ACCESS_DUPLEX, PIPE_TYPE_BYTE, 1, 4096, 4096,
                                       0, &sa);
        LocalFree(sd);
        QVERIFY(pipe != INVALID_HANDLE_VALUE);

        DaemonClient c;
        c.setProfile(ConnectionProfile::makeLocal(missingEndpoint()));
        c.setServiceEndpoint(name);
        c.setServiceGroupCheck([] { return false; });
        c.setDaemonExecutable({});
        c.start();
        QTRY_COMPARE(c.problem(), DaemonClient::Problem::ServiceDenied);
        QCOMPARE(c.state(), DaemonClient::State::Disconnected);
        QVERIFY2(c.lastError().contains("Relvia Users"_L1), qPrintable(c.lastError()));
        QCOMPARE(c.secondsUntilRetry(), 0);

        // Added to the group since signing in (as right after installing):
        // only a new sign-in helps.
        c.setServiceGroupCheck([] { return true; });
        c.reconnectNow();
        QTRY_COMPARE(c.problem(), DaemonClient::Problem::ServiceSignIn);
        QVERIFY2(c.lastError().contains("sign-in"_L1), qPrintable(c.lastError()));
        QCOMPARE(c.secondsUntilRetry(), 0);
        CloseHandle(pipe);
    }
#endif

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
        QVERIFY(c.startedDaemon());

        // Another client finds it running: for that one, it was started
        // by someone else.
        DaemonClient other;
        other.setProfile(c.profile());
        other.setDaemonExecutable(exe);
        other.start();
        QTRY_COMPARE_WITH_TIMEOUT(other.state(), DaemonClient::State::Connected, 5000);
        QCOMPARE(other.status().pid, c.status().pid);
        QVERIFY(!other.startedDaemon());
        other.setDaemonExecutable({});
        other.disconnectFromDaemon();

        // A reconnect to the same process keeps it ours.
        c.disconnectFromDaemon();
        QVERIFY(!c.startedDaemon());
        c.start();
        QTRY_COMPARE_WITH_TIMEOUT(c.state(), DaemonClient::State::Connected, 5000);
        QVERIFY(c.startedDaemon());

        bool shutdown = false;
        c.rpc()->call(QStringLiteral("daemon.shutdown"), {}, nullptr, [&](const QJsonValue &) { shutdown = true; });
        QTRY_VERIFY(shutdown);
        QTRY_COMPARE_WITH_TIMEOUT(c.state(), DaemonClient::State::Disconnected, 5000);
        // Prevent the client from relaunching the daemon during teardown.
        c.setDaemonExecutable({});
    }

    // Switching away from a daemon we didn't start never stops it, even
    // when asked to stop one we started.
    void switchKeepsDaemonNotStarted()
    {
        FakeDaemon d;
        d.on("daemon.status", [](const QJsonValue &, bool &) { return statusJson(); });
        d.on("daemon.shutdown", [](const QJsonValue &, bool &) { return true; });
        QVERIFY(d.listen());
        DaemonClient c;
        c.setProfile(ConnectionProfile::makeLocal(d.name()));
        c.start();
        QTRY_COMPARE(c.state(), DaemonClient::State::Connected);

        c.setProfile(ConnectionProfile::makeLocal(QStringLiteral("relvia-test-missing-") + QUuid::createUuid().toString(QUuid::Id128)),
                     true);
        QTest::qWait(500);
        QCOMPARE(d.callCount("daemon.shutdown"), 0);
    }

    // Stopping the local daemon keeps it stopped: no retries and no
    // launch, which would undo the stop, until reconnectNow().
    void stopDaemonStaysStopped()
    {
        FakeDaemon d;
        d.on("daemon.status", [](const QJsonValue &, bool &) { return statusJson(); });
        d.on("daemon.shutdown", [&d](const QJsonValue &, bool &) {
            QTimer::singleShot(50, &d, [&d] {
                d.close();
                d.dropClients();
            });
            return true;
        });
        QVERIFY(d.listen());
        DaemonClient c;
        c.setProfile(ConnectionProfile::makeLocal(d.name()));
        // Doesn't exist: an attempt to launch it fails, which shows.
        c.setDaemonExecutable(QStringLiteral("relviad-test-missing.exe"));
        c.start();
        QTRY_COMPARE(c.state(), DaemonClient::State::Connected);
        QVERIFY(c.canStopDaemon());

        c.stopDaemon([](const QString &message) { QFAIL(qPrintable(message)); });
        QTRY_COMPARE(c.problem(), DaemonClient::Problem::Stopped);
        QCOMPARE(c.state(), DaemonClient::State::Disconnected);
        QCOMPARE(c.secondsUntilRetry(), 0);
        QTest::qWait(1500); // past the first automatic retry
        QCOMPARE(c.problem(), DaemonClient::Problem::Stopped);
        QCOMPARE(c.state(), DaemonClient::State::Disconnected);

        QVERIFY(d.listen()); // started again
        c.reconnectNow();
        QTRY_COMPARE(c.state(), DaemonClient::State::Connected);
        QCOMPARE(c.problem(), DaemonClient::Problem::None);
    }

    // The Windows service isn't ours to stop, and a refusal is reported
    // without leaving the client waiting for a stop.
    void stopDaemonRefused()
    {
        bool service = true;
        FakeDaemon d;
        d.on("daemon.status", [&](const QJsonValue &, bool &) {
            QJsonObject st = statusJson();
            st.insert("service", service);
            return st;
        });
        d.on("daemon.shutdown", [](const QJsonValue &, bool &) {
            return QJsonObject{{"__error", QJsonObject{{"code", -32600}, {"message", "no"}}}};
        });
        QVERIFY(d.listen());
        DaemonClient c;
        c.setProfile(ConnectionProfile::makeLocal(d.name()));
        c.setDaemonExecutable({});
        c.start();
        QTRY_COMPARE(c.state(), DaemonClient::State::Connected);
        QVERIFY(!c.canStopDaemon());
        c.stopDaemon();
        QTest::qWait(200);
        QCOMPARE(d.callCount("daemon.shutdown"), 0);

        service = false;
        c.reconnectNow();
        QTRY_COMPARE(c.state(), DaemonClient::State::Connected);
        QVERIFY(c.canStopDaemon());
        QString refused;
        c.stopDaemon([&](const QString &message) { refused = message; });
        QTRY_COMPARE(refused, QStringLiteral("no"));
        // A daemon that goes away later is an ordinary lost connection.
        d.dropClients();
        QTRY_COMPARE(c.state(), DaemonClient::State::Disconnected);
        QCOMPARE(c.problem(), DaemonClient::Problem::None);
        QVERIFY(c.secondsUntilRetry() > 0);
    }

    // A restarting daemon listens on nothing for a moment: the client
    // reconnects when it's back, and doesn't launch another one meanwhile.
    void restartDaemonReconnects()
    {
        bool hasRestart = false;
        FakeDaemon d;
        d.on("daemon.status", [&](const QJsonValue &, bool &) {
            QJsonObject st = statusJson();
            if (hasRestart)
                st.insert("features", QJsonArray{"daemon.restart"});
            return st;
        });
        d.on("daemon.restart", [&d](const QJsonValue &, bool &) {
            QTimer::singleShot(50, &d, [&d] {
                d.close();
                d.dropClients();
            });
            return true;
        });
        QVERIFY(d.listen());
        DaemonClient c;
        c.setProfile(ConnectionProfile::makeLocal(d.name()));
        // Doesn't exist: an attempt to launch it fails, which shows.
        c.setDaemonExecutable(QStringLiteral("relviad-test-missing.exe"));
        c.start();
        QTRY_COMPARE(c.state(), DaemonClient::State::Connected);
        QVERIFY(!c.canRestartDaemon()); // an older daemon
        c.restartDaemon();
        QTest::qWait(200);
        QCOMPARE(d.callCount("daemon.restart"), 0);

        hasRestart = true;
        c.reconnectNow();
        QTRY_COMPARE(c.state(), DaemonClient::State::Connected);
        QVERIFY(c.canRestartDaemon());
        c.restartDaemon([](const QString &message) { QFAIL(qPrintable(message)); });
        QTRY_COMPARE(c.state(), DaemonClient::State::Disconnected);
        QCOMPARE(c.problem(), DaemonClient::Problem::None);
        QTest::qWait(1500); // past the first retry, which finds nothing listening
        QVERIFY2(!c.lastError().contains("Could not start"_L1), qPrintable(c.lastError()));
        QCOMPARE(c.problem(), DaemonClient::Problem::None);

        QVERIFY(d.listen()); // back
        QTRY_COMPARE_WITH_TIMEOUT(c.state(), DaemonClient::State::Connected, 10000);
    }

    // End-to-end: the real daemon restarts in its own process, so it stays
    // the one we launched (and quitting still stops it).
    void restartsRealDaemon()
    {
        const QString exe = realDaemon();
        if (exe.isEmpty())
            QSKIP("RELVIA_DAEMON not set; skipping real-daemon test");
        QTemporaryDir home;
        QVERIFY(home.isValid());
        DaemonClient c;
        launchReal(c, exe, home);
        const auto cleanup = stopAtEnd(c);
        QTRY_COMPARE_WITH_TIMEOUT(c.state(), DaemonClient::State::Connected, 20000);
        QVERIFY(c.canRestartDaemon());
        const DaemonStatus before = c.status();

        QSignalSpy states(&c, &DaemonClient::stateChanged);
        c.restartDaemon([](const QString &message) { QFAIL(qPrintable(message)); });
        // (startedAt has whole seconds: a quick restart may not change it.)
        QTRY_VERIFY_WITH_TIMEOUT(c.state() == DaemonClient::State::Connected && states.size() >= 2, 20000);
        QCOMPARE(states.first().first().value<DaemonClient::State>(), DaemonClient::State::Disconnected);
        QCOMPARE(c.status().pid, before.pid);
        QVERIFY(c.startedDaemon());
        for (const QList<QVariant> &s : states)
            QVERIFY(s.first().value<DaemonClient::State>() != DaemonClient::State::StartingDaemon);

        const QString endpoint = c.profile().target();
        c.setDaemonExecutable({});
        c.stopDaemon();
        QTRY_COMPARE_WITH_TIMEOUT(c.problem(), DaemonClient::Problem::Stopped, 5000);
        QTRY_VERIFY_WITH_TIMEOUT(!listening(endpoint), 10000);
    }

    // Switching to another daemon stops the one we launched, as quitting
    // does, so it isn't left running in the background.
    void switchStopsStartedDaemon()
    {
        const QString exe = realDaemon();
        if (exe.isEmpty())
            QSKIP("RELVIA_DAEMON not set; skipping real-daemon test");
        QTemporaryDir home;
        QVERIFY(home.isValid());
        DaemonClient c;
        launchReal(c, exe, home);
        const auto cleanup = stopAtEnd(c);
        QTRY_COMPARE_WITH_TIMEOUT(c.state(), DaemonClient::State::Connected, 20000);
        QVERIFY(c.startedDaemon());
        const QString endpoint = c.profile().target();

        c.setDaemonExecutable({}); // nothing to launch for the new profile
        c.setProfile(ConnectionProfile::makeLocal(QStringLiteral("relvia-test-missing-") + QUuid::createUuid().toString(QUuid::Id128)),
                     true);
        QTRY_VERIFY_WITH_TIMEOUT(!listening(endpoint), 10000);
    }

    // Without being asked to, or when "switching" to the same endpoint, the
    // daemon keeps running.
    void switchCanKeepStartedDaemon()
    {
        const QString exe = realDaemon();
        if (exe.isEmpty())
            QSKIP("RELVIA_DAEMON not set; skipping real-daemon test");
        QTemporaryDir home;
        QVERIFY(home.isValid());
        DaemonClient c;
        launchReal(c, exe, home);
        const auto cleanup = stopAtEnd(c);
        QTRY_COMPARE_WITH_TIMEOUT(c.state(), DaemonClient::State::Connected, 20000);
        const ConnectionProfile local = c.profile();
        c.setDaemonExecutable({});

        c.setProfile(local, true);
        QTest::qWait(1000);
        QVERIFY(listening(local.target()));

        c.start();
        QTRY_COMPARE_WITH_TIMEOUT(c.state(), DaemonClient::State::Connected, 5000);
        // The reconnect counts as ours again only while the client
        // remembers the launch: setProfile() forgets it.
        QVERIFY(!c.startedDaemon());
        c.setProfile(ConnectionProfile::makeLocal(QStringLiteral("relvia-test-missing-") + QUuid::createUuid().toString(QUuid::Id128)));
        QTest::qWait(1000);
        QVERIFY(listening(local.target()));

        DaemonClient stopper;
        stopper.setProfile(local);
        stopper.start();
        QTRY_COMPARE_WITH_TIMEOUT(stopper.state(), DaemonClient::State::Connected, 5000);
        bool shutdown = false;
        stopper.rpc()->call(QStringLiteral("daemon.shutdown"), {}, nullptr, [&](const QJsonValue &) { shutdown = true; });
        QTRY_VERIFY(shutdown);
        QTRY_VERIFY_WITH_TIMEOUT(!listening(local.target()), 10000);
    }

private:
    static QString realDaemon()
    {
        const QString exe = qEnvironmentVariable("RELVIA_DAEMON");
        return !exe.isEmpty() && QFileInfo(exe).isExecutable() ? exe : QString();
    }

    // Sets c up to launch the real daemon in home, and starts it.
    static void launchReal(DaemonClient &c, const QString &exe, const QTemporaryDir &home)
    {
#ifdef Q_OS_WIN
        Q_UNUSED(home);
        c.setProfile(ConnectionProfile::makeLocal(QStringLiteral("relvia-test-") + QUuid::createUuid().toString(QUuid::Id128)));
#else
        c.setProfile(ConnectionProfile::makeLocal(home.filePath(QStringLiteral("d.sock"))));
#endif
        c.setDaemonExecutable(exe);
        // Loopback peer port, as in launchesRealDaemon.
        c.setDaemonArguments({QStringLiteral("--home"), home.path(), QStringLiteral("--peer-listen"),
                              QStringLiteral("127.0.0.1:0")});
        c.start();
    }

    // Stops the daemon c launched when the test ends, even when it fails:
    // a daemon left running keeps ctest waiting on its output pipe.
    using Cleanup = QScopeGuard<std::function<void()>>;
    static Cleanup stopAtEnd(DaemonClient &c)
    {
        return Cleanup([&c, endpoint = c.profile().target()] {
            c.setDaemonExecutable({}); // no relaunch
            c.disconnectFromDaemon();
            if (!listening(endpoint))
                return;
            JsonRpcConnection conn;
            bool done = false;
            QObject::connect(&conn, &JsonRpcConnection::connected, &conn, [&] {
                conn.call(
                    QStringLiteral("daemon.shutdown"), {}, &conn, [&](const QJsonValue &) { done = true; },
                    [&](const RpcError &) { done = true; });
            });
            QObject::connect(&conn, &JsonRpcConnection::errorOccurred, &conn, [&] { done = true; });
            conn.connectLocal(endpoint);
            const QDeadlineTimer deadline(10000);
            while (!done && !deadline.hasExpired())
                QTest::qWait(20);
            while (listening(endpoint) && !deadline.hasExpired())
                QTest::qWait(100);
        });
    }

    static bool listening(const QString &endpoint)
    {
        QLocalSocket s;
        s.connectToServer(endpoint);
        const bool ok = s.waitForConnected(1000);
        s.abort();
        return ok;
    }
};

QTEST_GUILESS_MAIN(TestDaemonClient)
#include "tst_daemonclient.moc"
