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
