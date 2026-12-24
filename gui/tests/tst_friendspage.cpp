// SPDX-License-Identifier: GPL-3.0-or-later
#include "FakeDaemon.h"
#include "client/DaemonClient.h"
#include "client/FriendsService.h"
#include "views/FriendsPage.h"
#include "views/IntroduceDialog.h"
#include "views/RequestDialog.h"
#include "views/SuggestionsDialog.h"

#include <QAction>
#include <QDialogButtonBox>
#include <QInputDialog>
#include <QJsonArray>
#include <QJsonObject>
#include <QLabel>
#include <QLineEdit>
#include <QListWidget>
#include <QPushButton>
#include <QTest>
#include <QTimer>
#include <QTreeView>
#include <QTreeWidget>

#include <memory>

using namespace Qt::StringLiterals;

namespace {

QJsonObject friendObject(const QString &id, const QString &name, bool connected = true)
{
    QJsonObject o{{"id", id}, {"fingerprint", "RLV-" + id}, {"name", name}, {"state", "offline"},
                  {"addedAt", "2026-12-17T10:00:00Z"}};
    if (connected)
        o["lastSeenAt"] = "2026-12-18T10:00:00Z";
    return o;
}

QJsonObject suggestion(const QString &id, const QString &name, const QString &by, const QString &note = {})
{
    return {{"id", id}, {"fingerprint", "RLV-" + id}, {"name", name},
            {"from", QJsonArray{QJsonObject{{"by", by}, {"note", note}, {"receivedAt", "2026-12-24T10:00:00Z"}}}}};
}

QPushButton *okButton(QDialog &d)
{
    return d.findChild<QDialogButtonBox *>()->button(QDialogButtonBox::Ok);
}

QPushButton *button(const QWidget &w, const QString &text)
{
    for (auto *b : w.findChildren<QPushButton *>()) {
        if (b->text() == text)
            return b;
    }
    return nullptr;
}

bool showsText(const QWidget &w, const QString &text)
{
    for (auto *l : w.findChildren<QLabel *>()) {
        if (l->isVisible() && l->text() == text)
            return true;
    }
    return false;
}

} // namespace

class TestFriendsPage : public QObject
{
    Q_OBJECT

    std::unique_ptr<FakeDaemon> m_daemon;
    std::unique_ptr<DaemonClient> m_client;
    std::unique_ptr<FriendsService> m_friends;
    std::unique_ptr<FriendsPage> m_page;
    QJsonArray m_suggestions;
    QJsonObject m_lastParams;

    void start(const QJsonArray &features)
    {
        m_daemon->on("daemon.status", [features](const QJsonValue &, bool &) {
            return QJsonObject{{"version", "9.9.9"}, {"apiVersion", 1}, {"features", features}, {"pathSeparator", "/"}};
        });
        QVERIFY(m_daemon->listen());
        m_client->setProfile(ConnectionProfile::makeLocal(m_daemon->name()));
        m_client->start();
        QTRY_VERIFY(m_friends->isLoaded());
    }
    void startNew() { start({"friends.introduce"}); }

    void select(const QString &name)
    {
        auto *view = m_page->findChild<QTreeView *>(u"friendsList"_s);
        const auto found = view->model()->match(view->model()->index(0, 0), Qt::DisplayRole, name);
        QCOMPARE(found.size(), 1);
        view->setCurrentIndex(found.first());
    }
    QTreeWidget *requestList() const
    {
        for (auto *t : m_page->findChildren<QTreeWidget *>()) {
            if (t->accessibleName() == u"Friend requests"_s)
                return t;
        }
        return nullptr;
    }
    QAction *introduceAction() const
    {
        for (QAction *a : m_page->findChildren<QAction *>()) {
            if (a->text() == u"&Introduce To…"_s)
                return a;
        }
        return nullptr;
    }

private Q_SLOTS:
    void init()
    {
        m_suggestions = {};
        m_lastParams = {};
        m_daemon = std::make_unique<FakeDaemon>();
        const auto returns = [this](const QString &method, const QJsonValue &v) {
            m_daemon->on(method, [v](const QJsonValue &, bool &) { return v; });
        };
        returns(u"daemon.subscribe"_s, QJsonObject());
        returns(u"identity.get"_s, QJsonObject{{"id", "ME"}});
        returns(u"friends.getSettings"_s, QJsonObject{{"acceptRequests", true}});
        returns(u"friends.list"_s, QJsonArray{friendObject("B", "Bob"), friendObject("C", "Carol"),
                                              friendObject("D", "Dave"), friendObject("N", "New", false)});
        returns(u"friends.requests"_s,
                QJsonArray{QJsonObject{{"id", "R"}, {"fingerprint", "RLV-R"}, {"name", "Rita"}, {"via", "B"},
                                       {"introduced", true}, {"note", "<b>Nice</b>"}, {"message", "Hello"}}});
        m_daemon->on("friends.suggestions", [this](const QJsonValue &, bool &) { return m_suggestions; });
        for (const auto &method : {u"friends.acceptSuggestions"_s, u"friends.introduce"_s}) {
            m_daemon->on(method, [this](const QJsonValue &p, bool &) {
                m_lastParams = p.toObject();
                return QJsonObject{{"state", "queued"}, {"added", 1}};
            });
        }
        m_client = std::make_unique<DaemonClient>();
        m_friends = std::make_unique<FriendsService>(m_client.get());
        m_page = std::make_unique<FriendsPage>(m_friends.get());
        m_page->show();
    }

    void cleanup()
    {
        m_page.reset();
        m_friends.reset();
        m_client.reset();
        m_daemon.reset();
    }

    void introduceNeedsTheFeature()
    {
        start({});
        QCOMPARE(m_daemon->callCount(u"friends.suggestions"_s), 0);
        select(u"Bob"_s);
        QVERIFY(introduceAction());
        QVERIFY(!introduceAction()->isEnabled());
    }

    // Only people we've been connected to can be introduced, either way.
    void introduceNeedsAConnection()
    {
        startNew();
        select(u"Bob"_s);
        QVERIFY(introduceAction()->isEnabled());
        select(u"New"_s);
        QVERIFY(!introduceAction()->isEnabled());
    }

    void introduceDialog()
    {
        startNew();
        IntroduceDialog d(m_friends.get(), u"B"_s);
        auto *list = d.findChild<QListWidget *>();
        QCOMPARE(list->count(), 2); // not Bob himself, nor New
        QVERIFY(!okButton(d)->isEnabled());
        for (auto *b : d.findChildren<QPushButton *>()) {
            if (b->text() == u"Select &All"_s)
                b->click();
        }
        QVERIFY(okButton(d)->isEnabled());
        list->item(0)->setCheckState(Qt::Unchecked);
        d.findChild<QLineEdit *>()->setText(u"Both climb"_s);
        okButton(d)->click();
        QTRY_COMPARE(d.result(), int(QDialog::Accepted));
        QVERIFY(d.isQueued());
        QCOMPARE(m_lastParams, (QJsonObject{{"id", "B"}, {"to", QJsonArray{"D"}}, {"note", "Both climb"}}));
    }

    void introduceError()
    {
        m_daemon->on("friends.introduce", [](const QJsonValue &, bool &) {
            return QJsonObject{{"__error", QJsonObject{{"code", -32602}, {"message", "they need to update"}}}};
        });
        startNew();
        IntroduceDialog d(m_friends.get(), u"B"_s);
        d.findChild<QListWidget *>()->item(0)->setCheckState(Qt::Checked);
        d.show();
        okButton(d)->click();
        QTRY_VERIFY(okButton(d)->isEnabled());
        QVERIFY(d.isVisible());
        bool shown = false;
        for (auto *l : d.findChildren<QLabel *>())
            shown = shown || (l->isVisible() && l->text() == u"They need to update."_s);
        QVERIFY(shown);
    }

    void suggestions()
    {
        startNew();
        auto *text = m_page->findChild<QLabel *>(u"suggestionsText"_s);
        QVERIFY(!text->isVisible());
        m_suggestions = {suggestion("X", "Xena", "B", "Old friend"), suggestion("Y", "Yuri", "B", "Old friend")};
        m_daemon->notifyAll(u"friend.suggestionsChanged"_s, QJsonObject());
        QTRY_VERIFY(text->isVisible());
        QCOMPARE(text->text(), u"Bob wants to introduce you to 2 people."_s);
        QCOMPARE(m_friends->pendingCount(), 3);

        // Yuri is unticked: Xena gets a request, Yuri is dropped.
        QJsonObject dismissed;
        m_daemon->on("friends.dismissSuggestions", [&](const QJsonValue &p, bool &) {
            dismissed = p.toObject();
            return QJsonValue(true);
        });
        SuggestionsDialog d(m_friends.get());
        d.findChild<QTreeWidget *>()->topLevelItem(1)->setCheckState(0, Qt::Unchecked);
        d.findChild<QLineEdit *>()->setText(u"Hi"_s);
        okButton(d)->click();
        QTRY_COMPARE(d.result(), int(QDialog::Accepted));
        QCOMPARE(m_lastParams, (QJsonObject{{"ids", QJsonArray{"X"}}, {"message", "Hi"}}));
        QCOMPARE(dismissed, (QJsonObject{{"ids", QJsonArray{"Y"}}}));
    }

    void suggestionsText()
    {
        m_suggestions = {suggestion("X", "Xena %1", "B")};
        startNew();
        QCOMPARE(m_friends->suggestionsText(), u"Bob wants to introduce you to Xena %1."_s);
        m_suggestions.append(suggestion("Y", "Yuri", "C"));
        m_daemon->notifyAll(u"friend.suggestionsChanged"_s, QJsonObject());
        QTRY_COMPARE(m_friends->suggestionsText(), u"2 friends want to introduce you to 2 people."_s);
    }

    // Friends going on and offline don't move the rows; sorting, a new
    // friend and renaming one do.
    void friendsStayInPlace()
    {
        QJsonArray list{friendObject("B", "Bob"), friendObject("C", "Carol"), friendObject("D", "Dave")};
        m_daemon->on("friends.list", [&](const QJsonValue &, bool &) { return list; });
        startNew();
        auto *view = m_page->findChild<QTreeView *>(u"friendsList"_s);
        const auto names = [view] {
            QStringList out;
            for (int i = 0; i < view->model()->rowCount(); ++i)
                out << view->model()->index(i, 0).data().toString();
            return out;
        };
        QTRY_COMPARE(names(), (QStringList{u"Bob"_s, u"Carol"_s, u"Dave"_s}));
        view->sortByColumn(1, Qt::AscendingOrder); // Status
        QJsonObject dave = friendObject("D", "Dave");
        dave["state"] = "online";
        m_daemon->notifyAll(u"friend.status"_s, dave);
        QTRY_VERIFY(m_friends->findFriend(u"D"_s)->isOnline());
        QCOMPARE(names(), (QStringList{u"Bob"_s, u"Carol"_s, u"Dave"_s}));
        view->sortByColumn(1, Qt::AscendingOrder);
        QCOMPARE(names().first(), u"Dave"_s);

        view->sortByColumn(0, Qt::AscendingOrder);
        list = {friendObject("A", "Alice"), friendObject("B", "Bob"), friendObject("C", "Carol"), dave};
        m_daemon->notifyAll(u"friend.listChanged"_s, QJsonObject());
        QTRY_COMPARE(names(), (QStringList{u"Alice"_s, u"Bob"_s, u"Carol"_s, u"Dave"_s}));

        m_daemon->on("friends.rename", [&](const QJsonValue &p, bool &) {
            QJsonObject bob = friendObject("B", "Bob");
            bob["nickname"] = p.toObject().value("nickname");
            list[1] = bob;
            m_daemon->notifyAll(u"friend.listChanged"_s, QJsonObject());
            return QJsonValue(true);
        });
        select(u"Bob"_s);
        QTimer::singleShot(0, this, [this] {
            auto *d = m_page->findChild<QInputDialog *>();
            QVERIFY(d);
            d->setTextValue(u"Zed"_s);
            d->accept();
        });
        for (auto *b : m_page->findChildren<QPushButton *>()) {
            if (b->text() == u"Re&name…"_s)
                b->click();
        }
        QTRY_COMPARE(names(), (QStringList{u"Alice"_s, u"Carol"_s, u"Dave"_s, u"Zed (Bob)"_s}));
    }

    // Accept works on every selected request, and a refresh of the list (they
    // are repeated every minute) keeps the selection.
    void acceptSeveral()
    {
        QJsonArray requests;
        for (const char *id : {"R1", "R2", "R3"})
            requests.append(QJsonObject{{"id", id}, {"fingerprint", id}, {"name", id}});
        m_daemon->on("friends.requests", [&](const QJsonValue &, bool &) { return requests; });
        QStringList accepted;
        m_daemon->on("friends.acceptRequest", [&](const QJsonValue &p, bool &) {
            accepted.append(p.toObject().value("id").toString());
            return QJsonObject();
        });
        startNew();
        QTreeWidget *list = requestList();
        QVERIFY(list);
        QTRY_COMPARE(list->topLevelItemCount(), 3);
        QCOMPARE(list->selectedItems().size(), 1);
        list->topLevelItem(2)->setSelected(true);
        const int loads = m_daemon->callCount(u"friends.requests"_s);
        m_daemon->notifyAll(u"friend.requestsChanged"_s, QJsonObject{{"count", 3}});
        QTRY_COMPARE(m_daemon->callCount(u"friends.requests"_s), loads + 1);
        QTest::qWait(50);
        QCOMPARE(list->selectedItems().size(), 2);
        button(*m_page, u"&Accept"_s)->click();
        QTRY_COMPARE(accepted.size(), 2);
        accepted.sort();
        QCOMPARE(accepted, (QStringList{u"R1"_s, u"R3"_s}));
    }

    // The list shows what came with a request. What others wrote is never
    // taken for HTML.
    void requestColumns()
    {
        startNew();
        QTreeWidget *list = requestList();
        QTRY_COMPARE(list->topLevelItemCount(), 1);
        const QTreeWidgetItem *item = list->topLevelItem(0);
        QCOMPARE(item->text(2), u"Introduced by Bob: <b>Nice</b>"_s);
        QCOMPARE(item->toolTip(2), u"<qt>Introduced by Bob: &lt;b&gt;Nice&lt;/b&gt;</qt>"_s);
        QCOMPARE(item->text(3), u"Hello"_s);
        QVERIFY(!list->isColumnHidden(3));
    }

    // The message column is there only if a request has a message.
    void messageColumnHides()
    {
        QJsonArray requests{QJsonObject{{"id", "R1"}, {"name", "None"}}};
        m_daemon->on("friends.requests", [&](const QJsonValue &, bool &) { return requests; });
        startNew();
        QTreeWidget *list = requestList();
        QTRY_COMPARE(list->topLevelItemCount(), 1);
        QVERIFY(list->isColumnHidden(3));
        requests.append(QJsonObject{{"id", "R2"}, {"name", "Some"}, {"message", "Two\nlines"}});
        m_daemon->notifyAll(u"friend.requestsChanged"_s, QJsonObject{{"count", 2}});
        QTRY_COMPARE(list->topLevelItemCount(), 2);
        QVERIFY(!list->isColumnHidden(3));
        QCOMPARE(list->topLevelItem(1)->text(3), u"Two lines"_s);
    }

    void openRequest()
    {
        startNew();
        QTreeWidget *list = requestList();
        QTRY_COMPARE(list->topLevelItemCount(), 1);
        bool opened = false;
        QTimer::singleShot(0, this, [&] {
            auto *d = m_page->findChild<RequestDialog *>();
            opened = d && showsText(*d, u"Rita wants to be your friend"_s);
            if (d)
                d->reject();
        });
        Q_EMIT list->itemActivated(list->topLevelItem(0), 0);
        QVERIFY(opened);
        QCOMPARE(m_daemon->callCount(u"friends.acceptRequest"_s), 0);
    }

    // It closes once the answer got through, and says why if it didn't.
    void requestDialog()
    {
        bool fail = true;
        QString accepted;
        m_daemon->on("friends.acceptRequest", [&](const QJsonValue &p, bool &) {
            if (fail)
                return QJsonObject{{"__error", QJsonObject{{"code", -32602}, {"message", "no such request"}}}};
            accepted = p.toObject().value("id").toString();
            return QJsonObject();
        });
        startNew();
        QTRY_COMPARE(m_friends->requests().size(), 1);
        RequestDialog d(m_friends.get(), m_friends->requests().first());
        d.show();
        QVERIFY(showsText(d, u"Hello"_s));
        QVERIFY(showsText(d, u"<b>Nice</b>"_s));
        for (auto *l : d.findChildren<QLabel *>()) {
            if (l->text() == u"<b>Nice</b>"_s)
                QCOMPARE(l->textFormat(), Qt::PlainText);
        }
        // It's opened with Enter: another one mustn't accept.
        QVERIFY(d.findChild<QDialogButtonBox *>()->button(QDialogButtonBox::Close)->isDefault());
        QPushButton *accept = button(d, u"&Accept"_s);
        QVERIFY(!accept->autoDefault());
        accept->click();
        QVERIFY(!accept->isEnabled());
        QTRY_VERIFY(showsText(d, u"No such request."_s));
        QVERIFY(d.isVisible());
        QVERIFY(accept->isEnabled());
        fail = false;
        accept->click();
        QTRY_COMPARE(d.result(), int(QDialog::Accepted));
        QCOMPARE(accepted, u"R"_s);
    }
};

QTEST_MAIN(TestFriendsPage)
#include "tst_friendspage.moc"
