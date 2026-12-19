// SPDX-License-Identifier: GPL-3.0-or-later
#include "DaemonProcess.h"
#include "FakeDaemon.h"
#include "client/DaemonClient.h"
#include "client/Updates.h"

#include <QJsonArray>
#include <QJsonObject>
#include <QSignalSpy>
#include <QTcpServer>
#include <QTcpSocket>
#include <QTest>

using namespace Qt::StringLiterals;

namespace {

QJsonObject statusJson(bool withUpdate)
{
    QJsonObject o{{"version", "1.3.2"}, {"apiVersion", 1},   {"pid", 1},
                  {"hostname", "nas"},  {"os", "linux"},     {"arch", "amd64"},
                  {"startedAt", "2026-12-17T10:00:00Z"},     {"uptimeSeconds", 5},
                  {"dataDir", "/config"}, {"pathSeparator", "/"}};
    if (withUpdate)
        o["features"] = QJsonArray{"update"};
    return o;
}

QJsonObject updateJson(bool check, const QString &latest, bool available)
{
    return QJsonObject{{"check", check},
                       {"manifestUrl", "https://relvia.drakai.xyz/update/v1.json"},
                       {"current", "1.3.2"},
                       {"packaging", "docker"},
                       {"latest", latest},
                       {"url", "https://relvia.drakai.xyz/releases/" + latest},
                       {"security", false},
                       {"available", available},
                       {"checkedAt", "2027-02-02T10:00:00Z"}};
}

// Serves body to every HTTP request, like the project's manifest.
class ManifestServer : public QTcpServer
{
public:
    explicit ManifestServer(const QByteArray &body)
        : m_body(body)
    {
        connect(this, &QTcpServer::newConnection, this, [this] {
            while (QTcpSocket *s = nextPendingConnection()) {
                connect(s, &QTcpSocket::readyRead, s, [this, s] {
                    if (!s->readAll().contains("\r\n\r\n"))
                        return; // the request's headers end in one read here
                    ++hits;
                    s->write("HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nConnection: close\r\n"
                             "Content-Length: "
                             + QByteArray::number(m_body.size()) + "\r\n\r\n" + m_body);
                    s->disconnectFromHost();
                });
                connect(s, &QTcpSocket::disconnected, s, &QObject::deleteLater);
            }
        });
    }
    int hits = 0;

private:
    QByteArray m_body;
};

} // namespace

class TestUpdates : public QObject
{
    Q_OBJECT

private Q_SLOTS:
    void releaseVersions()
    {
        QVERIFY(ReleaseVersion::isRelease(u"1.2.3"_s));
        QVERIFY(ReleaseVersion::isRelease(u"0.0.0"_s));
        for (const char *v : {"0.0.0-dev", "v1.2.3", "1.2", "1.2.3.4", "01.2.3", "1..3", "", "1.2.x",
                              "1000001.0.0"})
            QVERIFY2(!ReleaseVersion::isRelease(QString::fromLatin1(v)), v);
        QVERIFY(ReleaseVersion::isNewer(u"1.2.4"_s, u"1.2.3"_s));
        QVERIFY(ReleaseVersion::isNewer(u"1.10.0"_s, u"1.9.9"_s)); // numbers, not text
        QVERIFY(ReleaseVersion::isNewer(u"2.0.0"_s, u"1.99.99"_s));
        QVERIFY(!ReleaseVersion::isNewer(u"1.2.3"_s, u"1.2.3"_s));
        QVERIFY(!ReleaseVersion::isNewer(u"1.2.2"_s, u"1.2.3"_s));
        QVERIFY(!ReleaseVersion::isNewer(u"1.2.4"_s, u"0.0.0-dev"_s));
        QVERIFY(!ReleaseVersion::isNewer(u"1.2.4"_s, QString()));
    }

    void parseStatus()
    {
        QJsonObject o = updateJson(true, u"1.4.0"_s, true);
        o["released"] = "2027-02-01";
        o["security"] = true;
        o["error"] = "couldn't reach relvia.drakai.xyz: timeout";
        o["errorAt"] = "2027-02-03T10:00:00Z";
        o["nextCheck"] = "2027-02-03T11:00:00Z";
        const UpdateStatus s = UpdateStatus::fromJson(o);
        QVERIFY(s.check);
        QVERIFY(s.available);
        QVERIFY(s.security);
        QCOMPARE(s.latest, u"1.4.0"_s);
        QCOMPARE(s.current, u"1.3.2"_s);
        QCOMPARE(s.packaging, u"docker"_s);
        QCOMPARE(s.released, u"2027-02-01"_s);
        QCOMPARE(s.checkedAt, QDateTime(QDate(2027, 2, 2), QTime(10, 0), QTimeZone::UTC));
        QCOMPARE(s.errorAt, QDateTime(QDate(2027, 2, 3), QTime(10, 0), QTimeZone::UTC));
        QVERIFY(s.nextCheck.isValid());
        QVERIFY(!s.error.isEmpty());

        const UpdateStatus empty = UpdateStatus::fromJson(QJsonObject{{"current", "1.3.2"}});
        QVERIFY(!empty.check);
        QVERIFY(empty.latest.isEmpty());
        QVERIFY(!empty.checkedAt.isValid());
    }

    void notices()
    {
        UpdateStatus st = UpdateStatus::fromJson(updateJson(true, u"1.4.0"_s, true));

        // Nothing newer than the app or the daemon.
        UpdateStatus same = st;
        same.available = false;
        QVERIFY(!UpdateNotice::from(same, u"1.4.0"_s, true, u"This Computer"_s).show);
        // No check yet.
        QVERIFY(!UpdateNotice::from(UpdateStatus{}, u"1.0.0"_s, true, u"x"_s).show);
        // A dev build of the app, daemon up to date: nothing.
        QVERIFY(!UpdateNotice::from(same, u"0.0.0-dev"_s, true, u"x"_s).show);

        // Local daemon and app both old: one sentence, with how to update.
        st.packaging = u"windows"_s;
        UpdateNotice n = UpdateNotice::from(st, u"1.3.2"_s, true, u"This Computer"_s);
        QVERIFY(n.show);
        QCOMPARE(n.latest, u"1.4.0"_s);
        QCOMPARE(n.url, u"https://relvia.drakai.xyz/releases/1.4.0"_s);
        QCOMPARE(n.text, u"Relvia 1.4.0 is available. Download and run the new installer."_s);

        // Only the app is old (a GUI-only install, the NAS is current).
        n = UpdateNotice::from(same, u"1.3.2"_s, false, u"NAS"_s);
        QVERIFY(n.show);
        QCOMPARE(n.text, u"Relvia 1.4.0 is available."_s);

        // Only the remote daemon is old: it says which, and how.
        st.packaging = u"docker"_s;
        n = UpdateNotice::from(st, u"1.4.0"_s, false, u"NAS"_s);
        QVERIFY(n.show);
        QVERIFY2(n.text.startsWith(u"The daemon on “NAS” runs Relvia 1.3.2; 1.4.0 is available."_s),
                 qPrintable(n.text));
        QVERIFY2(n.text.contains(u"docker compose pull"_s), qPrintable(n.text));
        QVERIFY(!n.text.contains(u"Relvia 1.4.0 is available"_s));

        // Both old, remote daemon: both sentences.
        n = UpdateNotice::from(st, u"1.3.0"_s, false, u"NAS"_s);
        QVERIFY(n.text.startsWith(u"Relvia 1.4.0 is available."_s));
        QVERIFY(n.text.contains(u"The daemon on “NAS”"_s));

        // A security release says so.
        st.security = true;
        n = UpdateNotice::from(st, u"1.3.2"_s, true, u"This Computer"_s);
        QVERIFY(n.security);
        QVERIFY2(n.text.contains(u"security"_s), qPrintable(n.text));
        n = UpdateNotice::from(st, u"1.4.0"_s, false, u"NAS"_s);
        QVERIFY2(n.text.contains(u"security"_s), qPrintable(n.text));
    }

    // The service against a fake daemon: loads the status, follows
    // update.changed, and changes the setting.
    void serviceFollowsDaemon()
    {
        FakeDaemon d;
        bool check = false;
        d.on("daemon.status", [](const QJsonValue &, bool &) { return statusJson(true); });
        d.on("daemon.subscribe", [](const QJsonValue &, bool &) { return QJsonValue(true); });
        d.on("update.status", [&](const QJsonValue &, bool &) { return updateJson(check, {}, false); });
        d.on("update.setSettings", [&](const QJsonValue &p, bool &) {
            check = p.toObject().value("check").toBool();
            return updateJson(check, {}, false);
        });
        d.on("update.checkNow", [&](const QJsonValue &, bool &) { return updateJson(check, u"1.4.0"_s, true); });
        QVERIFY(d.listen());

        DaemonClient c;
        c.setProfile(ConnectionProfile::makeLocal(d.name()));
        UpdateService s(&c);
        c.start();
        QTRY_VERIFY(s.isLoaded());
        QVERIFY(s.isSupported());
        QVERIFY(!s.status().check);
        QCOMPARE(d.callCount("daemon.subscribe"), 1);

        bool done = false;
        s.setCheck(true, this, [&](const RpcError *e) {
            QVERIFY(!e);
            done = true;
        });
        QTRY_VERIFY(done);
        QVERIFY(s.status().check);

        done = false;
        s.checkNow(this, [&](const RpcError *e) {
            QVERIFY(!e);
            done = true;
        });
        QTRY_VERIFY(done);
        QCOMPARE(s.status().latest, u"1.4.0"_s);
        QVERIFY(s.status().available);

        QSignalSpy changed(&s, &UpdateService::changed);
        QJsonObject ev = updateJson(true, u"1.5.0"_s, true);
        ev["security"] = true;
        d.notifyAll("update.changed", ev);
        QTRY_COMPARE(s.status().latest, u"1.5.0"_s);
        QVERIFY(s.status().security);
        QVERIFY(changed.count() >= 1);

        // Disconnected: nothing known.
        c.disconnectFromDaemon();
        QTRY_VERIFY(!s.isSupported());
        QVERIFY(s.status().latest.isEmpty());
    }

    // A daemon without the feature is never asked.
    void olderDaemon()
    {
        FakeDaemon d;
        d.on("daemon.status", [](const QJsonValue &, bool &) { return statusJson(false); });
        QVERIFY(d.listen());
        DaemonClient c;
        c.setProfile(ConnectionProfile::makeLocal(d.name()));
        UpdateService s(&c);
        c.start();
        QTRY_COMPARE(c.state(), DaemonClient::State::Connected);
        QVERIFY(!s.isSupported());
        bool failed = false;
        s.setCheck(true, this, [&](const RpcError *e) { failed = e != nullptr; });
        QVERIFY(failed);
        QTest::qWait(50);
        QCOMPARE(d.callCount("update.status"), 0);
        QCOMPARE(d.callCount("update.setSettings"), 0);
    }

    // Against a real daemon reading a local manifest.
    void endToEnd()
    {
        if (DaemonProcess::executable().isEmpty())
            QSKIP("set RELVIA_DAEMON to a relviad binary to run this test");
        ManifestServer manifest(R"({"version":"1.4.0","url":"/releases/1.4.0"})");
        QVERIFY(manifest.listen(QHostAddress::LocalHost));
        const QString url = u"http://127.0.0.1:%1/update/v1.json"_s.arg(manifest.serverPort());
        qputenv("RELVIA_UPDATE_URL", url.toUtf8());

        DaemonProcess daemon;
        QVERIFY(daemon.start());
        qunsetenv("RELVIA_UPDATE_URL");
        UpdateService s(daemon.local.get());
        QTRY_VERIFY(s.isLoaded());
        QVERIFY(!s.status().check); // off until turned on
        QCOMPARE(s.status().manifestUrl, url);

        bool done = false;
        s.checkNow(this, [&](const RpcError *e) {
            QVERIFY2(!e, e ? qPrintable(e->message) : "");
            done = true;
        });
        QTRY_VERIFY_WITH_TIMEOUT(done, 15000);
        QCOMPARE(manifest.hits, 1);
        QCOMPARE(s.status().latest, u"1.4.0"_s);
        QCOMPARE(s.status().url, url.left(url.indexOf(u"/update")) + u"/releases/1.4.0"_s);
        QVERIFY(s.status().checkedAt.isValid());
        QVERIFY(!s.status().available); // a dev build never reports one

        done = false;
        s.setCheck(true, this, [&](const RpcError *e) {
            QVERIFY(!e);
            done = true;
        });
        QTRY_VERIFY(done);
        QVERIFY(s.status().check);
        QVERIFY(s.status().nextCheck.isValid());
    }
};

QTEST_GUILESS_MAIN(TestUpdates)
#include "tst_updates.moc"
