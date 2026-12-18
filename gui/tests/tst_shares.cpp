// SPDX-License-Identifier: GPL-3.0-or-later
#include "DaemonProcess.h"
#include "client/MappingTester.h"
#include "client/Shares.h"
#include "client/SharesService.h"

#include <QDir>
#include <QFile>
#include <QJsonArray>
#include <QJsonObject>
#include <QTemporaryDir>
#include <QTest>

using namespace Qt::StringLiterals;

namespace {

bool wait(const std::function<void(SharesService::Done)> &start, QString *error = nullptr)
{
    bool done = false, ok = false;
    start([&](const RpcError *e) {
        done = true;
        ok = !e;
        if (e && error)
            *error = e->message;
    });
    (void)QTest::qWaitFor([&] { return done; }, 10000);
    return ok;
}

void writeFile(const QString &path, const QByteArray &data)
{
    QDir().mkpath(QFileInfo(path).absolutePath());
    QFile f(path);
    QVERIFY(f.open(QIODevice::WriteOnly));
    f.write(data);
}

} // namespace

class TestShares : public QObject
{
    Q_OBJECT

private Q_SLOTS:
    void parseJson()
    {
        const Share s = Share::fromJson(QJsonObject{{u"id"_s, 7},
                                                    {u"path"_s, u"/data/Films"_s},
                                                    {u"name"_s, u"Films"_s},
                                                    {u"allFriends"_s, false},
                                                    {u"friends"_s, QJsonArray{u"abc"_s}},
                                                    {u"files"_s, 12},
                                                    {u"bytes"_s, 5000000000LL}});
        QCOMPARE(s.id, 7);
        QVERIFY(!s.allFriends);
        QCOMPARE(s.friends, QStringList{u"abc"_s});
        QCOMPARE(s.bytes, 5000000000LL);
        const IndexStatus st = IndexStatus::fromJson(QJsonObject{{u"state"_s, u"paused"_s}});
        QVERIFY(st.isPaused());
        QCOMPARE(st.etaSeconds, -1);
    }

    void endToEnd()
    {
        if (DaemonProcess::executable().isEmpty())
            QSKIP("set RELVIA_DAEMON to a relviad binary to run end-to-end tests");
        DaemonProcess d;
        QVERIFY(d.start());
        SharesService service(d.local.get());
        QVERIFY(QTest::qWaitFor([&] { return service.isLoaded(); }, 10000));
        QVERIFY(service.shares().isEmpty());

        QTemporaryDir dir;
        writeFile(dir.filePath(u"a.txt"_s), "hello");
        writeFile(dir.filePath(u"sub/b.txt"_s), "world!");
        const QString root = QDir::toNativeSeparators(dir.path());

        QString err;
        QVERIFY(!wait([&](auto done) { service.addShare(u"relative"_s, {}, this, done); },
                      &err));
        QVERIFY(!err.isEmpty());
        ShareSettings settings;
        settings.name = u"Stuff"_s;
        QVERIFY(wait([&](auto done) { service.addShare(root, settings, this, done); }));
        QVERIFY(QTest::qWaitFor(
            [&] { return service.shares().size() == 1 && service.shares()[0].files == 2; }, 15000));
        QCOMPARE(service.shares()[0].name, u"Stuff"_s);
        QCOMPARE(service.shares()[0].bytes, 11);
        QVERIFY(QTest::qWaitFor([&] { return service.indexStatus().isIdle(); }, 5000));

        // A live edit shows up through share.listChanged.
        writeFile(dir.filePath(u"sub/c.txt"_s), "c");
        QVERIFY(QTest::qWaitFor([&] { return service.shares()[0].files == 3; }, 15000));

        const qint64 id = service.shares()[0].id;
        QVERIFY(wait([&](auto done) {
            ShareSettings changed;
            changed.name = u"Renamed"_s;
            changed.allFriends = false;
            changed.watch = false;
            changed.rescanMinutes = 720;
            service.updateShare(id, changed, this, done);
        }));
        QVERIFY(QTest::qWaitFor([&] { return service.shares()[0].name == u"Renamed"_s; }, 5000));
        QVERIFY(!service.shares()[0].allFriends);
        QVERIFY(!service.shares()[0].watchEnabled);
        QCOMPARE(service.shares()[0].watch, u"off"_s);
        QCOMPARE(service.shares()[0].rescanMinutes, 720);

        QVERIFY(wait([&](auto done) { service.setPaused(true, this, done); }));
        QVERIFY(QTest::qWaitFor([&] { return service.indexStatus().isPaused(); }, 5000));
        QVERIFY(wait([&](auto done) { service.setPaused(false, this, done); }));

        // Test mapping: the same folder on both sides matches; a missing
        // local folder doesn't, nor does a different one.
        auto check = [&](const QString &daemonPath, const QString &localPath) {
            std::optional<MappingCheck> result;
            testPathMapping(d.local.get(), {daemonPath, localPath, true}, this,
                            [&](MappingCheck c, const QString &) { result = c; });
            (void)QTest::qWaitFor([&] { return result.has_value(); }, 10000);
            return result.value_or(MappingCheck::Error);
        };
        QCOMPARE(check(root, root), MappingCheck::Ok);
        QCOMPARE(check(root, QDir::toNativeSeparators(dir.filePath(u"missing"_s))),
                 MappingCheck::NotFound);
        QCOMPARE(check(root, QDir::toNativeSeparators(dir.filePath(u"sub"_s))), MappingCheck::Mismatch);
        QCOMPARE(check(QDir::toNativeSeparators(dir.filePath(u"nope"_s)), root), MappingCheck::Error);

        QVERIFY(wait([&](auto done) { service.removeShare(id, this, done); }));
        QVERIFY(QTest::qWaitFor([&] { return service.shares().isEmpty(); }, 5000));
    }
};

QTEST_GUILESS_MAIN(TestShares)
#include "tst_shares.moc"
