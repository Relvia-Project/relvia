// SPDX-License-Identifier: GPL-3.0-or-later
#include "client/RunnableFile.h"

#include <QDir>
#include <QFile>
#include <QTemporaryDir>
#include <QTest>

using namespace Qt::StringLiterals;
using RunnableFile::Os;

class TestRunnableFile : public QObject
{
    Q_OBJECT

private Q_SLOTS:
    void byName_data()
    {
        QTest::addColumn<QString>("name");
        QTest::addColumn<int>("os");
        QTest::addColumn<bool>("runnable");
        const auto win = int(Os::Windows), mac = int(Os::MacOS), linux_ = int(Os::Linux);
        QTest::newRow("exe") << u"setup.exe"_s << win << true;
        QTest::newRow("EXE upper") << u"SETUP.EXE"_s << win << true;
        QTest::newRow("trailing dot") << u"setup.exe."_s << win << true;
        QTest::newRow("trailing dot space") << u"setup.exe . "_s << win << true;
        QTest::newRow("double ext") << u"invoice.pdf.scr"_s << win << true;
        QTest::newRow("lnk") << u"Photos.lnk"_s << win << true;
        QTest::newRow("appref-ms") << u"app.appref-ms"_s << win << true;
        QTest::newRow("ps1") << u"x.ps1"_s << win << true;
        QTest::newRow("msi") << u"x.msi"_s << win << true;
        QTest::newRow("in a folder") << u"C:/dl/Music/x.bat"_s << win << true;
        QTest::newRow("mp3") << u"song.mp3"_s << win << false;
        QTest::newRow("exe.txt") << u"setup.exe.txt"_s << win << false;
        QTest::newRow("no ext") << u"README"_s << win << false;
        QTest::newRow("dotfile") << u".exe"_s << win << false;
        QTest::newRow("desktop") << u"x.desktop"_s << linux_ << true;
        QTest::newRow("AppImage") << u"Tool.AppImage"_s << linux_ << true;
        QTest::newRow("sh") << u"install.sh"_s << linux_ << true;
        QTest::newRow("exe on linux") << u"setup.exe"_s << linux_ << false;
        QTest::newRow("command") << u"x.command"_s << mac << true;
        QTest::newRow("pkg") << u"x.pkg"_s << mac << true;
        QTest::newRow("jpg on mac") << u"x.jpg"_s << mac << false;
    }

    void byName()
    {
        QFETCH(QString, name);
        QFETCH(int, os);
        QFETCH(bool, runnable);
        QCOMPARE(RunnableFile::isRunnable(name, Os(os)), runnable);
    }

    void folders()
    {
        QTemporaryDir tmp;
        QVERIFY(tmp.isValid());
        const QString dir = tmp.filePath(u"Album.exe"_s);
        QVERIFY(QDir().mkdir(dir));
        QVERIFY(!RunnableFile::isRunnable(dir));
    }

    void pathExt()
    {
        if (RunnableFile::currentOs() != Os::Windows)
            QSKIP("Windows only");
        const QByteArray old = qgetenv("PATHEXT");
        qputenv("PATHEXT", ".COM;.EXE;.RLVTEST");
        QVERIFY(RunnableFile::isRunnable(u"x.rlvtest"_s));
        QVERIFY(RunnableFile::isRunnable(u"x.RlvTest"_s));
        qputenv("PATHEXT", old);
        QVERIFY(!RunnableFile::isRunnable(u"x.rlvtest"_s));
    }

    void executableBit()
    {
        if (RunnableFile::currentOs() == Os::Windows)
            QSKIP("no executable bit on Windows");
        QTemporaryDir tmp;
        QVERIFY(tmp.isValid());
        const QString path = tmp.filePath(u"program"_s);
        QFile f(path);
        QVERIFY(f.open(QIODevice::WriteOnly));
        f.close();
        QVERIFY(!RunnableFile::isRunnable(path));
        QVERIFY(f.setPermissions(f.permissions() | QFileDevice::ExeOwner));
        QVERIFY(RunnableFile::isRunnable(path));
    }
};

QTEST_GUILESS_MAIN(TestRunnableFile)
#include "tst_runnablefile.moc"
