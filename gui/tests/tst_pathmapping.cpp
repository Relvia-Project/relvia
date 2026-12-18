// SPDX-License-Identifier: GPL-3.0-or-later
#include "client/PathMapping.h"

#include <QTest>

using namespace Qt::StringLiterals;

class TestPathMapping : public QObject
{
    Q_OBJECT

private Q_SLOTS:
    void linuxDaemonToWindows()
    {
        const PathMapper m({{u"/volume1/media"_s, u"Z:\\media"_s, true},
                            {u"/volume1/media/Movies"_s, u"\\\\nas\\movies"_s, true},
                            {u"/volume1/off"_s, u"Y:\\"_s, false}},
                           false, true);
        QCOMPARE(m.toLocal(u"/volume1/media/Music/a.flac"_s), u"Z:\\media\\Music\\a.flac"_s);
        QCOMPARE(m.toLocal(u"/volume1/media"_s), u"Z:\\media"_s);
        QCOMPARE(m.toLocal(u"/volume1/media/"_s), u"Z:\\media"_s);
        // Longest rule wins.
        QCOMPARE(m.toLocal(u"/volume1/media/Movies/x.mkv"_s), u"\\\\nas\\movies\\x.mkv"_s);
        // Whole components only.
        QCOMPARE(m.toLocal(u"/volume1/media2/x"_s), std::nullopt);
        // A Linux daemon is case-sensitive.
        QCOMPARE(m.toLocal(u"/Volume1/media/x"_s), std::nullopt);
        // Disabled rules don't apply; relative paths never map.
        QCOMPARE(m.toLocal(u"/volume1/off/x"_s), std::nullopt);
        QCOMPARE(m.toLocal(u"volume1/media/x"_s), std::nullopt);
        QCOMPARE(m.toLocal(u"/volume1/media/../etc"_s), std::nullopt);

        // Reverse: local side is Windows, so case and separators are loose.
        QCOMPARE(m.toDaemon(u"z:/MEDIA/Music"_s), u"/volume1/media/Music"_s);
        QCOMPARE(m.toDaemon(u"\\\\NAS\\Movies\\x.mkv"_s), u"/volume1/media/Movies/x.mkv"_s);
        QCOMPARE(m.toDaemon(u"Z:\\media2"_s), std::nullopt);
        QCOMPARE(m.toDaemon(u"C:\\Users"_s), std::nullopt);
    }

    void windowsDaemonToLinux()
    {
        const PathMapper m({{u"D:\\Shared"_s, u"/mnt/pc/shared"_s, true}}, true, false);
        QCOMPARE(m.toLocal(u"d:\\shared\\Sub\\f.txt"_s), u"/mnt/pc/shared/Sub/f.txt"_s);
        QCOMPARE(m.toLocal(u"D:/Shared/f.txt"_s), u"/mnt/pc/shared/f.txt"_s);
        QCOMPARE(m.toLocal(u"E:\\Shared"_s), std::nullopt);
        QCOMPARE(m.toDaemon(u"/mnt/pc/shared/a/b"_s), u"D:\\Shared\\a\\b"_s);
        // Linux local side is case-sensitive.
        QCOMPARE(m.toDaemon(u"/mnt/PC/shared"_s), std::nullopt);
    }

    void driveRootAndUnc()
    {
        const PathMapper m({{u"/srv"_s, u"S:\\"_s, true}}, false, true);
        QCOMPARE(m.toLocal(u"/srv/a"_s), u"S:\\a"_s);
        QCOMPARE(m.toLocal(u"/srv"_s), u"S:\\"_s);
        QCOMPARE(m.toDaemon(u"S:"_s), u"/srv"_s);
        QVERIFY(!PathMapper::parse(u"\\\\server"_s, true).isValid());
        QVERIFY(!PathMapper::parse(u"C:relative"_s, true).isValid());
    }

    void unicodeNormalization()
    {
        const QString nfc = u"/m/Caf\u00e9"_s;
        const QString nfd = u"/m/Cafe\u0301"_s;
        const PathMapper m({{nfc, u"/local/cafe"_s, true}}, false, false);
        QCOMPARE(m.toLocal(nfd + u"/x"_s), u"/local/cafe/x"_s);
    }

    void identity()
    {
        const PathMapper m = PathMapper::identity();
        QVERIFY(m.isIdentity());
        QCOMPARE(m.toLocal(u"C:\\x"_s), u"C:\\x"_s);
        QCOMPARE(m.toDaemon(u"/x"_s), u"/x"_s);
        QCOMPARE(PathMapper().toLocal(u"/x"_s), std::nullopt);
    }

    void suggestRoot()
    {
        QCOMPARE(PathMapper::suggestRoot(u"/volume1/media/x.mkv"_s, false), u"/volume1"_s);
        QCOMPARE(PathMapper::suggestRoot(u"D:\\a\\b"_s, true), u"D:\\a"_s);
        QCOMPARE(PathMapper::suggestRoot(u"\\\\nas\\share\\a\\b"_s, true), u"\\\\nas\\share"_s);
    }

    void json()
    {
        const QList<PathMapping> in{{u"/a"_s, u"Z:\\a"_s, true}, {u"/b"_s, u"/mnt/b"_s, false}};
        QCOMPARE(pathMappingsFromJson(pathMappingsToJson(in)), in);
        QVERIFY(pathMappingsFromJson(u"garbage"_s).isEmpty());
    }

    void compare()
    {
        const QList<MappingEntry> d{{u"a.mkv"_s, false, 10}, {u"Sub"_s, true, 0}};
        QCOMPARE(compareListings(d, d, true, false), MappingCheck::Ok);
        QCOMPARE(compareListings(d, d, false, false), MappingCheck::NotFound);
        QCOMPARE(compareListings(d, {{u"a.mkv"_s, false, 10}}, true, false), MappingCheck::Partial);
        QCOMPARE(compareListings(d, {{u"a.mkv"_s, false, 11}}, true, false), MappingCheck::Mismatch);
        QCOMPARE(compareListings(d, {{u"other"_s, false, 1}}, true, false), MappingCheck::Mismatch);
        // Case only matters when the daemon is case-sensitive.
        const QList<MappingEntry> upper{{u"A.MKV"_s, false, 10}, {u"SUB"_s, true, 0}};
        QCOMPARE(compareListings(d, upper, true, true), MappingCheck::Ok);
        QCOMPARE(compareListings(d, upper, true, false), MappingCheck::Mismatch);
        QCOMPARE(compareListings({}, {}, true, false), MappingCheck::Ok);
    }
};

QTEST_GUILESS_MAIN(TestPathMapping)
#include "tst_pathmapping.moc"
