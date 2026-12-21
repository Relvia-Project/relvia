// SPDX-License-Identifier: GPL-3.0-or-later
#include "client/Endpoint.h"

#include <QTest>

class TestEndpoint : public QObject
{
    Q_OBJECT

private Q_SLOTS:
    void sanitize_data()
    {
        QTest::addColumn<QString>("input");
        QTest::addColumn<QString>("expected");
        // Same vectors as daemon/internal/control TestSanitizeTag.
        QTest::newRow("ascii") << QStringLiteral("Drakia") << QStringLiteral("drakia");
        QTest::newRow("empty") << QString() << QStringLiteral("user");
        QTest::newRow("allowed") << QStringLiteral("a.b-c_d") << QStringLiteral("a.b-c_d");
        QTest::newRow("space") << QStringLiteral("John Smith") << QStringLiteral("john_smith-ef61a579");
        QTest::newRow("japanese") << QString::fromUtf8("ユーザー") << QStringLiteral("____-11f06de5");
        QTest::newRow("accents") << QString::fromUtf8("Ünïcode") << QStringLiteral("_n_code-00b24be8");
        QTest::newRow("non-bmp") << QString::fromUtf8("😀x") << QStringLiteral("_x-10f5e9cd");
    }

    void sanitize()
    {
        QFETCH(QString, input);
        QFETCH(QString, expected);
        QCOMPARE(Endpoint::sanitizeUserTag(input), expected);
    }

    // Same vectors as daemon/internal/winsvc TestServiceSID (sc showsid).
    void serviceSid_data()
    {
        QTest::addColumn<QString>("name");
        QTest::addColumn<QString>("expected");
        QTest::newRow("TrustedInstaller")
            << QStringLiteral("TrustedInstaller")
            << QStringLiteral("S-1-5-80-956008885-3418522649-1831038044-1853292631-2271478464");
        QTest::newRow("Relvia") << QStringLiteral("Relvia")
                                << QStringLiteral("S-1-5-80-3366163231-351742102-150173195-3324040271-3385405");
        QTest::newRow("case") << QStringLiteral("trustedinstaller")
                              << QStringLiteral("S-1-5-80-956008885-3418522649-1831038044-1853292631-2271478464");
    }

    void serviceSid()
    {
        QFETCH(QString, name);
        QFETCH(QString, expected);
        QCOMPARE(Endpoint::serviceSid(name), expected);
    }

    void serviceLocal()
    {
#ifdef Q_OS_WIN
        QCOMPARE(Endpoint::serviceLocal(), QStringLiteral("relvia"));
        QVERIFY(Endpoint::isServiceLocal(QStringLiteral("relvia")));
        QVERIFY(Endpoint::isServiceLocal(QStringLiteral("\\\\.\\PIPE\\Relvia")));
        QVERIFY(!Endpoint::isServiceLocal(QStringLiteral("relvia-someone")));
        QVERIFY(!Endpoint::isServiceLocal(Endpoint::defaultLocal()));
#else
        QVERIFY(Endpoint::serviceLocal().isEmpty());
        QVERIFY(!Endpoint::isServiceLocal(QStringLiteral("relvia")));
        QVERIFY(!Endpoint::serviceInstalled());
#endif
    }

    void defaultLocalIsStable()
    {
        const QString ep = Endpoint::defaultLocal();
        QVERIFY(!ep.isEmpty());
        QCOMPARE(Endpoint::defaultLocal(), ep);
#ifdef Q_OS_WIN
        QVERIFY(ep.startsWith(QStringLiteral("relvia-")));
#else
        QVERIFY(ep.endsWith(QStringLiteral("/daemon.sock")));
#endif
    }
};

QTEST_GUILESS_MAIN(TestEndpoint)
#include "tst_endpoint.moc"
