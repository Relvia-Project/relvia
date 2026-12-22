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
#include <QMessageBox>
#include <QTest>
#include <QTimer>

#include <memory>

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

    // A folder the daemon refuses stays in the list, with the wizard on the
    // same page; those it took aren't sent again.
    void refusedFolderKeepsThePage()
    {
        FakeDaemon d;
        serveStatus(d);
        QStringList added;
        bool refuse = true;
        d.on("shares.list", [](const QJsonValue &, bool &) { return QJsonArray{}; });
        d.on("shares.add", [&](const QJsonValue &p, bool &) -> QJsonValue {
            const QString path = p.toObject().value("path").toString();
            added.append(path);
            if (refuse && path == u"/bad"_s)
                return QJsonObject{{"__error", QJsonObject{{"code", -32000}, {"message", "folder not found"}}}};
            return QJsonObject{{"id", added.size()}, {"path", path}};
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
        for (const QString &path : {u"/bad"_s, u"/good"_s})
            (new QListWidgetItem(path, list))->setData(Qt::UserRole, true);

        const auto warning = expectWarning();
        wizard.next();
        QCOMPARE(wizard.currentId(), 2); // until the daemon has answered
        QTRY_VERIFY(warning->contains(u"/bad"_s));
        QVERIFY(!warning->contains(u"/good"_s));
        QCOMPARE(wizard.currentId(), 2);
        QCOMPARE(list->count(), 1);
        QCOMPARE(list->item(0)->text(), u"/bad"_s);

        refuse = false;
        added.clear();
        wizard.next();
        QTRY_COMPARE(wizard.currentId(), 3);
        QCOMPARE(added, QStringList{u"/bad"_s});
    }

    // The same for the download folder.
    void refusedDownloadFolderKeepsThePage()
    {
        FakeDaemon d;
        serveStatus(d);
        bool refuse = true;
        d.on("downloads.setSettings", [&](const QJsonValue &, bool &) -> QJsonValue {
            if (refuse)
                return QJsonObject{{"__error", QJsonObject{{"code", -32000}, {"message", "folder is read-only"}}}};
            return QJsonObject{{"dir", "/dl"}};
        });
        QVERIFY(d.listen());
        DaemonClient client;
        client.setProfile(ConnectionProfile::makeLocal(d.name()));
        FriendsService friends(&client);
        SharesService shares(&client);
        TransfersService transfers(&client);
        UpdateService updates(&client);
        client.start();
        QTRY_COMPARE_WITH_TIMEOUT(client.state(), DaemonClient::State::Connected, 10000);

        SetupWizard wizard(&client, &friends, &shares, &transfers, &updates);
        wizard.setStartId(1); // Downloads
        wizard.show();
        const auto warning = expectWarning();
        wizard.next();
        QTRY_VERIFY(warning->contains(u"read-only"_s));
        QCOMPARE(wizard.currentId(), 1);
        refuse = false;
        wizard.next();
        QTRY_COMPARE(wizard.currentId(), 2);
    }

private:
    static void serveStatus(FakeDaemon &d)
    {
        d.on("daemon.status", [](const QJsonValue &, bool &) {
            return QJsonObject{{"version", "9.9.9"},   {"apiVersion", 1},          {"pid", 1},
                               {"hostname", "nas"},    {"os", "linux"},            {"arch", "amd64"},
                               {"startedAt", "2026-12-17T10:00:00Z"},              {"uptimeSeconds", 5},
                               {"dataDir", "/config"}, {"pathSeparator", "/"}};
        });
        d.on("daemon.subscribe", [](const QJsonValue &, bool &) { return QJsonValue(true); });
    }

    // Closes the next message box and returns its text once it has.
    static std::shared_ptr<QString> expectWarning()
    {
        auto text = std::make_shared<QString>();
        auto *timer = new QTimer(qApp);
        QObject::connect(timer, &QTimer::timeout, timer, [timer, text] {
            if (auto *box = qobject_cast<QMessageBox *>(QApplication::activeModalWidget())) {
                *text = box->text();
                timer->deleteLater();
                box->close();
            }
        });
        timer->start(20);
        return text;
    }
};

QTEST_MAIN(TestSetupWizard)
#include "tst_setupwizard.moc"
