// SPDX-License-Identifier: GPL-3.0-or-later
#include "FakeDaemon.h"
#include "client/DaemonClient.h"
#include "views/StatisticsDialog.h"

#include <QJsonArray>
#include <QLabel>
#include <QLocale>
#include <QSignalSpy>
#include <QTest>

using namespace Qt::StringLiterals;

class TestStatisticsDialog : public QObject
{
    Q_OBJECT

private Q_SLOTS:
    void initTestCase() { QLocale::setDefault(QLocale::c()); }
    void showsTotals();
    void networkSizeOncePerOpening();
    void networkSizeFails();
    void onlyCopies();
    void olderDaemon();
};

static void connectTo(FakeDaemon &daemon, DaemonClient &client, const QJsonArray &features)
{
    daemon.on(u"daemon.status"_s, [features](const QJsonValue &, bool &) {
        return QJsonObject{{"version", "test"}, {"apiVersion", 1}, {"features", features}};
    });
    QVERIFY(daemon.listen());
    client.setProfile(ConnectionProfile::makeLocal(daemon.name()));
    client.start();
    QTRY_COMPARE(client.state(), DaemonClient::State::Connected);
}

static QString text(const StatisticsDialog &d, const char *name)
{
    const auto *l = d.findChild<QLabel *>(QLatin1StringView(name));
    return l ? l->text() : u"(no label)"_s;
}

void TestStatisticsDialog::showsTotals()
{
    FakeDaemon daemon;
    qint64 sent = 3LL << 40;
    daemon.on(u"stats.get"_s, [&sent](const QJsonValue &, bool &) {
        return QJsonObject{{"since", "2026-12-23T12:00:00Z"}, {"sentBytes", sent},
                           {"receivedBytes", 1536}, {"relayedBytes", 0},
                           {"peakSentPerSec", 5 << 20}, {"peakReceivedPerSec", 0}};
    });
    DaemonClient client;
    connectTo(daemon, client, {u"stats"_s});
    if (QTest::currentTestFailed())
        return;
    QVERIFY(StatisticsDialog::isSupported(&client));
    StatisticsDialog dlg(&client);
    QTRY_COMPARE(text(dlg, "sent"), u"3.00 TiB"_s);
    QCOMPARE(text(dlg, "received"), u"1.50 KiB"_s);
    // This daemon can't tell the network size.
    QVERIFY(dlg.findChild<QLabel *>("network"_L1)->isHidden());
    QVERIFY(dlg.findChild<QLabel *>("files"_L1)->isHidden());
    QCOMPARE(daemon.callCount(u"stats.network"_s), 0);
    QVERIFY(dlg.findChild<QLabel *>("onlyCopies"_L1)->isHidden());
    QVERIFY(dlg.findChild<QLabel *>("showOnlyCopies"_L1)->isHidden());
    QCOMPARE(text(dlg, "relayed"), u"0 bytes"_s);
    QCOMPARE(text(dlg, "peakSent"), u"5.0 MiB/s"_s);
    QCOMPARE(text(dlg, "peakReceived"), u"–"_s); // nothing measured yet
    QVERIFY(text(dlg, "note").contains(u"2026"_s));

    // It follows the daemon while open, and doesn't keep stale numbers
    // once disconnected.
    sent = 4LL << 40;
    QTRY_COMPARE(text(dlg, "sent"), u"4.00 TiB"_s);
    client.disconnectFromDaemon();
    QTRY_COMPARE(text(dlg, "sent"), u"–"_s);
}

// The network size is slow to calculate: it's asked for when the dialog
// opens, not on every refresh.
void TestStatisticsDialog::networkSizeOncePerOpening()
{
    FakeDaemon daemon;
    daemon.on(u"stats.get"_s, [](const QJsonValue &, bool &) { return QJsonObject{}; });
    daemon.on(u"stats.network"_s, [](const QJsonValue &, bool &) {
        return QJsonObject{{"files", 486753}, {"bytes", 3LL << 40}};
    });
    DaemonClient client;
    connectTo(daemon, client, {u"stats"_s, u"stats.network"_s});
    if (QTest::currentTestFailed())
        return;
    {
        StatisticsDialog dlg(&client);
        dlg.show();
        QCOMPARE(text(dlg, "network"), u"Calculating…"_s);
        QTRY_COMPARE(text(dlg, "network"), u"3.00 TiB"_s);
        QCOMPARE(text(dlg, "files"), u"486753"_s);
        // The dialog doesn't grow for values that arrive later.
        for (const auto name : {"network"_L1, "files"_L1}) {
            const auto *l = dlg.findChild<QLabel *>(name);
            QVERIFY(l->width() >= l->sizeHint().width());
        }
        const int before = daemon.callCount(u"stats.get"_s);
        QTRY_VERIFY_WITH_TIMEOUT(daemon.callCount(u"stats.get"_s) >= before + 2, 10000);
        QCOMPARE(daemon.callCount(u"stats.network"_s), 1);
        QCOMPARE(text(dlg, "network"), u"3.00 TiB"_s);
    }
    StatisticsDialog again(&client);
    QTRY_COMPARE(daemon.callCount(u"stats.network"_s), 2);
}

void TestStatisticsDialog::networkSizeFails()
{
    FakeDaemon daemon;
    daemon.on(u"stats.get"_s, [](const QJsonValue &, bool &) { return QJsonObject{}; });
    daemon.on(u"stats.network"_s, [](const QJsonValue &, bool &) {
        return QJsonObject{{"__error", QJsonObject{{"code", -32603}, {"message", "disk error"}}}};
    });
    DaemonClient client;
    connectTo(daemon, client, {u"stats"_s, u"stats.network"_s});
    if (QTest::currentTestFailed())
        return;
    StatisticsDialog dlg(&client);
    QTRY_COMPARE(text(dlg, "network"), u"Not available"_s);
}

// The daemon can take a while, and is asked until it's done.
void TestStatisticsDialog::onlyCopies()
{
    FakeDaemon daemon;
    bool ready = false;
    daemon.on(u"stats.get"_s, [](const QJsonValue &, bool &) { return QJsonObject{}; });
    daemon.on(u"stats.onlyCopies"_s, [&ready](const QJsonValue &, bool &) {
        if (!ready)
            return QJsonObject{{"__error", QJsonObject{{"code", -32012}, {"message", "not yet"}}}};
        return QJsonObject{{"files", 212000}, {"bytes", 3LL << 40}};
    });
    DaemonClient client;
    connectTo(daemon, client, {u"stats"_s, u"onlyCopies"_s});
    if (QTest::currentTestFailed())
        return;
    StatisticsDialog dlg(&client);
    dlg.show();
    QTRY_VERIFY(daemon.callCount(u"stats.onlyCopies"_s) >= 2);
    QCOMPARE(text(dlg, "onlyCopies"), u"Calculating…"_s);
    ready = true;
    QTRY_COMPARE(text(dlg, "onlyCopies"), u"3.00 TiB in 212000 files"_s);
    const auto *value = dlg.findChild<QLabel *>("onlyCopies"_L1);
    QVERIFY(value->width() >= value->sizeHint().width());
    QSignalSpy show(&dlg, &StatisticsDialog::showOnlyCopies);
    auto *link = dlg.findChild<QLabel *>("showOnlyCopies"_L1);
    QVERIFY(link && link->isVisible());
    Q_EMIT link->linkActivated(u"show"_s);
    QCOMPARE(show.size(), 1);
}

void TestStatisticsDialog::olderDaemon()
{
    FakeDaemon daemon;
    DaemonClient client;
    connectTo(daemon, client, {});
    if (QTest::currentTestFailed())
        return;
    QVERIFY(!StatisticsDialog::isSupported(&client));
    StatisticsDialog dlg(&client);
    QVERIFY(text(dlg, "note").contains(u"update"_s));
    QCOMPARE(daemon.callCount(u"stats.get"_s), 0);
}

QTEST_MAIN(TestStatisticsDialog)
#include "tst_statisticsdialog.moc"
