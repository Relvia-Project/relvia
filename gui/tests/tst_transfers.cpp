// SPDX-License-Identifier: GPL-3.0-or-later
#include "DaemonProcess.h"
#include "FakeDaemon.h"
#include "client/DownloadNotices.h"
#include "client/DownloadProblems.h"
#include "client/FileLists.h"
#include "client/FriendsService.h"
#include "client/TransfersService.h"
#include "models/TransfersModel.h"

#include <QCryptographicHash>
#include <QDeadlineTimer>
#include <QElapsedTimer>
#include <QRandomGenerator>
#include <QDir>
#include <QFile>
#include <QFileInfo>
#include <QJsonArray>
#include <QJsonObject>
#include <QSettings>
#include <QSignalSpy>
#include <QTemporaryDir>
#include <QTest>
#include <QThread>
#include <QTimer>

#include <algorithm>
#include <functional>

using namespace Qt::StringLiterals;

namespace {

void writeFile(const QString &path, const QByteArray &data)
{
    QDir().mkpath(QFileInfo(path).absolutePath());
    QFile f(path);
    QVERIFY(f.open(QIODevice::WriteOnly));
    f.write(data);
}

QByteArray readFile(const QString &path)
{
    QFile f(path);
    return f.open(QIODevice::ReadOnly) ? f.readAll() : QByteArray();
}

QJsonObject statusJson()
{
    return QJsonObject{{"version", "9.9.9"},   {"apiVersion", 1},          {"pid", 1},
                       {"hostname", "nas"},    {"os", "linux"},            {"arch", "amd64"},
                       {"startedAt", "2026-12-17T10:00:00Z"},              {"uptimeSeconds", 5},
                       {"dataDir", "/config"}, {"pathSeparator", "/"}};
}

QString hashOf(qint64 id)
{
    return QString(64, QChar(u'a' + int(id)));
}

QJsonObject download(qint64 id, qint64 group, const QString &name, const QString &state,
                     qint64 size, qint64 done, qint64 position)
{
    QJsonObject o{{"id", id},           {"name", name},       {"hash", hashOf(id)},
                  {"size", size},       {"dir", "/dl"},       {"friend", "F1"},
                  {"state", state},     {"doneBytes", done},  {"bytesPerSec", 0},
                  {"etaSeconds", -1},   {"chunks", 1},        {"chunksDone", 0},
                  {"position", position}, {"addedAt", "2026-12-17T10:00:00Z"}};
    if (group)
        o.insert("groupId", group);
    return o;
}

bool wait(TransfersService &s, std::function<bool()> cond)
{
    Q_UNUSED(s);
    return QTest::qWaitFor(cond, 20000);
}

// Like QTest::qWaitFor, which sleeps for 10 ms after each look at the
// events, but goes on as soon as there's another. For megabytes from the
// FakeDaemon: macOS passes on only 8 KB of a local socket at a time, and a
// sleep each time takes longer than everything else.
bool waitForBulk(const std::function<bool()> &cond, int ms)
{
    const QDeadlineTimer deadline(ms);
    QTimer wake; // so that waiting for events ends at the deadline
    wake.start(50);
    while (!cond()) {
        if (deadline.hasExpired())
            return false;
        QCoreApplication::processEvents(QEventLoop::WaitForMoreEvents);
        QCoreApplication::sendPostedEvents(nullptr, QEvent::DeferredDelete);
    }
    return true;
}

// Runs an action and waits for its result; returns the error message, or
// empty on success.
template <typename Fn>
QString run(Fn fn)
{
    bool done = false;
    QString error;
    fn([&](const RpcError *e) {
        if (e)
            error = e->message.isEmpty() ? u"error"_s : e->message;
        done = true;
    });
    (void)QTest::qWaitFor([&] { return done; }, 10000);
    return done ? error : u"timed out"_s;
}

} // namespace

class TestTransfers : public QObject
{
    Q_OBJECT

private Q_SLOTS:
    void formats()
    {
        QCOMPARE(TransferFormat::eta(-1), QString());
        QCOMPARE(TransferFormat::eta(5), u"5 s"_s);
        QCOMPARE(TransferFormat::eta(61), u"2 min"_s);
        QCOMPARE(TransferFormat::eta(3600 + 120), u"1 h 2 min"_s);
        QVERIFY(TransferFormat::rate(1536).endsWith(u"/s"_s));
        QCOMPARE(TransferFormat::limit(0), u"No limit"_s);

        const DownloadDetail d = DownloadDetail::fromJson(QJsonObject{
            {"download", download(1, 0, u"a"_s, u"active"_s, 10, 5, 1)},
            {"sources", QJsonArray{QJsonObject{{"friend", "F1"}, {"state", "active"}, {"complete", true},
                                               {"inFlight", 3}, {"pipeline", 4}, {"strikes", 1}}}},
            {"map", QString::fromLatin1(QByteArray("\x00\x01\x04\x03", 4).toBase64())},
            {"cells", 4},
            {"peers", QJsonArray{"F1"}}});
        QCOMPARE(d.download.id, 1);
        QCOMPARE(d.sources.size(), 1);
        QCOMPARE(d.sources[0].inFlight, 3);
        QCOMPARE(d.sources[0].strikes, 1);
        QVERIFY(d.sources[0].complete);
        QCOMPARE(d.map, QByteArray("\x00\x01\x04\x03", 4));
        QCOMPARE(d.peers, QStringList{u"F1"_s});

        const QJsonObject change = DownloadSettingsChange{.uploadLimit = 0, .uploadSlots = 8}.toJson();
        QCOMPARE(change, (QJsonObject{{"uploadLimit", 0}, {"uploadSlots", 8}}));
    }

    // The service and models against a fake daemon: the list, progress and
    // state events, folder downloads as tree rows.
    void modelsFollowEvents()
    {
        FakeDaemon d;
        d.on("daemon.status", [](const QJsonValue &, bool &) { return statusJson(); });
        d.on("daemon.subscribe", [](const QJsonValue &, bool &) { return QJsonValue(true); });
        QJsonArray list{download(1, 0, "one.mkv", "active", 1000, 250, 1),
                        download(2, 7, "a.txt", "completed", 10, 10, 2),
                        download(3, 7, "b.txt", "queued", 30, 0, 3),
                        download(4, 0, "four.iso", "paused", 100, 0, 4)};
        d.on("downloads.list", [&](const QJsonValue &, bool &) {
            return QJsonObject{{"downloads", list},
                               {"groups", QJsonArray{QJsonObject{{"id", 7}, {"name", "Docs"}, {"dir", "/dl"}}}}};
        });
        d.on("uploads.list", [](const QJsonValue &, bool &) {
            return QJsonObject{{"uploads", QJsonArray{QJsonObject{{"friend", "F2"}, {"name", "up.bin"},
                                                                  {"hash", "ff"}, {"size", 50},
                                                                  {"shareName", "Films"}, {"path", "x/up.bin"},
                                                                  {"bytes", 20}, {"active", true},
                                                                  {"bytesPerSec", 10}},
                                                      // Finished: not listed.
                                                      QJsonObject{{"friend", "F3"}, {"name", "done.bin"},
                                                                  {"hash", "ee"}, {"size", 5},
                                                                  {"bytes", 5}, {"active", false}}}},
                               {"bytesPerSec", 10}};
        });
        d.on("downloads.getSettings", [](const QJsonValue &, bool &) {
            return QJsonObject{{"dir", "/dl"}, {"shareDownloads", true}, {"maxActive", 3}};
        });
        QVERIFY(d.listen());

        DaemonClient c;
        c.setProfile(ConnectionProfile::makeLocal(d.name()));
        TransfersService s(&c);
        DownloadsModel model(&s);
        UploadsModel uploads(&s);
        c.start();
        QVERIFY(wait(s, [&] { return s.isLoaded() && s.hasSettings() && uploads.rowCount() == 1; }));
        QCOMPARE(s.settings().dir, u"/dl"_s);
        QVERIFY(s.settings().shareDownloads);
        QCOMPARE(s.uploadRate(), 10.0);
        QCOMPARE(uploads.data(uploads.index(0, UploadsModel::ShareColumn)).toString(), u"Films/x/up.bin"_s);
        // An upload that finishes leaves the list.
        d.notifyAll("upload.progress",
                    QJsonObject{{"uploads", QJsonArray{QJsonObject{{"friend", "F2"}, {"name", "up.bin"},
                                                                   {"hash", "ff"}, {"size", 50},
                                                                   {"bytes", 50}, {"active", false}}}},
                                {"bytesPerSec", 0}});
        QTRY_COMPARE(uploads.rowCount(), 0);

        // one.mkv, the Docs folder (2 files), four.iso.
        QCOMPARE(model.rowCount(), 3);
        QCOMPARE(model.data(model.index(0, DownloadsModel::NameColumn)).toString(), u"one.mkv"_s);
        QCOMPARE(model.data(model.index(0, DownloadsModel::ProgressColumn)).toString(), u"25%"_s);
        const QModelIndex docs = model.index(1, 0);
        QVERIFY(model.groupAt(docs));
        QCOMPARE(model.rowCount(docs), 2);
        QCOMPARE(model.downloadsAt(docs).size(), 2);
        QCOMPARE(model.data(docs.siblingAtColumn(DownloadsModel::SizeColumn)).toString(), u"40 bytes"_s);
        QCOMPARE(model.data(docs, DownloadsModel::StateRole).toString(), u"queued"_s);
        QCOMPARE(model.data(model.index(1, 0, docs)).toString(), u"b.txt"_s);
        QCOMPARE(model.indexOfDownload(3), model.index(1, 0, docs));
        QCOMPARE(model.indexOfGroup(7), docs);
        QVERIFY(s.unfinished(hashOf(3), 30));
        QVERIFY(!s.unfinished(hashOf(2), 10)); // completed

        // Progress updates rows in place.
        QSignalSpy changed(&model, &QAbstractItemModel::dataChanged);
        QSignalSpy reset(&model, &QAbstractItemModel::modelReset);
        d.notifyAll("download.progress",
                    QJsonObject{{"downloads", QJsonArray{QJsonObject{{"id", 1},
                                                                     {"doneBytes", 500},
                                                                     {"bytesPerSec", 100},
                                                                     {"etaSeconds", 5}}}},
                                {"bytesPerSec", 100}});
        QTRY_COMPARE(model.data(model.index(0, DownloadsModel::ProgressColumn)).toString(), u"50%"_s);
        QCOMPARE(model.data(model.index(0, DownloadsModel::EtaColumn)).toString(), u"5 s"_s);
        QCOMPARE(s.downloadRate(), 100.0);
        QVERIFY(!changed.isEmpty());
        QCOMPARE(reset.size(), 0);

        // A state event for a folder file updates the folder's summary.
        QJsonObject b = download(3, 7, "b.txt", "active", 30, 0, 3);
        b.insert("status", "downloading");
        d.notifyAll("download.state", b);
        QTRY_COMPARE(model.data(docs, DownloadsModel::StateRole).toString(), u"active"_s);
        // Short in the column, in full in its tooltip.
        const QModelIndex docsStatus = docs.siblingAtColumn(DownloadsModel::StatusColumn);
        QVERIFY(model.data(docsStatus).toString().endsWith(u"(1/2)"_s));
        QVERIFY(model.data(docsStatus, Qt::ToolTipRole).toString().endsWith(u"(1 of 2 files)"_s));
        QJsonObject four = download(4, 0, "four.iso", "paused", 100, 0, 4);
        four.insert("error", "disk full");
        d.notifyAll("download.state", four);
        QTRY_COMPARE(model.data(model.index(2, DownloadsModel::StatusColumn)).toString(),
                     u"Paused: disk full"_s);

        // listChanged reloads the list.
        list.removeAt(0);
        d.notifyAll("download.listChanged", QJsonObject());
        QTRY_COMPARE(model.rowCount(), 2);
        QVERIFY(model.groupAt(model.index(0, 0)));

        d.notifyAll("download.settingsChanged", QJsonObject{{"dir", "/new"}, {"maxActive", 5}});
        QTRY_COMPARE(s.settings().dir, u"/new"_s);
        QCOMPARE(s.settings().maxActive, 5);

        // Disconnecting empties everything.
        d.dropClients();
        QTRY_COMPARE(model.rowCount(), 0);
        QCOMPARE(uploads.rowCount(), 0);
        QVERIFY(!s.isLoaded());
    }

    // A folder's summary writes the number of files out in the singular or
    // plural (no translator picks the form for "%n").
    void folderSummaryPlurals()
    {
        FakeDaemon d;
        d.on("daemon.status", [](const QJsonValue &, bool &) { return statusJson(); });
        d.on("daemon.subscribe", [](const QJsonValue &, bool &) { return QJsonValue(true); });
        const QJsonArray list{download(1, 7, "a.txt", "completed", 10, 10, 1),
                              download(2, 8, "b.txt", "completed", 10, 10, 2),
                              download(3, 8, "c.txt", "completed", 10, 10, 3),
                              download(4, 9, "d.txt", "queued", 10, 0, 4)};
        d.on("downloads.list", [&](const QJsonValue &, bool &) {
            return QJsonObject{{"downloads", list},
                               {"groups", QJsonArray{QJsonObject{{"id", 7}, {"name", "One"}, {"dir", "/dl"}},
                                                     QJsonObject{{"id", 8}, {"name", "Two"}, {"dir", "/dl"}},
                                                     QJsonObject{{"id", 9}, {"name", "Queued"}, {"dir", "/dl"}}}}};
        });
        d.on("uploads.list", [](const QJsonValue &, bool &) {
            return QJsonObject{{"uploads", QJsonArray{}}, {"bytesPerSec", 0}};
        });
        QVERIFY(d.listen());

        DaemonClient c;
        c.setProfile(ConnectionProfile::makeLocal(d.name()));
        TransfersService s(&c);
        DownloadsModel model(&s);
        c.start();
        QVERIFY(wait(s, [&] { return s.isLoaded() && model.rowCount() == 3; }));
        const auto status = [&](qint64 group, int role = Qt::DisplayRole) {
            return model.data(model.indexOfGroup(group).siblingAtColumn(DownloadsModel::StatusColumn), role)
                .toString();
        };
        QCOMPARE(status(7), u"Completed (1 file)"_s);
        QCOMPARE(status(8), u"Completed (2 files)"_s);
        QCOMPARE(status(9), u"Queued (0/1)"_s);
        QCOMPARE(status(9, Qt::ToolTipRole), u"Queued (0 of 1 file)"_s);
    }

    // A list in pages: they're put together, state events that arrive
    // between pages apply only over older pages, and a list that changes
    // between pages is loaded again.
    void pagedList()
    {
        FakeDaemon d;
        d.on("daemon.status", [](const QJsonValue &, bool &) { return statusJson(); });
        d.on("daemon.subscribe", [](const QJsonValue &, bool &) { return QJsonValue(true); });
        d.on("uploads.list", [](const QJsonValue &, bool &) { return QJsonObject{}; });
        d.on("downloads.getSettings", [](const QJsonValue &, bool &) { return QJsonObject{}; });
        QJsonArray list;
        for (int i = 1; i <= 7; ++i)
            list.append(download(i, 0, u"f%1"_s.arg(i), u"queued"_s, 10, 0, i));
        qint64 revision = 1;
        qint64 seq = 10; // of the last download.state event
        // Called before answering the page at offset: may send events, or
        // change the list.
        std::function<void(qint64 offset)> beforePage;
        d.on("downloads.list", [&](const QJsonValue &p, bool &) {
            const qint64 offset = p.toObject().value("offset").toInteger();
            if (beforePage)
                beforePage(offset);
            // Pages of 3, each current to the events sent before it.
            QJsonArray page;
            for (qint64 i = offset; i < std::min<qint64>(offset + 3, list.size()); ++i)
                page.append(list.at(i));
            return QJsonObject{{"downloads", page},
                               {"groups", QJsonArray()},
                               {"total", list.size()},
                               {"revision", revision},
                               {"seq", seq}};
        });
        QVERIFY(d.listen());
        auto state = [&](qint64 id, const QString &st) {
            QJsonObject o = download(id, 0, u"f%1"_s.arg(id), st, 10, 0, id);
            o.insert("seq", ++seq);
            d.notifyAll("download.state", o);
        };
        beforePage = [&](qint64 offset) {
            if (offset == 3) {
                state(2, u"active"_s); // newer than its page (seq 10): applies
                state(5, u"failed"_s); // not newer than its page (seq 12), which comes now
            } else if (offset == 6) {
                state(7, u"paused"_s); // not newer than the last page (seq 13)
                list[6] = download(7, 0, u"f7"_s, u"completed"_s, 10, 10, 7);
            }
        };

        DaemonClient c;
        c.setProfile(ConnectionProfile::makeLocal(d.name()));
        TransfersService s(&c);
        DownloadsModel model(&s);
        c.start();
        QVERIFY(wait(s, [&] { return s.isLoaded(); }));
        QCOMPARE(s.downloads().size(), 7);
        QCOMPARE(d.callCount(u"downloads.list"_s), 3);
        QCOMPARE(model.rowCount(), 7);
        for (int i = 0; i < 7; ++i)
            QCOMPARE(s.downloads().at(i).id, i + 1);
        QCOMPARE(s.download(2)->state, u"active"_s);
        QCOMPARE(s.download(5)->state, u"queued"_s);
        QCOMPARE(s.download(7)->state, u"completed"_s);

        // The list changes while it's being loaded again: start over.
        bool changed = false;
        beforePage = [&](qint64 offset) {
            if (offset == 3 && !changed) {
                changed = true;
                list.removeAt(0);
                ++revision;
            }
        };
        const int calls = d.callCount(u"downloads.list"_s);
        d.notifyAll("download.listChanged", QJsonObject());
        QTRY_COMPARE(s.downloads().size(), 6);
        QCOMPARE(s.downloads().first().id, 2);
        QCOMPARE(s.downloads().last().id, 7);
        // Two pages, then the restart's two (six downloads now).
        QCOMPARE(d.callCount(u"downloads.list"_s) - calls, 2 + 2);
    }

    // Finished downloads become notices: a folder download once, when the
    // last of its files is done (also when that one failed), downloads
    // finishing close together in one notice, and nothing for a folder
    // download removed before it finished.
    void downloadNotices()
    {
        FakeDaemon d;
        d.on("daemon.status", [](const QJsonValue &, bool &) { return statusJson(); });
        d.on("daemon.subscribe", [](const QJsonValue &, bool &) { return QJsonValue(true); });
        d.on("uploads.list", [](const QJsonValue &, bool &) { return QJsonObject{}; });
        d.on("downloads.getSettings", [](const QJsonValue &, bool &) { return QJsonObject{}; });
        // In a folder download: Album/CD1/name.
        auto member = [](qint64 id, qint64 group, const QString &state) {
            QJsonObject o = download(id, group, u"t%1.flac"_s.arg(id), state, 10, 0, id);
            o.insert("dir", "/dl/Album/CD1");
            o.insert("relDir", "CD1");
            return o;
        };
        QJsonArray list{download(1, 0, "one.mkv", "queued", 10, 0, 1),
                        download(2, 0, "two.mkv", "queued", 10, 0, 2),
                        member(3, 7, u"queued"_s), member(4, 7, u"queued"_s), member(5, 7, u"active"_s),
                        member(6, 8, u"queued"_s),
                        member(10, 9, u"queued"_s), member(11, 9, u"queued"_s)};
        QJsonArray groups{QJsonObject{{"id", 7}, {"name", "Album"}, {"dir", "/dl"}},
                          QJsonObject{{"id", 8}, {"name", "Single"}, {"dir", "/dl"}},
                          QJsonObject{{"id", 9}, {"name", "Gone"}, {"dir", "/dl"}}};
        d.on("downloads.list", [&](const QJsonValue &, bool &) {
            return QJsonObject{{"downloads", list}, {"groups", groups}};
        });
        QVERIFY(d.listen());
        // Changes a download in the daemon and sends its event.
        auto change = [&](qint64 id, const QString &state) {
            for (qsizetype i = 0; i < list.size(); ++i) {
                QJsonObject o = list.at(i).toObject();
                if (o.value("id").toInteger() != id)
                    continue;
                o.insert("state", state);
                if (state == "completed"_L1)
                    o.insert("path", o.value("dir").toString() + u'/' + o.value("name").toString());
                list[i] = o;
                d.notifyAll("download.state", o);
            }
        };

        DaemonClient c;
        c.setProfile(ConnectionProfile::makeLocal(d.name()));
        TransfersService s(&c);
        DownloadNotices notices(&s);
        notices.setDelay(300);
        QList<QList<DownloadNotices::Item>> got;
        connect(&notices, &DownloadNotices::finished, this,
                [&](const QList<DownloadNotices::Item> &items) { got.append(items); });
        c.start();
        QVERIFY(wait(s, [&] { return s.isLoaded(); }));

        // Two of the album's three: nothing yet.
        change(3, u"completed"_s);
        change(4, u"completed"_s);
        QTest::qWait(600);
        QVERIFY(got.isEmpty());
        // Two files, and the album's last fails: one notice for all three.
        change(1, u"completed"_s);
        change(2, u"completed"_s);
        change(5, u"failed"_s);
        QTRY_COMPARE(got.size(), 1);
        const QList<DownloadNotices::Item> &three = got.first();
        QCOMPARE(three.size(), 3);
        QCOMPARE(three[0].downloadId, 1);
        QCOMPARE(three[0].path, u"/dl/one.mkv"_s);
        QCOMPARE(three[1].name, u"two.mkv"_s);
        QCOMPARE(three[2].groupId, 7);
        QCOMPARE(three[2].name, u"Album"_s);
        QCOMPARE(three[2].path, u"/dl/Album"_s);
        QCOMPARE(three[2].files, 3);
        QCOMPARE(three[2].failed, 1);

        // A folder download of one file, alone.
        change(6, u"completed"_s);
        QTRY_COMPARE(got.size(), 2);
        QCOMPARE(got[1].size(), 1);
        QCOMPARE(got[1][0].groupId, 8);
        QCOMPARE(got[1][0].failed, 0);

        // Removed before it finished: nothing.
        change(10, u"completed"_s);
        list.removeAt(list.size() - 1);
        list.removeAt(list.size() - 1);
        groups.removeAt(2);
        d.notifyAll("download.listChanged", QJsonObject());
        QTRY_VERIFY(!s.download(10));
        QTest::qWait(600);
        QCOMPARE(got.size(), 2);
    }

    // Downloads that stop because of a problem are told once each, also when
    // it happened while the app was closed.
    void downloadProblems()
    {
        QTemporaryDir settingsDir; // not the real settings
        QVERIFY(settingsDir.isValid());
        QSettings::setDefaultFormat(QSettings::IniFormat);
        QSettings::setPath(QSettings::IniFormat, QSettings::UserScope, settingsDir.path());

        FakeDaemon d;
        d.on("daemon.status", [](const QJsonValue &, bool &) { return statusJson(); });
        d.on("daemon.subscribe", [](const QJsonValue &, bool &) { return QJsonValue(true); });
        d.on("uploads.list", [](const QJsonValue &, bool &) { return QJsonObject{}; });
        d.on("downloads.getSettings", [](const QJsonValue &, bool &) { return QJsonObject{}; });
        QJsonArray list;
        for (int i = 1; i <= 9; ++i)
            list.append(download(i, i >= 7 ? 5 : 0, u"f%1"_s.arg(i), u"queued"_s, 10, 0, i));
        const QJsonArray groups{QJsonObject{{"id", 5}, {"name", "Album"}, {"dir", "/dl"}}};
        d.on("downloads.list", [&](const QJsonValue &, bool &) {
            return QJsonObject{{"downloads", list}, {"groups", groups}};
        });
        QVERIFY(d.listen());
        auto change = [&](int id, const QString &state, const QString &error = {}, bool send = true) {
            QJsonObject o = list.at(id - 1).toObject();
            o.insert("state", state);
            o.insert("error", error);
            list[id - 1] = o;
            if (send)
                d.notifyAll("download.state", o);
        };
        const QString full = u"not enough disk space"_s;
        const ConnectionProfile profile = ConnectionProfile::makeLocal(d.name());
        QList<QList<DownloadProblems::Item>> got;

        {
            DaemonClient c;
            c.setProfile(profile);
            TransfersService s(&c);
            DownloadProblems problems(&c, &s);
            problems.setDelays(200, 200);
            connect(&problems, &DownloadProblems::stopped, this,
                    [&](const QList<DownloadProblems::Item> &items) { got.append(items); });
            c.start();
            QVERIFY(wait(s, [&] { return s.isLoaded(); }));

            // Paused by hand, retried, waiting: not problems.
            change(1, u"paused"_s);
            change(2, u"queued"_s, u"connection lost"_s);
            QTRY_COMPARE(s.pausedCount(), 1);
            QTest::qWait(500);
            QVERIFY(got.isEmpty());
            QCOMPARE(s.problemCount(), 0);

            // Several together; the files of a folder download as one. One
            // that is resumed at once isn't told.
            change(3, u"paused"_s, full);
            change(4, u"failed"_s, u"too large"_s);
            change(7, u"paused"_s, full);
            change(8, u"paused"_s, full);
            change(6, u"paused"_s, full);
            change(6, u"queued"_s);
            QTRY_COMPARE(got.size(), 1);
            QCOMPARE(got[0].size(), 3);
            QCOMPARE(got[0][0].downloadId, 3);
            QCOMPARE(got[0][0].name, u"f3"_s);
            QCOMPARE(got[0][0].error, full);
            QCOMPARE(got[0][1].downloadId, 4);
            QCOMPARE(got[0][2].groupId, 5);
            QCOMPARE(got[0][2].downloadId, 0);
            QCOMPARE(got[0][2].name, u"Album"_s);
            QCOMPARE(got[0][2].files, 2);
            QCOMPARE(s.problemCount(), 4);

            // Resumed, and stopped again: news again.
            change(3, u"queued"_s);
            change(3, u"paused"_s, full);
            QTRY_COMPARE(got.size(), 2);
            QCOMPARE(got[1].size(), 1);

            // Found in a reloaded list rather than an event.
            change(6, u"paused"_s, full, false);
            d.notifyAll("download.listChanged", QJsonObject());
            QTRY_COMPARE(got.size(), 3);
            QCOMPARE(got[2].size(), 1);
            QCOMPARE(got[2][0].downloadId, 6);

            // A lost connection and a new one: nothing new.
            c.disconnectFromDaemon();
            QTRY_VERIFY(!s.isLoaded());
            QCOMPARE(s.problemCount(), 0);
            c.reconnectNow();
            QVERIFY(wait(s, [&] { return s.isLoaded(); }));
            QTest::qWait(500);
            QCOMPARE(got.size(), 3);
        }

        // Stopped while the app was closed: only that one is told.
        change(5, u"paused"_s, full, false);
        DaemonClient c;
        c.setProfile(profile);
        TransfersService s(&c);
        DownloadProblems problems(&c, &s);
        problems.setDelays(200, 200);
        connect(&problems, &DownloadProblems::stopped, this,
                [&](const QList<DownloadProblems::Item> &items) { got.append(items); });
        c.start();
        QTRY_COMPARE_WITH_TIMEOUT(got.size(), 4, 20000);
        QCOMPARE(got[3].size(), 1);
        QCOMPARE(got[3][0].downloadId, 5);
    }

    // The service's counts and lookups and the model's folder totals are
    // kept up to date event by event rather than recounted: after a long
    // run of random state and progress events they still match a recount.
    void incrementalCounts()
    {
        FakeDaemon d;
        d.on("daemon.status", [](const QJsonValue &, bool &) { return statusJson(); });
        d.on("daemon.subscribe", [](const QJsonValue &, bool &) { return QJsonValue(true); });
        d.on("uploads.list", [](const QJsonValue &, bool &) { return QJsonObject{}; });
        d.on("downloads.getSettings", [](const QJsonValue &, bool &) { return QJsonObject{}; });
        QJsonArray list;
        for (qint64 id = 1; id <= 40; ++id) {
            const qint64 group = id <= 4 ? 0 : (id <= 30 ? 7 : 8);
            QJsonObject o = download(id, group, u"f%1"_s.arg(id), u"queued"_s, 1000 + id, 0, id);
            o.insert("friend", id % 3 == 0 ? u"F2"_s : u"F1"_s);
            list.append(o);
        }
        // The same file twice (in and outside a folder download).
        QJsonObject twin = list.at(1).toObject();
        twin.insert("hash", list.at(10).toObject().value("hash"));
        twin.insert("size", list.at(10).toObject().value("size"));
        list[1] = twin;
        const QJsonArray groups{QJsonObject{{"id", 7}, {"name", "A"}, {"dir", "/dl"}},
                                QJsonObject{{"id", 8}, {"name", "B"}, {"dir", "/dl"}}};
        d.on("downloads.list", [&](const QJsonValue &, bool &) {
            return QJsonObject{{"downloads", list}, {"groups", groups}};
        });
        QVERIFY(d.listen());

        DaemonClient c;
        c.setProfile(ConnectionProfile::makeLocal(d.name()));
        TransfersService s(&c);
        DownloadsModel model(&s);
        c.start();
        QVERIFY(wait(s, [&] { return s.isLoaded(); }));

        const auto check = [&] {
            int running = 0, paused = 0, finished = 0;
            QHash<qint64, TransfersService::GroupCount> groupsSeen;
            for (const Download &x : s.downloads()) {
                running += x.isActive() || x.isQueued();
                paused += x.isPaused();
                finished += x.isFinished();
                if (x.groupId) {
                    auto &g = groupsSeen[x.groupId];
                    ++g.files;
                    g.unfinished += !x.isFinished();
                    g.failed += x.isFailed();
                }
                // Lookups by content find a download of it in that state,
                // whenever there is one.
                auto any = [&](auto pred) {
                    return std::ranges::any_of(s.downloads(), [&](const Download &y) {
                        return y.hash == x.hash && y.size == x.size && pred(y);
                    });
                };
                const Download *u = s.unfinished(x.hash, x.size);
                QCOMPARE(u != nullptr, any([](const Download &y) { return !y.isFinished(); }));
                QVERIFY(!u || (u->hash == x.hash && !u->isFinished()));
                const Download *done = s.completed(x.hash, x.size);
                QCOMPARE(done != nullptr, any([](const Download &y) { return y.isCompleted(); }));
                QVERIFY(!done || (done->hash == x.hash && done->isCompleted()));
            }
            QCOMPARE(s.runningCount(), running);
            QCOMPARE(s.pausedCount(), paused);
            QCOMPARE(s.finishedCount(), finished);
            for (qint64 g : {7, 8}) {
                QCOMPARE(s.groupCount(g).files, groupsSeen[g].files);
                QCOMPARE(s.groupCount(g).unfinished, groupsSeen[g].unfinished);
                QCOMPARE(s.groupCount(g).failed, groupsSeen[g].failed);
                const QModelIndex gi = model.indexOfGroup(g);
                QVERIFY(gi.isValid());
                QVERIFY(model.groupTotals(gi));
                QVERIFY(*model.groupTotals(gi) == DownloadsModel::totals(model.downloadsAt(gi)));
                QCOMPARE(s.group(g)->id, g);
            }
        };
        check();

        static const QStringList states{u"queued"_s, u"active"_s, u"paused"_s, u"completed"_s,
                                        u"failed"_s};
        QRandomGenerator rng(8); // fixed: the same run every time
        qint64 marker = 0;       // a unique doneBytes, to know the last event is in
        for (int batch = 0; batch < 20; ++batch) {
            qint64 lastId = 0;
            for (int i = 0; i < 25; ++i) {
                const qsizetype at = rng.bounded(int(list.size()));
                QJsonObject o = list.at(at).toObject();
                lastId = o.value("id").toInteger();
                ++marker;
                if (rng.bounded(2) == 0) {
                    o.insert("state", states.at(rng.bounded(int(states.size()))));
                    o.insert("doneBytes", marker);
                    o.insert("bytesPerSec", rng.bounded(100000) / 7.0);
                    list[at] = o;
                    d.notifyAll("download.state", o);
                } else {
                    // Progress for whatever it is now (the daemon sends it
                    // for active ones; the GUI must cope either way).
                    o.insert("doneBytes", marker);
                    o.insert("bytesPerSec", rng.bounded(100000) / 7.0);
                    list[at] = o;
                    d.notifyAll("download.progress",
                                QJsonObject{{"bytesPerSec", 0},
                                            {"downloads", QJsonArray{QJsonObject{
                                                              {"id", lastId},
                                                              {"doneBytes", marker},
                                                              {"bytesPerSec", o.value("bytesPerSec")}}}}});
                }
            }
            QVERIFY(wait(s, [&] { return s.download(lastId)->doneBytes == marker; }));
            check();
        }
    }

    // A big folder download finishing one file at a time: each event costs
    // about as much as one download, not the whole list.
    void bigFolderEvents()
    {
        constexpr int Files = 20000;
        FakeDaemon d;
        d.on("daemon.status", [](const QJsonValue &, bool &) { return statusJson(); });
        d.on("daemon.subscribe", [](const QJsonValue &, bool &) { return QJsonValue(true); });
        d.on("uploads.list", [](const QJsonValue &, bool &) { return QJsonObject{}; });
        d.on("downloads.getSettings", [](const QJsonValue &, bool &) { return QJsonObject{}; });
        QJsonArray list;
        for (qint64 id = 1; id <= Files; ++id) {
            QJsonObject o = download(id, 7, u"f%1"_s.arg(id), u"queued"_s, 10, 0, id);
            o.insert("hash", QString::number(id).rightJustified(64, u'0'));
            list.append(o);
        }
        const QJsonArray groups{QJsonObject{{"id", 7}, {"name", "Big"}, {"dir", "/dl"}}};
        d.on("downloads.list", [&](const QJsonValue &, bool &) {
            return QJsonObject{{"downloads", list}, {"groups", groups}};
        });
        QVERIFY(d.listen());

        DaemonClient c;
        c.setProfile(ConnectionProfile::makeLocal(d.name()));
        TransfersService s(&c);
        DownloadsModel model(&s);
        DownloadNotices notices(&s);
        c.start();
        QVERIFY(waitForBulk([&] { return s.isLoaded(); }, 20000));
        QCOMPARE(s.downloads().size(), Files);

        QElapsedTimer timer;
        timer.start();
        for (const QJsonValue &v : std::as_const(list)) {
            QJsonObject o = v.toObject();
            o.insert("state", "completed");
            d.notifyAll("download.state", o);
        }
        QVERIFY(waitForBulk([&] { return s.finishedCount() == Files; }, 120000));
        const qint64 ms = timer.elapsed();
        qInfo("%d state events took %lld ms", Files, ms);
        const QModelIndex gi = model.indexOfGroup(7);
        QCOMPARE(model.groupTotals(gi)->completed, Files);
        // Recounting the list on each event took minutes; now it's seconds
        // even in a debug build.
        QVERIFY2(ms < 30000, qPrintable(u"%1 ms"_s.arg(ms)));
    }

    // Lost events reload the list: a gap in the seqs of download.state, a
    // page newer than the last event, or daemon.eventsDropped.
    void lostEvents()
    {
        FakeDaemon d;
        d.on("daemon.status", [](const QJsonValue &, bool &) { return statusJson(); });
        d.on("daemon.subscribe", [](const QJsonValue &, bool &) { return QJsonValue(true); });
        d.on("uploads.list", [](const QJsonValue &, bool &) { return QJsonObject{}; });
        d.on("downloads.getSettings", [](const QJsonValue &, bool &) { return QJsonObject{}; });
        QJsonArray list;
        for (int i = 1; i <= 3; ++i)
            list.append(download(i, 0, u"f%1"_s.arg(i), u"queued"_s, 10, 0, i));
        qint64 seq = 10;
        d.on("downloads.list", [&](const QJsonValue &, bool &) {
            return QJsonObject{{"downloads", list}, {"groups", QJsonArray()}, {"total", list.size()},
                               {"revision", 1},     {"seq", seq}};
        });
        QVERIFY(d.listen());
        // Changes a download in the daemon; its event arrives if sent.
        auto change = [&](qint64 id, const QString &st, bool sent) {
            QJsonObject o = download(id, 0, u"f%1"_s.arg(id), st, 10, 0, id);
            list[id - 1] = o;
            o.insert("seq", ++seq);
            if (sent)
                d.notifyAll("download.state", o);
        };
        const auto lists = [&] { return d.callCount(u"downloads.list"_s); };

        DaemonClient c;
        c.setProfile(ConnectionProfile::makeLocal(d.name()));
        TransfersService s(&c);
        c.start();
        QVERIFY(wait(s, [&] { return s.isLoaded(); }));
        QCOMPARE(lists(), 1);

        // In order: applied as they come. Then a gap: load again.
        change(1, u"active"_s, true);
        change(2, u"paused"_s, false);
        change(3, u"paused"_s, true);
        QTRY_COMPARE(s.download(2)->state, u"paused"_s);
        QCOMPARE(s.download(1)->state, u"active"_s);
        QCOMPARE(s.download(3)->state, u"paused"_s);
        QCOMPARE(lists(), 2);

        // A page newer than the last event: once more.
        change(1, u"paused"_s, false);
        d.notifyAll("download.listChanged", QJsonObject());
        QTRY_COMPARE(lists(), 4);
        QTRY_COMPARE(s.download(1)->state, u"paused"_s);

        // Events dropped on other topics don't matter here.
        d.notifyAll("daemon.eventsDropped", QJsonObject{{"topics", QJsonArray{"friend"}}});
        change(3, u"queued"_s, true);
        QTRY_COMPARE(s.download(3)->state, u"queued"_s);
        QCOMPARE(lists(), 4);

        // Dropped download events: everything loads again.
        const int uploads = d.callCount(u"uploads.list"_s);
        change(2, u"queued"_s, false);
        d.notifyAll("daemon.eventsDropped", QJsonObject{{"topics", QJsonArray{"download", "friend"}}});
        QTRY_COMPARE(s.download(2)->state, u"queued"_s);
        QTRY_VERIFY(d.callCount(u"uploads.list"_s) > uploads);
    }

    // Bob downloads Alice's files through the GUI's service: a file, a
    // folder, pause, resume and cancel; Alice sees the uploads.
    void endToEnd()
    {
        if (DaemonProcess::executable().isEmpty())
            QSKIP("set RELVIA_DAEMON to a relviad binary to run end-to-end tests");
        DaemonProcess alice, bob;
        QVERIFY(alice.start());
        QVERIFY(bob.start());
        const auto aId = alice.call(u"identity.get"_s);
        const auto bId = bob.call(u"identity.get"_s);
        QVERIFY(aId && bId);
        const QString aliceId = aId->toObject().value("id"_L1).toString();
        QVERIFY(alice.call(u"friends.add"_s, QJsonObject{{u"code"_s, bId->toObject().value("friendCode"_L1)}}));
        QVERIFY(bob.call(u"friends.add"_s, QJsonObject{{u"code"_s, aId->toObject().value("friendCode"_L1)}}));

        QTemporaryDir films;
        QByteArray big(3 * 1024 * 1024 + 123, Qt::Uninitialized);
        for (qsizetype i = 0; i < big.size(); ++i)
            big[i] = char((i * 7919) >> 3);
        writeFile(films.filePath(u"big.bin"_s), big);
        writeFile(films.filePath(u"Docs/a.txt"_s), "alpha");
        writeFile(films.filePath(u"Docs/sub/b.txt"_s), "beta");
        QVERIFY(alice.call(u"shares.add"_s, QJsonObject{{u"path"_s, QDir::toNativeSeparators(films.path())},
                                                        {u"name"_s, u"Films"_s}}));

        TransfersService bobT(bob.local.get());
        TransfersService aliceT(alice.local.get());
        FileListService lists(bob.local.get());
        DownloadsModel model(&bobT);
        FriendsService bobFriends(bob.local.get());
        QVERIFY(wait(bobT, [&] { return bobT.isLoaded() && bobT.hasSettings() && aliceT.isLoaded(); }));

        // Downloads go to a temporary folder, not ~/Downloads/Relvia.
        QTemporaryDir dl;
        const QString dlDir = QDir::toNativeSeparators(dl.path());
        QCOMPARE(run([&](auto done) { bobT.setSettings({.dir = dlDir, .shareDownloads = false, .maxActive = 2}, nullptr, done); }), QString());
        QCOMPARE(bobT.settings().dir, dlDir);
        QCOMPARE(bobT.settings().maxActive, 2);

        // Wait for Alice's list, then find big.bin.
        std::optional<BrowseListing> top;
        QVERIFY(QTest::qWaitFor(
            [&] {
                bool done = false;
                lists.browse(aliceId, 0, {}, nullptr, [&](const BrowseListing &l) {
                    if (!l.folders.isEmpty())
                        top = l;
                    done = true;
                }, [&](const RpcError &) { done = true; });
                (void)QTest::qWaitFor([&] { return done; }, 5000);
                return top.has_value();
            },
            30000));
        const qint64 shareId = top->folders[0].shareId;
        std::optional<BrowseListing> root;
        QVERIFY(QTest::qWaitFor(
            [&] {
                bool done = false;
                lists.browse(aliceId, shareId, {}, nullptr, [&](const BrowseListing &l) {
                    if (l.files.size() == 1)
                        root = l;
                    done = true;
                }, [&](const RpcError &) { done = true; });
                (void)QTest::qWaitFor([&] { return done; }, 5000);
                return root.has_value();
            },
            30000));
        const BrowseFile file = root->files[0];
        QCOMPARE(file.name, u"big.bin"_s);

        // A file.
        std::optional<Download> added;
        QString err = run([&](auto done) {
            bobT.addFile(aliceId, file.hash, file.size, file.name, {}, nullptr,
                         [&, done](const Download *d, const RpcError *e) {
                             if (d)
                                 added = *d;
                             done(e);
                         });
        });
        QCOMPARE(err, QString());
        QVERIFY(added);
        QVERIFY(wait(bobT, [&] {
            const Download *d = bobT.download(added->id);
            return d && d->isCompleted();
        }));
        const Download *done = bobT.download(added->id);
        QCOMPARE(readFile(done->path), big);
        QCOMPARE(model.data(model.indexOfDownload(added->id).siblingAtColumn(DownloadsModel::StatusColumn))
                     .toString(),
                 u"Completed"_s);
        QVERIFY(!bobT.unfinished(file.hash, file.size));
        // Alice sees the upload.
        QVERIFY(wait(aliceT, [&] {
            return !aliceT.uploads().isEmpty() && aliceT.uploads().first().name == u"big.bin"_s;
        }));
        QCOMPARE(aliceT.uploads().first().friendId, bId->toObject().value("id"_L1).toString());

        // Its detail: every cell done, by Alice.
        std::optional<DownloadDetail> detail;
        err = run([&](auto done) {
            bobT.detail(added->id, 3, nullptr, [&, done](const DownloadDetail *d, const RpcError *e) {
                if (d)
                    detail = *d;
                done(e);
            });
        });
        QCOMPARE(err, QString());
        QVERIFY(detail && detail->download.isCompleted());
        QCOMPARE(detail->map.size(), 3);
        for (char c : detail->map)
            QVERIFY(quint8(c) >= DownloadDetail::Done);

        // Speed limits: overall ones in the settings, per friend with the friend.
        QCOMPARE(run([&](auto done) {
                     aliceT.setSettings({.uploadLimit = 5 << 20, .uploadSlots = 8}, nullptr, done);
                 }),
                 QString());
        QCOMPARE(aliceT.settings().uploadLimit, 5 << 20);
        QCOMPARE(aliceT.settings().uploadSlots, 8);
        QCOMPARE(aliceT.settings().downloadLimit, 0);
        QCOMPARE(run([&](auto done) { bobFriends.setLimits(aliceId, 0, 1 << 20, nullptr, done); }),
                 QString());
        QVERIFY(QTest::qWaitFor(
            [&] { return bobFriends.findFriend(aliceId)->downloadLimit == 1 << 20; }, 10000));
        QCOMPARE(bobFriends.findFriend(aliceId)->uploadLimit, 0);

        // A folder.
        std::optional<DownloadFolderAdded> folder;
        err = run([&](auto done) {
            bobT.addFolder(aliceId, shareId, u"Docs"_s, {}, nullptr,
                           [&, done](const DownloadFolderAdded *r, const RpcError *e) {
                               if (r)
                                   folder = *r;
                               done(e);
                           });
        });
        QCOMPARE(err, QString());
        QVERIFY(folder);
        QCOMPARE(folder->files, 2);
        QVERIFY(wait(bobT, [&] {
            const QModelIndex g = model.indexOfGroup(folder->group.id);
            return g.isValid() && model.data(g, DownloadsModel::StateRole).toString() == u"completed"_s;
        }));
        QCOMPARE(readFile(dl.filePath(u"Docs/sub/b.txt"_s)), QByteArray("beta"));
        QCOMPARE(readFile(dl.filePath(u"Docs/a.txt"_s)), QByteArray("alpha"));

        // Clear finished.
        QCOMPARE(run([&](auto done) { bobT.clearFinished(nullptr, done); }), QString());
        QVERIFY(wait(bobT, [&] { return model.rowCount() == 0; }));
        QVERIFY(QFileInfo::exists(dl.filePath(u"Docs/a.txt"_s))); // the files stay

        // Pause and cancel: Alice goes offline so the download waits.
        alice.local->setDaemonExecutable({}); // no relaunch
        QVERIFY(alice.call(u"daemon.shutdown"_s));
        // Shutting down takes a moment, and Alice serves until then.
        QVERIFY(QTest::qWaitFor([&] { return !bobFriends.findFriend(aliceId)->isOnline(); }, 20000));
        QTemporaryDir other;
        added.reset();
        err = run([&](auto done) {
            bobT.addFile(aliceId, file.hash, file.size, u"again.bin"_s,
                         QDir::toNativeSeparators(other.path()), nullptr,
                         [&, done](const Download *d, const RpcError *e) {
                             if (d)
                                 added = *d;
                             done(e);
                         });
        });
        QCOMPARE(err, QString());
        QVERIFY(added);
        QVERIFY(wait(bobT, [&] {
            const Download *d = bobT.download(added->id);
            return d && d->isQueued() && d->status == u"waiting"_s;
        }));
        QVERIFY(bobT.unfinished(file.hash, file.size));
        QCOMPARE(run([&](auto done) { bobT.pause({added->id}, {}, nullptr, done); }), QString());
        QVERIFY(wait(bobT, [&] { return bobT.download(added->id)->isPaused(); }));
        QCOMPARE(run([&](auto done) { bobT.resume({added->id}, {}, nullptr, done); }), QString());
        QVERIFY(wait(bobT, [&] { return bobT.download(added->id)->isQueued(); }));
        QVERIFY(!bobT.download(added->id)->sequential);
        QCOMPARE(run([&](auto done) { bobT.setSequential({added->id}, {}, true, nullptr, done); }),
                 QString());
        QVERIFY(wait(bobT, [&] { return bobT.download(added->id)->sequential; }));
        QCOMPARE(run([&](auto done) { bobT.cancel({added->id}, {}, false, nullptr, done); }), QString());
        QVERIFY(wait(bobT, [&] { return bobT.downloads().isEmpty(); }));
        QVERIFY(!run([&](auto done) { bobT.pause({added->id}, {}, nullptr, done); }).isEmpty());
    }

    // A 2,000-file folder paused, resumed and switched to in-order through
    // the GUI's service: every download's state follows, however many
    // events that takes.
    void bigFolder()
    {
        if (DaemonProcess::executable().isEmpty())
            QSKIP("set RELVIA_DAEMON to a relviad binary to run end-to-end tests");
        DaemonProcess alice, bob;
        QVERIFY(alice.start());
        QVERIFY(bob.start());
        const auto aId = alice.call(u"identity.get"_s);
        const auto bId = bob.call(u"identity.get"_s);
        QVERIFY(aId && bId);
        const QString aliceId = aId->toObject().value("id"_L1).toString();
        QVERIFY(alice.call(u"friends.add"_s, QJsonObject{{u"code"_s, bId->toObject().value("friendCode"_L1)}}));
        QVERIFY(bob.call(u"friends.add"_s, QJsonObject{{u"code"_s, aId->toObject().value("friendCode"_L1)}}));

        constexpr int Files = 2000;
        QTemporaryDir music;
        for (int i = 0; i < Files; ++i)
            writeFile(music.filePath(u"Album/%1.txt"_s.arg(i, 4, 10, QChar(u'0'))), QByteArray::number(i));
        QVERIFY(alice.call(u"shares.add"_s, QJsonObject{{u"path"_s, QDir::toNativeSeparators(music.path())},
                                                        {u"name"_s, u"Music"_s}}));
        const auto friendOfBob = [&]() -> QJsonObject {
            const auto l = bob.call(u"friends.list"_s);
            for (const QJsonValue &f : l ? l->toArray() : QJsonArray()) {
                if (f.toObject().value("id"_L1).toString() == aliceId)
                    return f.toObject();
            }
            return {};
        };
        QVERIFY(QTest::qWaitFor(
            [&] {
                const QJsonObject f = friendOfBob();
                return f.value("listState"_L1).toString() == u"synced"_s
                       && f.value("sharedFiles"_L1).toInteger() == Files;
            },
            60000));
        const auto top = bob.call(u"browse.list"_s, QJsonObject{{u"friend"_s, aliceId}});
        QVERIFY(top);
        const qint64 shareId =
            top->toObject().value("folders"_L1).toArray().first().toObject().value("shareId"_L1).toInteger();

        // Alice goes offline, so the downloads wait.
        alice.local->setDaemonExecutable({}); // no relaunch
        QVERIFY(alice.call(u"daemon.shutdown"_s));
        QVERIFY(QTest::qWaitFor([&] { return friendOfBob().value("state"_L1).toString() == u"offline"_s; },
                                20000));

        TransfersService bobT(bob.local.get());
        QVERIFY(wait(bobT, [&] { return bobT.isLoaded() && bobT.hasSettings(); }));
        QTemporaryDir dl;
        QCOMPARE(run([&](auto done) {
                     bobT.setSettings({.dir = QDir::toNativeSeparators(dl.path()), .shareDownloads = false},
                                      nullptr, done);
                 }),
                 QString());
        std::optional<DownloadFolderAdded> folder;
        QCOMPARE(run([&](auto done) {
                     bobT.addFolder(aliceId, shareId, u"Album"_s, {}, nullptr,
                                    [&, done](const DownloadFolderAdded *r, const RpcError *e) {
                                        if (r)
                                            folder = *r;
                                        done(e);
                                    });
                 }),
                 QString());
        QVERIFY(folder);
        QCOMPARE(folder->files, Files);
        const auto all = [&](auto pred) {
            return bobT.downloads().size() == Files && std::ranges::all_of(bobT.downloads(), pred);
        };
        QVERIFY(wait(bobT, [&] { return all([](const Download &d) { return d.isQueued(); }); }));

        // The GUI thread is busy for a moment (a big repaint, say) just as
        // the events come, so they pile up on the daemon's side. (On
        // Windows the pipe is read on another thread meanwhile.)
        bool busy = false;
        QObject scope; // goes before busy does
        connect(bob.local->rpc(), &JsonRpcConnection::notificationReceived, &scope,
                [&busy](const QString &method, const QJsonValue &) {
                    if (busy && method != "download.progress"_L1) {
                        busy = false;
                        QThread::msleep(2000);
                    }
                });

        const QList<qint64> group{folder->group.id};
        busy = true;
        QCOMPARE(run([&](auto done) { bobT.pause({}, group, nullptr, done); }), QString());
        QVERIFY(wait(bobT, [&] { return all([](const Download &d) { return d.isPaused(); }); }));
        busy = true;
        QCOMPARE(run([&](auto done) { bobT.resume({}, group, nullptr, done); }), QString());
        QVERIFY(wait(bobT, [&] { return all([](const Download &d) { return d.isQueued(); }); }));
        busy = true;
        QCOMPARE(run([&](auto done) { bobT.setSequential({}, group, true, nullptr, done); }), QString());
        QVERIFY(wait(bobT, [&] { return all([](const Download &d) { return d.sequential; }); }));
    }
};

QTEST_MAIN(TestTransfers)
#include "tst_transfers.moc"
