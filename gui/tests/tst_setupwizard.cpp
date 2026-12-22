// SPDX-License-Identifier: GPL-3.0-or-later
#include "FakeDaemon.h"
#include "client/DaemonClient.h"
#include "client/FriendsService.h"
#include "client/SharesService.h"
#include "client/TransfersService.h"
#include "client/Updates.h"
#include "views/SetupWizard.h"

#include <QJsonArray>
#include <QJsonObject>
#include <QListWidget>
#include <QTest>

using namespace Qt::StringLiterals;

class TestSetupWizard : public QObject
{
    Q_OBJECT

private Q_SLOTS:
    // On Windows (Qt 6.8) QWizard uses AeroStyle, which draws its own title
    // into a DWM-extended frame: always light, below the real title bar, and
    // flickering while the window is dragged. The wizard must look like every
    // other dialog.
    void usesOrdinaryWindowFrame()
    {
        DaemonClient client;
        FriendsService friends(&client);
        SharesService shares(&client);
        TransfersService transfers(&client);
        UpdateService updates(&client);
        SetupWizard wizard(&client, &friends, &shares, &transfers, &updates);
        // Qt 6.8 picks AeroStyle when the wizard is shown, not when it's made.
        wizard.show();
        QVERIFY(QTest::qWaitForWindowExposed(&wizard));
        QVERIFY(wizard.wizardStyle() != QWizard::AeroStyle);
    }

    // Unticking "Share files you download" leaves the download folder a
    // share that no friend sees; the Share Folders page must say so rather
    // than call it shared.
    void sharePageShowsWhoSeesEachShare()
    {
        FakeDaemon d;
        d.on("daemon.status", [](const QJsonValue &, bool &) {
            return QJsonObject{{"version", "9.9.9"},   {"apiVersion", 1},          {"pid", 1},
                               {"hostname", "nas"},    {"os", "linux"},            {"arch", "amd64"},
                               {"startedAt", "2026-12-17T10:00:00Z"},              {"uptimeSeconds", 5},
                               {"dataDir", "/config"}, {"pathSeparator", "/"}};
        });
        d.on("daemon.subscribe", [](const QJsonValue &, bool &) { return QJsonValue(true); });
        d.on("shares.list", [](const QJsonValue &, bool &) {
            return QJsonArray{
                QJsonObject{{"id", 1}, {"path", "/dl"}, {"name", "Downloads"}, {"allFriends", false},
                            {"friends", QJsonArray{}}},
                QJsonObject{{"id", 2}, {"path", "/films"}, {"name", "Films"}, {"allFriends", true}},
                QJsonObject{{"id", 3}, {"path", "/music"}, {"name", "Music"}, {"allFriends", false},
                            {"friends", QJsonArray{"F1"}}},
                QJsonObject{{"id", 4}, {"path", "/books"}, {"name", "Books"}, {"allFriends", false},
                            {"friends", QJsonArray{"F1", "F2"}}}};
        });
        QVERIFY(d.listen());

        DaemonClient client;
        client.setProfile(ConnectionProfile::makeLocal(d.name()));
        FriendsService friends(&client);
        SharesService shares(&client);
        TransfersService transfers(&client);
        UpdateService updates(&client);
        client.start();
        QVERIFY(QTest::qWaitFor([&] { return shares.isLoaded(); }, 10000));

        SetupWizard wizard(&client, &friends, &shares, &transfers, &updates);
        wizard.setStartId(2); // Share Folders
        wizard.show();
        auto *list = wizard.currentPage()->findChild<QListWidget *>();
        QVERIFY(list);
        QStringList texts;
        for (int i = 0; i < list->count(); ++i)
            texts.append(list->item(i)->text());
        QCOMPARE(texts, QStringList({u"/dl (only you can see it)"_s, u"/films (shared with all friends)"_s,
                                     u"/music (shared with 1 friend)"_s, u"/books (shared with 2 friends)"_s}));
    }
};

QTEST_MAIN(TestSetupWizard)
#include "tst_setupwizard.moc"
