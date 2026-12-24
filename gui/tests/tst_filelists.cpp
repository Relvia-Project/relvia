// SPDX-License-Identifier: GPL-3.0-or-later
#include "DaemonProcess.h"
#include "FakeDaemon.h"
#include "client/FileLists.h"
#include "client/FriendsService.h"
#include "models/FriendsModel.h"
#include "models/SearchModel.h"
#include "models/StatusIcon.h"
#include "models/SteadySortProxy.h"

#include <QAbstractItemModelTester>
#include <QDir>
#include <QFile>
#include <QFileInfo>
#include <QJsonArray>
#include <QJsonObject>
#include <QSignalSpy>
#include <QTemporaryDir>
#include <QTest>

using namespace Qt::StringLiterals;

namespace {

void writeFile(const QString &path, const QByteArray &data)
{
    QDir().mkpath(QFileInfo(path).absolutePath());
    QFile f(path);
    QVERIFY(f.open(QIODevice::WriteOnly));
    f.write(data);
}

QJsonObject location(const QString &friendId, const QString &path, const QString &name, bool online)
{
    return QJsonObject{{u"friend"_s, friendId}, {u"shareId"_s, 1},        {u"shareName"_s, u"Films"_s},
                       {u"path"_s, path},       {u"name"_s, name},        {u"online"_s, online},
                       {u"modTime"_s, u"2026-01-02T03:04:05Z"_s}};
}

std::optional<BrowseListing> browse(FileListService &s, const QString &friendId, qint64 share,
                                    const QString &path)
{
    std::optional<BrowseListing> out;
    bool done = false;
    s.browse(
        friendId, share, path, nullptr,
        [&](const BrowseListing &l) {
            out = l;
            done = true;
        },
        [&](const RpcError &) { done = true; });
    (void)QTest::qWaitFor([&] { return done; }, 10000);
    return out;
}

std::optional<BrowseListing> browseOwn(FileListService &s, const QString &asFriend, qint64 share,
                                       const QString &path)
{
    std::optional<BrowseListing> out;
    bool done = false;
    s.browseOwn(
        asFriend, share, path, nullptr,
        [&](const BrowseListing &l) {
            out = l;
            done = true;
        },
        [&](const RpcError &) { done = true; });
    (void)QTest::qWaitFor([&] { return done; }, 10000);
    return out;
}

std::optional<SearchResults> search(FileListService &s, const SearchParams &p)
{
    std::optional<SearchResults> out;
    bool done = false;
    s.search(
        p, nullptr,
        [&](const SearchResults &r) {
            out = r;
            done = true;
        },
        [&](const RpcError &) { done = true; });
    (void)QTest::qWaitFor([&] { return done; }, 10000);
    return out;
}

} // namespace

class TestFileLists : public QObject
{
    Q_OBJECT

private Q_SLOTS:
    void parseJson()
    {
        const BrowseListing l = BrowseListing::fromJson(QJsonObject{
            {u"friend"_s, u"abc"_s},
            {u"shareId"_s, 3},
            {u"shareName"_s, u"Films"_s},
            {u"path"_s, u"Sci-Fi"_s},
            {u"online"_s, true},
            {u"folders"_s, QJsonArray{QJsonObject{{u"shareId"_s, 3}, {u"name"_s, u"Deep"_s},
                                                  {u"files"_s, 2}, {u"bytes"_s, 5000000000LL},
                                                  {u"hasFolders"_s, true}}}},
            {u"files"_s, QJsonArray{QJsonObject{{u"name"_s, u"Alien.mkv"_s}, {u"size"_s, 7},
                                                {u"modTime"_s, u"2026-01-02T03:04:05Z"_s},
                                                {u"hash"_s, u"00ff"_s}, {u"kind"_s, u"video"_s},
                                                {u"have"_s, QJsonObject{{u"shareId"_s, 9},
                                                                        {u"shareName"_s, u"Mine"_s},
                                                                        {u"path"_s, u"old/a.mkv"_s}}}}}},
        });
        QCOMPARE(l.shareId, 3);
        QVERIFY(l.online);
        QCOMPARE(l.folders.size(), 1);
        QCOMPARE(l.folders[0].bytes, 5000000000LL);
        QVERIFY(l.folders[0].hasFolders);
        QCOMPARE(l.files[0].modTime, QDateTime(QDate(2026, 1, 2), QTime(3, 4, 5), QTimeZone::UTC));
        QCOMPARE(FileKinds::label(l.files[0].kind), u"Video"_s);
        QVERIFY(l.files[0].have.isValid());
        QCOMPARE(l.files[0].have.shareId, 9);
        QCOMPARE(l.files[0].have.displayPath(), u"Mine/old/a.mkv"_s);
        QVERIFY(!BrowseFile::fromJson(QJsonObject{{u"name"_s, u"x"_s}}).have.isValid());

        SearchParams p;
        p.text = u"x"_s;
        QCOMPARE(p.toJson(), (QJsonObject{{u"text"_s, u"x"_s}, {u"limit"_s, 200}}));
        p.kinds = {u"video"_s};
        p.minSize = 10;
        p.onlineOnly = true;
        QCOMPARE(p.toJson().value(u"kinds"_s).toArray().size(), 1);
        QCOMPARE(p.toJson().value(u"minSize"_s).toInteger(), 10);
        QVERIFY(p.toJson().value(u"onlineOnly"_s).toBool());
        QVERIFY(!p.toJson().contains(u"maxSize"_s));
    }

    // Models return dots for every painted row: the same colour and size
    // gives the same icon instead of drawing a new one.
    void dotsAreShared()
    {
        const QIcon a = StatusIcon::dot(StatusIcon::online());
        QCOMPARE(StatusIcon::dot(StatusIcon::online()).cacheKey(), a.cacheKey());
        QVERIFY(StatusIcon::dot(StatusIcon::online(), 14).cacheKey() != a.cacheKey());
        QVERIFY(StatusIcon::dot(StatusIcon::pending()).cacheKey() != a.cacheKey());
        QVERIFY(!a.pixmap(10, 10).isNull());
    }

    void searchModel()
    {
        const SearchResults res = SearchResults::fromJson(QJsonObject{
            {u"total"_s, 2},
            {u"totalFiles"_s, 3},
            {u"results"_s,
             QJsonArray{
                 QJsonObject{{u"hash"_s, u"aa"_s}, {u"size"_s, 100}, {u"name"_s, u"Film.mkv"_s},
                             {u"kind"_s, u"video"_s}, {u"sources"_s, 2}, {u"online"_s, 1},
                             {u"copies"_s, 2},
                             {u"locations"_s,
                              QJsonArray{location(u"f1"_s, u"Sci-Fi"_s, u"Film.mkv"_s, true),
                                         location(u"f2"_s, u""_s, u"film copy.mkv"_s, false)}}},
                 QJsonObject{{u"hash"_s, u"bb"_s}, {u"size"_s, 5}, {u"name"_s, u"notes.txt"_s},
                             {u"kind"_s, u"document"_s}, {u"sources"_s, 1}, {u"online"_s, 0},
                             {u"copies"_s, 1},
                             {u"locations"_s, QJsonArray{location(u"f2"_s, u"Docs"_s, u"notes.txt"_s, false)}},
                             {u"have"_s, QJsonObject{{u"shareId"_s, 4}, {u"shareName"_s, u"Docs"_s},
                                                     {u"path"_s, u"notes.txt"_s}}}},
             }},
        });
        SearchModel m;
        m.setResults(res);
        QCOMPARE(m.rowCount(), 2);
        const QModelIndex film = m.index(0, 0);
        QCOMPARE(m.rowCount(film), 2); // two copies
        QCOMPARE(m.rowCount(m.index(1, 0)), 0); // a single copy has no children
        QCOMPARE(m.data(m.index(0, SearchModel::SourcesColumn)).toString(), u"2 friends, 1 online"_s);
        QCOMPARE(m.data(m.index(0, SearchModel::FolderColumn)).toString(), u"2 copies"_s);
        QCOMPARE(m.data(m.index(1, SearchModel::FolderColumn)).toString(), u"Films/Docs"_s);
        QCOMPARE(m.data(m.index(1, SearchModel::TypeColumn)).toString(), u"Document"_s);
        QVERIFY(m.data(m.index(1, SearchModel::SourcesColumn)).toString().endsWith(u"(offline)"_s));

        const QModelIndex copy = m.index(1, SearchModel::FolderColumn, film);
        QCOMPARE(m.parent(copy), film);
        QCOMPARE(m.data(copy).toString(), u"Films"_s);
        QCOMPARE(m.data(m.index(1, SearchModel::NameColumn, film)).toString(), u"film copy.mkv"_s);
        QCOMPARE(m.locationAt(copy)->friendId, u"f2"_s);
        QCOMPARE(m.locationAt(film)->friendId, u"f1"_s); // the best copy
        QCOMPARE(m.resultAt(copy)->hash, u"aa"_s);
        QVERIFY(!m.data(copy, SearchModel::IsResultRole).toBool());
        QCOMPARE(m.indexOfHash(u"bb"_s).row(), 1);

        // Files we already have are coloured, with a tooltip saying where.
        QVERIFY(!m.data(film, Qt::ForegroundRole).isValid());
        QVERIFY(!m.data(copy, Qt::ForegroundRole).isValid());
        QCOMPARE(m.data(m.index(1, SearchModel::SizeColumn), Qt::ForegroundRole).value<QColor>(),
                 StatusIcon::alreadyHave());
        QCOMPARE(m.data(m.index(1, SearchModel::NameColumn), Qt::ToolTipRole).toString(),
                 u"You already have this file: Docs/notes.txt"_s);
        QVERIFY(m.data(m.index(0, SearchModel::SizeColumn), SearchModel::SortRole).toLongLong() == 100);

        // Each painted cell asks for its colour; the mark provider is asked
        // once per result until marks change.
        int asked = 0;
        m.setMarkProvider([&](const SearchResult &) {
            ++asked;
            return SearchModel::Mark{SearchModel::Mark::Downloading, u"Downloading: 50%"_s};
        });
        for (int pass = 0; pass < 2; ++pass)
            for (int col = 0; col < SearchModel::ColumnCount; ++col) {
                (void)m.data(m.index(0, col), Qt::ForegroundRole);
                (void)m.data(m.index(0, col, film), Qt::ForegroundRole);
            }
        QCOMPARE(asked, 1);
        QCOMPARE(m.data(film, Qt::ToolTipRole).toString().section(u'\n', 0, 0), u"Downloading: 50%"_s);
        QCOMPARE(asked, 1);
        m.refreshMarks();
        QCOMPARE(m.data(film, Qt::ForegroundRole).value<QColor>(), StatusIcon::downloading());
        QCOMPARE(asked, 2);
        m.setResults(res);
        (void)m.data(m.index(1, 0), Qt::ForegroundRole);
        QCOMPARE(asked, 3);
        m.clear();
        QCOMPARE(m.rowCount(), 0);
    }

    // The same search again, as friends come online: results and copies keep
    // their places, whatever order the daemon returns them in.
    void searchRefreshKeepsOrder()
    {
        const auto result = [](const QString &hash, int online, const QStringList &friends) {
            SearchResult r;
            r.hash = r.name = hash;
            r.sources = r.copies = int(friends.size());
            r.online = online;
            for (const QString &f : friends) {
                SearchLocation l;
                l.friendId = f;
                l.name = hash;
                r.locations.append(l);
            }
            return r;
        };
        SearchModel m;
        QAbstractItemModelTester tester(&m, QAbstractItemModelTester::FailureReportingMode::QtTest);
        SteadySortProxy proxy;
        proxy.setSortRole(SearchModel::SortRole);
        proxy.setSourceModel(&m);
        const auto shown = [&proxy] {
            QStringList out;
            for (int i = 0; i < proxy.rowCount(); ++i) {
                const QModelIndex p = proxy.index(i, 0);
                out << p.data().toString();
                for (int c = 0; c < proxy.rowCount(p); ++c)
                    out << u"-"_s + proxy.index(c, SearchModel::SourcesColumn, p).data().toString().left(2);
            }
            return out;
        };
        const QString f1 = u"f1"_s, f2 = u"f2"_s, f3 = u"f3"_s;
        m.setResults({{result(u"a"_s, 0, {f1}), result(u"b"_s, 1, {f1, f2}), result(u"c"_s, 2, {f1, f2})}, 3});
        proxy.sort(SearchModel::SourcesColumn, Qt::DescendingOrder);
        QCOMPARE(shown().first(), u"c"_s);
        proxy.sort(-1);
        const QStringList before{u"a"_s, u"b"_s, u"-f1"_s, u"-f2"_s, u"c"_s, u"-f1"_s, u"-f2"_s};
        QCOMPARE(shown(), before);
        const QPersistentModelIndex copy = m.index(1, 0, m.index(2, 0));

        QVERIFY(m.updateResults({{result(u"c"_s, 0, {f2, f1}), result(u"b"_s, 2, {f2, f1}), result(u"a"_s, 1, {f1})}, 3}));
        QCOMPARE(shown(), before);
        QCOMPARE(m.resultAt(m.index(1, 0))->online, 2);

        // One gone, and one with another copy.
        QVERIFY(m.updateResults({{result(u"c"_s, 0, {f2, f1}), result(u"b"_s, 2, {f3, f2, f1})}, 2}));
        QCOMPARE(shown(), (QStringList{u"b"_s, u"-f1"_s, u"-f2"_s, u"-f3"_s, u"c"_s, u"-f1"_s, u"-f2"_s}));
        QVERIFY(copy.isValid());
        QCOMPARE(m.resultAt(copy)->hash, u"c"_s);
        QCOMPARE(m.parent(copy), m.index(1, 0));

        // Down to a single copy, which needs no row of its own.
        QVERIFY(m.updateResults({{result(u"c"_s, 0, {f2, f1}), result(u"b"_s, 1, {f3})}, 2}));
        QCOMPARE(shown(), (QStringList{u"b"_s, u"c"_s, u"-f1"_s, u"-f2"_s}));

        // New results: the caller fills the list again.
        QVERIFY(!m.updateResults({{result(u"d"_s, 0, {f1})}, 1}));
        QCOMPARE(m.rowCount(), 2);
    }

    // Alice shares files; Bob browses and searches them through the GUI's
    // service, and sees changes arrive.
    // A big folder comes in pages, folders first: they're put together,
    // and started over if the friend's list changes meanwhile.
    void pagedBrowse()
    {
        FakeDaemon d;
        d.on("daemon.status", [](const QJsonValue &, bool &) {
            return QJsonObject{{"version", "9.9.9"}, {"apiVersion", 1}, {"pid", 1}, {"hostname", "nas"},
                               {"os", "linux"}, {"arch", "amd64"}, {"startedAt", "2026-12-17T10:00:00Z"},
                               {"dataDir", "/config"}, {"pathSeparator", "/"}};
        });
        d.on("daemon.subscribe", [](const QJsonValue &, bool &) { return QJsonValue(true); });
        QStringList folders{u"a"_s, u"b"_s}, files;
        for (int i = 0; i < 5; ++i)
            files.append(u"f%1"_s.arg(i));
        std::function<void(qint64 offset)> beforePage;
        d.on("browse.list", [&](const QJsonValue &p, bool &) {
            const qint64 offset = p.toObject().value("offset").toInteger();
            if (beforePage)
                beforePage(offset);
            QJsonArray fo, fi;
            for (qint64 i = offset; i < std::min<qint64>(offset + 3, folders.size() + files.size()); ++i) {
                if (i < folders.size())
                    fo.append(QJsonObject{{"shareId", 1}, {"name", folders[i]}});
                else
                    fi.append(QJsonObject{{"name", files[i - folders.size()]}, {"hash", "ab"}});
            }
            return QJsonObject{{"friend", "F1"}, {"shareId", 1}, {"path", "x"}, {"online", true},
                               {"folders", fo}, {"files", fi}, {"total", folders.size() + files.size()}};
        });
        QVERIFY(d.listen());
        DaemonClient c;
        c.setProfile(ConnectionProfile::makeLocal(d.name()));
        FileListService lists(&c);
        c.start();
        QVERIFY(QTest::qWaitFor([&] { return lists.isConnected(); }, 10000));

        auto l = browse(lists, u"F1"_s, 1, u"x"_s);
        QVERIFY(l);
        QCOMPARE(d.callCount(u"browse.list"_s), 3);
        QCOMPARE(l->folders.size(), 2);
        QCOMPARE(l->files.size(), 5);
        QCOMPARE(l->files.first().name, u"f0"_s);
        QCOMPARE(l->files.last().name, u"f4"_s);
        QCOMPARE(l->total, 7);
        QVERIFY(l->online);

        // The friend's list changes after the first page: start over.
        bool changed = false;
        beforePage = [&](qint64 offset) {
            if (offset == 3 && !changed) {
                changed = true;
                files.removeFirst();
                d.notifyAll("filelist.changed", QJsonObject{{"friend", "F1"}});
            }
        };
        l = browse(lists, u"F1"_s, 1, u"x"_s);
        QVERIFY(l);
        QCOMPARE(l->files.size(), 4);
        QCOMPARE(l->files.first().name, u"f1"_s);
        QCOMPARE(l->folders.size() + l->files.size(), l->total);
    }

    // Our own shares come from shares.browse, page by page like a
    // friend's, and only from a daemon that has it.
    void browseOwnPaged()
    {
        for (const bool has : {false, true}) {
            FakeDaemon d;
            d.on("daemon.status", [has](const QJsonValue &, bool &) {
                return QJsonObject{{"version", "9.9.9"}, {"apiVersion", 1}, {"pid", 1}, {"hostname", "nas"},
                                   {"os", "linux"}, {"arch", "amd64"}, {"startedAt", "2026-12-17T10:00:00Z"},
                                   {"dataDir", "/config"}, {"pathSeparator", "/"},
                                   {"features", has ? QJsonArray{"shares.browse"} : QJsonArray{}}};
            });
            d.on("daemon.subscribe", [](const QJsonValue &, bool &) { return QJsonValue(true); });
            QList<QJsonObject> asked;
            d.on("shares.browse", [&](const QJsonValue &p, bool &) {
                asked.append(p.toObject());
                const qint64 offset = p.toObject().value("offset").toInteger();
                QJsonArray fi;
                for (qint64 i = offset; i < std::min<qint64>(offset + 2, 3); ++i)
                    fi.append(QJsonObject{{"name", u"f%1"_s.arg(i)}, {"hash", "ab"}});
                return QJsonObject{{"friend", p.toObject().value("asFriend")}, {"shareId", 4}, {"path", "x"},
                                   {"shareName", "Films"}, {"files", fi}, {"folders", QJsonArray{}},
                                   {"total", 3}};
            });
            QVERIFY(d.listen());
            DaemonClient c;
            c.setProfile(ConnectionProfile::makeLocal(d.name()));
            FileListService lists(&c);
            QVERIFY(!lists.canBrowseOwn()); // not connected
            c.start();
            QVERIFY(QTest::qWaitFor([&] { return lists.isConnected(); }, 10000));
            QCOMPARE(lists.canBrowseOwn(), has);
            if (!has)
                continue;

            auto l = browseOwn(lists, u"F1"_s, 4, u"x"_s);
            QVERIFY(l);
            QCOMPARE(asked.size(), 2);
            QCOMPARE(asked[0], (QJsonObject{{"asFriend", "F1"}, {"shareId", 4}, {"path", "x"}}));
            QCOMPARE(asked[1].value("offset").toInteger(), 2);
            QCOMPARE(l->files.size(), 3);
            QCOMPARE(l->friendId, u"F1"_s);
            QCOMPARE(l->shareName, u"Films"_s);
            QCOMPARE(d.callCount(u"browse.list"_s), 0);

            // All of them: no asFriend, and the top has no share or path.
            asked.clear();
            QVERIFY(browseOwn(lists, {}, 0, {}));
            QCOMPARE(asked[0], QJsonObject());
        }
    }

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

        FriendsService friends(bob.local.get());
        FileListService lists(bob.local.get());
        QSignalSpy changed(&lists, &FileListService::listChanged);
        QVERIFY(QTest::qWaitFor([&] { return friends.isLoaded() && lists.isConnected(); }, 10000));

        QTemporaryDir films;
        writeFile(films.filePath(u"The.Avengers.2012.1080p.mkv"_s), "avengers");
        writeFile(films.filePath(u"Sci-Fi/Alien (1979).mkv"_s), "alien");
        QVERIFY(alice.call(u"shares.add"_s, QJsonObject{{u"path"_s, QDir::toNativeSeparators(films.path())},
                                                        {u"name"_s, u"Films"_s}}));

        QVERIFY(QTest::qWaitFor(
            [&] {
                const Friend *f = friends.findFriend(aliceId);
                return f && f->isOnline() && f->listState == u"synced"_s && f->sharedFiles == 2;
            },
            20000));
        QVERIFY(!changed.isEmpty());
        QCOMPARE(changed.last().first().toString(), aliceId);
        QCOMPARE(FriendsModel::sharedText(*friends.findFriend(aliceId)), u"2 files, 13 bytes"_s);

        // Bob has a renamed copy of Alien in a share no friend sees.
        QTemporaryDir mine;
        writeFile(mine.filePath(u"old/alien copy.mkv"_s), "alien");
        QVERIFY(bob.call(u"shares.add"_s, QJsonObject{{u"path"_s, QDir::toNativeSeparators(mine.path())},
                                                      {u"name"_s, u"Mine"_s},
                                                      {u"allFriends"_s, false}}));

        const auto top = browse(lists, aliceId, 0, {});
        QVERIFY(top);
        QCOMPARE(top->folders.size(), 1);
        QCOMPARE(top->folders[0].name, u"Films"_s);
        QVERIFY(top->folders[0].hasFolders);
        const auto sci = browse(lists, aliceId, top->folders[0].shareId, u"Sci-Fi"_s);
        QVERIFY(sci);
        QCOMPARE(sci->files.size(), 1);
        QCOMPARE(sci->files[0].name, u"Alien (1979).mkv"_s);
        QCOMPARE(sci->files[0].hash.size(), 64);
        QVERIFY(QTest::qWaitFor(
            [&] {
                const auto l = browse(lists, aliceId, top->folders[0].shareId, u"Sci-Fi"_s);
                return l && l->files.size() == 1 && l->files[0].have.isValid();
            },
            20000));
        QCOMPARE(browse(lists, aliceId, top->folders[0].shareId, u"Sci-Fi"_s)->files[0].have.displayPath(),
                 u"Mine/old/alien copy.mkv"_s);
        QVERIFY(!browse(lists, aliceId, top->folders[0].shareId, u"missing"_s));

        // Each sees their own shares: all of them, or as the other gets them.
        FileListService aliceLists(alice.local.get());
        QVERIFY(QTest::qWaitFor([&] { return aliceLists.isConnected(); }, 10000));
        QVERIFY(aliceLists.canBrowseOwn());
        const QString bobId = bId->toObject().value("id"_L1).toString();
        const auto own = browseOwn(aliceLists, bobId, 0, {});
        QVERIFY(own);
        QCOMPARE(own->folders.size(), 1);
        QCOMPARE(own->folders[0].name, u"Films"_s);
        QCOMPARE(own->folders[0].files, 2);
        const auto ownSci = browseOwn(aliceLists, bobId, own->folders[0].shareId, u"Sci-Fi"_s);
        QVERIFY(ownSci);
        QCOMPARE(ownSci->files.size(), 1);
        QCOMPARE(ownSci->files[0].hash, sci->files[0].hash);
        const auto bobAll = browseOwn(lists, {}, 0, {});
        QVERIFY(bobAll);
        QCOMPARE(bobAll->folders.size(), 1);
        QCOMPARE(bobAll->folders[0].name, u"Mine"_s);
        const auto bobAsAlice = browseOwn(lists, aliceId, 0, {});
        QVERIFY(bobAsAlice);
        QVERIFY(bobAsAlice->folders.isEmpty());

        SearchParams p;
        p.text = u"avngers"_s;
        auto res = search(lists, p);
        QVERIFY(res);
        QCOMPARE(res->results.size(), 1);
        QCOMPARE(res->results[0].name, u"The.Avengers.2012.1080p.mkv"_s);
        QCOMPARE(res->results[0].locations[0].friendId, aliceId);
        QVERIFY(!res->results[0].have.isValid());
        SearchModel model(&friends);
        model.setResults(*res);
        QCOMPARE(model.data(model.index(0, SearchModel::SourcesColumn)).toString(),
                 friends.findFriend(aliceId)->displayName());
        p.kinds = {u"audio"_s};
        res = search(lists, p);
        QVERIFY(res && res->results.isEmpty());

        // A new file reaches Bob.
        changed.clear();
        writeFile(films.filePath(u"Moon (2009).mkv"_s), "moon");
        QVERIFY(QTest::qWaitFor([&] { return friends.findFriend(aliceId)->sharedFiles == 3; }, 20000));
        SearchParams moon;
        moon.text = u"moon"_s;
        res = search(lists, moon);
        QVERIFY(res && res->results.size() == 1);
    }
};

QTEST_MAIN(TestFileLists) // the models use the palette
#include "tst_filelists.moc"
