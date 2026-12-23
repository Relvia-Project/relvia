// SPDX-License-Identifier: GPL-3.0-or-later
#include "FakeDaemon.h"
#include "client/DaemonClient.h"
#include "views/StatisticsDialog.h"

#include <QJsonArray>
#include <QLabel>
#include <QLocale>
#include <QTest>

using namespace Qt::StringLiterals;

class TestStatisticsDialog : public QObject
{
    Q_OBJECT

private Q_SLOTS:
    void initTestCase() { QLocale::setDefault(QLocale::c()); }
    void showsTotals();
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
