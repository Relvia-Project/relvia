// SPDX-License-Identifier: GPL-3.0-or-later
#include "FakeDaemon.h"
#include "client/DaemonClient.h"
#include "client/FriendsService.h"
#include "client/TransfersService.h"
#include "client/Updates.h"
#include "views/AppSettings.h"
#include "views/SettingsDialog.h"

#include <QCheckBox>
#include <QJsonArray>
#include <QJsonObject>
#include <QLabel>
#include <QPushButton>
#include <QSettings>
#include <QTemporaryDir>
#include <QTest>

using namespace Qt::StringLiterals;

class TestGeneralSettings : public QObject
{
    Q_OBJECT

    QTemporaryDir m_settingsDir;

private Q_SLOTS:
    void initTestCase()
    {
        // The dialog shows the app's QSettings: not the real ones.
        QVERIFY(m_settingsDir.isValid());
        QSettings::setDefaultFormat(QSettings::IniFormat);
        QSettings::setPath(QSettings::IniFormat, QSettings::UserScope, m_settingsDir.path());
        QCoreApplication::setApplicationVersion(u"1.3.2"_s);
    }

    // Check Now shows a link to the release it finds, and only then.
    void checkNowLinksToTheRelease()
    {
        QString latest = u"1.4.0"_s;
        const auto update = [](const QString &version) {
            return QJsonObject{{"check", false},
                               {"current", "1.3.2"},
                               {"packaging", "windows"},
                               {"latest", version},
                               {"url", version.isEmpty() ? QString() : u"https://example.org/r?a=1&b="_s + version},
                               {"available", version == "1.4.0"_L1}};
        };
        FakeDaemon d;
        d.on("daemon.status", [](const QJsonValue &, bool &) {
            return QJsonObject{{"version", "1.3.2"},   {"apiVersion", 1},     {"pid", 1},
                               {"hostname", "pc"},     {"os", "windows"},     {"arch", "amd64"},
                               {"startedAt", "2026-12-17T10:00:00Z"},         {"uptimeSeconds", 5},
                               {"dataDir", "/config"}, {"pathSeparator", "/"},
                               {"features", QJsonArray{"update"}}};
        });
        d.on("daemon.subscribe", [](const QJsonValue &, bool &) { return QJsonValue(true); });
        d.on("update.status", [&](const QJsonValue &, bool &) { return update({}); });
        d.on("update.checkNow", [&](const QJsonValue &, bool &) { return update(latest); });
        QVERIFY(d.listen());

        DaemonClient client;
        FriendsService friends(&client);
        TransfersService transfers(&client);
        UpdateService updates(&client);
        SettingsDialog dialog(&client, &friends, &transfers, &updates);
        auto *link = dialog.findChild<QLabel *>(u"updateDownload"_s);
        auto *check = dialog.findChild<QPushButton *>(u"checkNow"_s);
        QVERIFY(link && check);
        dialog.show();
        client.setProfile(ConnectionProfile::makeLocal(d.name()));
        client.start();
        QTRY_VERIFY(check->isEnabled());
        QVERIFY(!link->isVisible());

        check->click();
        QTRY_VERIFY(link->isVisible());
        QCOMPARE(link->text(),
                 u"<a href=\"https://example.org/r?a=1&amp;b=1.4.0\">Download Relvia 1.4.0</a>"_s);
        QVERIFY(link->openExternalLinks());

        // Up to date: nothing to download.
        latest = u"1.3.2"_s;
        check->click();
        QTRY_VERIFY(check->isEnabled());
        QCOMPARE(updates.status().latest, u"1.3.2"_s);
        QVERIFY(!link->isVisible());
    }

    // Being told about stopped downloads is on by default, and separate from
    // finished ones.
    void notifyProblems()
    {
        DaemonClient client;
        FriendsService friends(&client);
        TransfersService transfers(&client);
        UpdateService updates(&client);
        SettingsDialog dialog(&client, &friends, &transfers, &updates);
        auto *box = dialog.findChild<QCheckBox *>(u"notifyProblems"_s);
        QVERIFY(box);
        QVERIFY(box->isChecked());
        AppSettings::instance()->setNotifyDownloads(false);
        QVERIFY(box->isChecked());
        box->setChecked(false);
        QVERIFY(!AppSettings::instance()->notifyProblems());
    }
};

QTEST_MAIN(TestGeneralSettings)
#include "tst_generalsettings.moc"
