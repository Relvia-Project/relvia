// SPDX-License-Identifier: GPL-3.0-or-later
#include "DaemonProcess.h"
#include "client/Friends.h"
#include "client/FriendsService.h"
#include "models/FriendsModel.h"
#include "models/StatusIcon.h"

#include <QJsonArray>
#include <QJsonObject>
#include <QSignalSpy>
#include <QTest>

using namespace Qt::StringLiterals;

namespace {

// Runs a FriendsService call and waits for its completion.
bool wait(const std::function<void(FriendsService::Done)> &start, QString *error = nullptr)
{
    bool done = false, ok = false;
    start([&](const RpcError *e) {
        done = true;
        ok = !e;
        if (e && error)
            *error = e->message;
    });
    (void)QTest::qWaitFor([&] { return done; }, 10000);
    return ok;
}

} // namespace

class TestFriends : public QObject
{
    Q_OBJECT

private Q_SLOTS:
    // A request without a name is told apart by its fingerprint.
    void requestWithoutName()
    {
        QJsonObject o{{"id", "R1"}, {"fingerprint", "ABCD-EFGH"}, {"name", "Alice"}};
        QCOMPARE(FriendRequest::fromJson(o).displayName(), u"Alice"_s);
        o["name"] = "";
        QCOMPARE(FriendRequest::fromJson(o).displayName(), u"ABCD-EFGH"_s);
    }

    // A friend's colour is the same in every run of the GUI (qHash isn't),
    // so the chunk map and the website's screenshots keep it.
    void friendColorIsStable()
    {
        QCOMPARE(StatusIcon::friendColor(u"k7d2xq4m9pz3r8vt5bnc6wyh2a"_s), QColor::fromHsv(180, 171, 214));
        QVERIFY(StatusIcon::friendColor(u"friend-one"_s) != StatusIcon::friendColor(u"friend-two"_s));
    }

    // A public address whose port hasn't been tested isn't shown as fine.
    void reachabilityColor()
    {
        QCOMPARE(StatusIcon::reachability(u"public"_s, u"unknown"_s), StatusIcon::pending());
        QCOMPARE(StatusIcon::reachability(u"public"_s, u"open"_s), StatusIcon::online());
        QCOMPARE(StatusIcon::reachability(u"mapped"_s, u"mapped"_s), StatusIcon::online());
        QCOMPARE(StatusIcon::reachability(u"nat"_s, u"unknown"_s), StatusIcon::pending());
        QCOMPARE(StatusIcon::reachability(u"unknown"_s, u"unknown"_s), StatusIcon::pending());
        const QColor red = StatusIcon::reachability(u"cgnat"_s, u"unknown"_s);
        QVERIFY(red != StatusIcon::pending() && red != StatusIcon::online());
        QCOMPARE(StatusIcon::reachability(u"public"_s, u"closed"_s), red);
    }

    void parseJson()
    {
        const QJsonObject o{
            {u"id"_s, u"abc"_s},
            {u"fingerprint"_s, u"RLV-AAAA-BBBB-CCCC"_s},
            {u"name"_s, u"Bob"_s},
            {u"nickname"_s, u""_s},
            {u"state"_s, u"online"_s},
            {u"address"_s, u"192.0.2.1:47530"_s},
            {u"addresses"_s, QJsonArray{u"192.0.2.1:47530"_s}},
            {u"latencyMs"_s, 0.4},
            {u"addedAt"_s, u"2026-12-17T10:00:00Z"_s},
            {u"requestSent"_s, false},
            {u"version"_s, u"1.2.3"_s},
        };
        const Friend f = Friend::fromJson(o);
        QVERIFY(f.isOnline());
        QCOMPARE(f.version, u"1.2.3"_s);
        QCOMPARE(f.displayName(), u"Bob"_s);
        QCOMPARE(f.addresses, QStringList{u"192.0.2.1:47530"_s});
        QCOMPARE(f.addedAt, QDateTime(QDate(2026, 12, 17), QTime(10, 0), QTimeZone::UTC));
        QVERIFY(!f.lastSeenAt.isValid());
        QCOMPARE(FriendsModel::latencyText(f), u"<1 ms"_s);
        QCOMPARE(FriendsModel::statusText(f), u"Online"_s);

        Friend g = Friend::fromJson(QJsonObject{{u"name"_s, u"Carol"_s},
                                                {u"nickname"_s, u"C"_s},
                                                {u"state"_s, u"offline"_s},
                                                {u"requestSent"_s, true}});
        QCOMPARE(g.displayName(), u"C"_s);
        // Lists show their own name after a nickname, but not twice.
        QCOMPARE(f.fullName(), u"Bob"_s);
        QCOMPARE(g.fullName(), u"C (Carol)"_s);
        g.nickname = u"Carol"_s;
        QCOMPARE(g.fullName(), u"Carol"_s);
        g.nickname = u"C"_s;
        QCOMPARE(Friend::fromJson(QJsonObject{{u"nickname"_s, u"D"_s}}).fullName(), u"D"_s);
        QCOMPARE(g.latencyMs, -1.0);
        QVERIFY(g.version.isEmpty()); // an older daemon, or not online
        QCOMPARE(FriendsModel::latencyText(g), QString());
        QCOMPARE(FriendsModel::statusText(g), u"Waiting for them to accept"_s);

        // A request a friend passed on says through whom; older daemons
        // don't send requestVia.
        QVERIFY(g.requestVia.isEmpty());
        Friend sent = Friend::fromJson(QJsonObject{{u"state"_s, u"offline"_s},
                                                   {u"requestSent"_s, true},
                                                   {u"requestVia"_s, u"bob-id"_s}});
        QCOMPARE(sent.requestVia, u"bob-id"_s);
        QCOMPARE(FriendsModel::statusText(sent, &f), u"Waiting for them to accept (sent through Bob)"_s);
        QCOMPARE(FriendsModel::statusText(sent), u"Waiting for them to accept (sent through a friend)"_s);
        const FriendRequest direct = FriendRequest::fromJson(
            QJsonObject{{u"name"_s, u"Dave"_s}, {u"address"_s, u"198.51.100.7:47530"_s}});
        QVERIFY(direct.via.isEmpty());
        // Requests are repeated: when the first one came counts. Older
        // daemons only know the latest.
        QJsonObject repeated{{u"receivedAt"_s, u"2026-12-24T10:00:00Z"_s}};
        QCOMPARE(FriendRequest::fromJson(repeated).receivedAt.toUTC().time(), QTime(10, 0));
        repeated.insert(u"firstReceivedAt"_s, u"2026-12-24T09:00:00Z"_s);
        QCOMPARE(FriendRequest::fromJson(repeated).receivedAt.toUTC().time(), QTime(9, 0));
        QCOMPARE(FriendsModel::requestFromText(direct, nullptr), u"198.51.100.7:47530"_s);
        QVERIFY(FriendsModel::requestFromToolTip(direct, nullptr).isEmpty());
        const FriendRequest passed = FriendRequest::fromJson(
            QJsonObject{{u"name"_s, u"Dave"_s}, {u"address"_s, u""_s}, {u"via"_s, u"bob-id"_s}});
        QCOMPARE(passed.via, u"bob-id"_s);
        QCOMPARE(FriendsModel::requestFromText(passed, &f), u"Via Bob"_s);
        QCOMPARE(FriendsModel::requestFromText(passed, nullptr), u"Via a friend"_s);
        QVERIFY(FriendsModel::requestFromToolTip(passed, &f).startsWith(u"Bob passed this request on"_s));
        FriendRequest introduced = passed;
        introduced.introduced = true;
        QCOMPARE(FriendsModel::requestFromText(introduced, &f), u"Introduced by Bob"_s);
        QVERIFY(FriendsModel::requestFromToolTip(introduced, &f).isEmpty());

        // Reachability, and how the connection was made.
        QCOMPARE(f.reach, u"unknown"_s);
        QCOMPARE(FriendsModel::reachText(f), QString());
        const Friend r = Friend::fromJson(QJsonObject{
            {u"state"_s, u"offline"_s},
            {u"reach"_s, u"cgnat"_s},
            {u"reachPort"_s, u"closed"_s},
            {u"via"_s, u"introduced"_s},
            {u"introducedBy"_s, u"xyz"_s},
            {u"unreachable"_s, u"Both of you are behind carrier-grade NAT."_s},
            {u"failedAttempts"_s, 4},
        });
        QCOMPARE(r.reach, u"cgnat"_s);
        QCOMPARE(r.introducedBy, u"xyz"_s);
        QCOMPARE(r.failedAttempts, 4);
        QCOMPARE(FriendsModel::reachText(r), u"Carrier-grade NAT"_s);
        QVERIFY(FriendsModel::reachToolTip(r).contains(u"carrier-grade"_s));
        QCOMPARE(FriendsModel::reachText(Friend::fromJson(
                     QJsonObject{{u"reach"_s, u"nat"_s}, {u"reachPort"_s, u"open"_s}})),
                 u"NAT, port open"_s);

        // A relayed connection shows who relays it in place of an address.
        const Friend relayed = Friend::fromJson(QJsonObject{
            {u"state"_s, u"online"_s},
            {u"via"_s, u"relayed"_s},
            {u"relayedBy"_s, u"bob-id"_s},
        });
        QCOMPARE(relayed.relayedBy, u"bob-id"_s);
        QCOMPARE(FriendsModel::addressText(relayed, nullptr), u"Relayed"_s);
        QCOMPARE(FriendsModel::addressText(relayed, &g), u"Relayed by C"_s);
        QCOMPARE(FriendsModel::addressText(f, nullptr), f.address);

        QVERIFY(FriendCodes::looksLikeCode(u"here: RELVIA1:abc"_s));
        QVERIFY(!FriendCodes::looksLikeCode(u"hello"_s));

        // A note while the code can't work everywhere; nothing from daemons
        // too old to say.
        const auto note = [](const QString &reach) {
            return FriendCodes::reachNote(Identity::fromJson(QJsonObject{{u"codeReach"_s, reach}}));
        };
        QVERIFY(note(u"searching"_s).startsWith(u"Finding your internet address"_s));
        QVERIFY(note(u"local"_s).contains(u"friend in common"_s));
        QCOMPARE(note(u"internet"_s), QString());
        QCOMPARE(FriendCodes::reachNote(Identity::fromJson({})), QString());
    }

    // Two real daemons befriend each other through the GUI's service and
    // model: add, request, accept, online, rename, remove, block.
    void endToEnd()
    {
        if (DaemonProcess::executable().isEmpty())
            QSKIP("set RELVIA_DAEMON to a relviad binary to run end-to-end tests");
        DaemonProcess alice, bob;
        QVERIFY(alice.start());
        QVERIFY(bob.start());
        FriendsService a(alice.local.get()), b(bob.local.get());
        FriendsModel aModel(&a), bModel(&b);
        QVERIFY(QTest::qWaitFor([&] { return a.isLoaded() && b.isLoaded(); }, 10000));
        QCOMPARE(aModel.rowCount(), 0);

        QVERIFY(wait([&](auto done) { a.setName(u"Alice"_s, nullptr, done); }));
        QVERIFY(wait([&](auto done) { b.setName(u"Bob"_s, nullptr, done); }));
        QVERIFY(QTest::qWaitFor([&] { return b.identity().name == u"Bob"_s; }, 5000));
        const QString bobCode = b.identity().friendCode;
        QVERIFY(bobCode.startsWith(u"relvia1:"_s));

        // Live validation.
        bool parsed = false;
        FriendCodeInfo info;
        a.parseCode(bobCode, nullptr, [&](const FriendCodeInfo &i) { info = i; parsed = true; }, {});
        QVERIFY(QTest::qWaitFor([&] { return parsed; }, 5000));
        QCOMPARE(info.name, u"Bob"_s);
        QCOMPARE(info.fingerprint, b.identity().fingerprint);
        QVERIFY(!info.isSelf && !info.isFriend);
        QString err;
        bool failed = false;
        a.parseCode(u"relvia1:zzzz"_s, nullptr, [](const FriendCodeInfo &) {},
                    [&](const RpcError &e) { err = e.message; failed = true; });
        QVERIFY(QTest::qWaitFor([&] { return failed; }, 5000));
        QVERIFY(err.contains(u"damaged"_s));

        // Alice adds Bob; Bob sees a request and accepts it.
        QVERIFY(wait([&](auto done) { a.addFriend(bobCode, u"Bobby"_s, nullptr, done); }));
        QVERIFY(QTest::qWaitFor([&] { return aModel.rowCount() == 1; }, 5000));
        QCOMPARE(aModel.data(aModel.index(0, FriendsModel::NameColumn)).toString(), u"Bobby (Bob)"_s);
        QVERIFY(QTest::qWaitFor([&] { return b.requests().size() == 1; }, 10000));
        QCOMPARE(b.requests().first().name, u"Alice"_s);
        QVERIFY(wait([&](auto done) { b.acceptRequest(b.requests().first().id, nullptr, done); }));

        // The request list refreshes separately from the friend list.
        QVERIFY(QTest::qWaitFor(
            [&] { return a.onlineCount() == 1 && b.onlineCount() == 1 && b.requests().isEmpty(); },
            10000));
        QCOMPARE(bModel.rowCount(), 1);
        QCOMPARE(bModel.data(bModel.index(0, FriendsModel::StatusColumn)).toString(), u"Online"_s);
        // Their daemon's version, from its Hello.
        QVERIFY(!b.friends().first().version.isEmpty());
        QVERIFY(bModel.data(bModel.index(0, FriendsModel::StatusColumn), Qt::ToolTipRole)
                    .toString()
                    .contains(u"Running Relvia "_s + b.friends().first().version));
        QVERIFY(bModel.data(bModel.index(0, 0), FriendsModel::OnlineRole).toBool());
        QVERIFY(QTest::qWaitFor([&] { return a.friends().first().latencyMs >= 0; }, 5000));

        // Rename (local nickname) updates the model in place.
        QSignalSpy reset(&bModel, &QAbstractItemModel::modelReset);
        QVERIFY(wait([&](auto done) { b.renameFriend(a.identity().id, u"Ally"_s, nullptr, done); }));
        QVERIFY(QTest::qWaitFor(
            [&] { return bModel.data(bModel.index(0, 0)).toString() == u"Ally (Alice)"_s; }, 5000));
        QCOMPARE(reset.count(), 0);

        // Alice removes Bob: Bob's side drops at once.
        const QString bobId = b.identity().id;
        QVERIFY(wait([&](auto done) { a.removeFriend(bobId, nullptr, done); }));
        QVERIFY(QTest::qWaitFor([&] { return aModel.rowCount() == 0; }, 5000));
        QVERIFY(QTest::qWaitFor([&] { return b.onlineCount() == 0; }, 3000));

        // Bob reconnects and lands in Alice's requests; she blocks him.
        QVERIFY(QTest::qWaitFor([&] { return a.requests().size() == 1; }, 15000));
        QVERIFY(wait([&](auto done) { a.block(bobId, nullptr, done); }));
        QVERIFY(QTest::qWaitFor([&] { return a.requests().isEmpty(); }, 5000));
        QList<BlockedPeer> blocked;
        bool fetched = false;
        a.fetchBlocked(nullptr, [&](const QList<BlockedPeer> &l) { blocked = l; fetched = true; });
        QVERIFY(QTest::qWaitFor([&] { return fetched; }, 5000));
        QCOMPARE(blocked.size(), 1);
        QCOMPARE(blocked.first().id, bobId);
        QVERIFY(wait([&](auto done) { a.unblock(bobId, nullptr, done); }));

        // Settings round trip, seen through the event.
        QVERIFY(a.acceptRequests());
        QVERIFY(wait([&](auto done) { a.setAcceptRequests(false, nullptr, done); }));
        QVERIFY(QTest::qWaitFor([&] { return !a.acceptRequests(); }, 5000));
    }

    void rejectAll()
    {
        if (DaemonProcess::executable().isEmpty())
            QSKIP("set RELVIA_DAEMON to a relviad binary to run end-to-end tests");
        DaemonProcess alice, bob, carol;
        QVERIFY(alice.start());
        QVERIFY(bob.start());
        QVERIFY(carol.start());
        FriendsService a(alice.local.get()), b(bob.local.get()), c(carol.local.get());
        QVERIFY(QTest::qWaitFor([&] { return a.isLoaded() && b.isLoaded() && c.isLoaded(); }, 10000));
        QVERIFY(a.canRejectAll());

        const QString aliceCode = a.identity().friendCode;
        QVERIFY(wait([&](auto done) { b.addFriend(aliceCode, QString(), nullptr, done); }));
        QVERIFY(wait([&](auto done) { c.addFriend(aliceCode, QString(), nullptr, done); }));
        QVERIFY(QTest::qWaitFor([&] { return a.requests().size() == 2; }, 10000));
        QVERIFY(wait([&](auto done) { a.rejectAllRequests(nullptr, done); }));
        QVERIFY(QTest::qWaitFor([&] { return a.requests().isEmpty(); }, 5000));
    }

    // Bob introduces Alice to Carol, through three real daemons.
    void introduce()
    {
        if (DaemonProcess::executable().isEmpty())
            QSKIP("set RELVIA_DAEMON to a relviad binary to run end-to-end tests");
        DaemonProcess alice, bob, carol;
        QVERIFY(alice.start());
        QVERIFY(bob.start());
        QVERIFY(carol.start());
        FriendsService a(alice.local.get()), b(bob.local.get()), c(carol.local.get());
        QVERIFY(QTest::qWaitFor([&] { return a.isLoaded() && b.isLoaded() && c.isLoaded(); }, 10000));
        QVERIFY(b.canIntroduce());
        QVERIFY(wait([&](auto done) { c.setName(u"Carol"_s, nullptr, done); }));
        const QString aId = a.identity().id, bId = b.identity().id, cId = c.identity().id;
        QVERIFY(wait([&](auto done) { a.addFriend(b.identity().friendCode, u"Bob"_s, nullptr, done); }));
        QVERIFY(wait([&](auto done) { c.addFriend(b.identity().friendCode, u"Bob"_s, nullptr, done); }));
        QVERIFY(wait([&](auto done) { b.addFriend(a.identity().friendCode, u"Alice"_s, nullptr, done); }));
        QVERIFY(b.introducible(aId).isEmpty());
        QVERIFY(wait([&](auto done) { b.addFriend(c.identity().friendCode, u"Carrie"_s, nullptr, done); }));
        QVERIFY(QTest::qWaitFor([&] { return b.onlineCount() == 2 && b.introducible(aId).size() == 1; }, 20000));

        QVERIFY(wait([&](auto done) {
            b.introduce(aId, {cId}, u"You both climb"_s, nullptr, [done](bool queued, const RpcError *e) {
                QVERIFY(!queued);
                done(e);
            });
        }));
        QVERIFY(QTest::qWaitFor([&] { return a.suggestions().size() == 1; }, 10000));
        // The name Carol chose, not Bob's for her.
        QCOMPARE(a.suggestionsText(), u"Bob wants to introduce you to Carol."_s);
        QVERIFY(wait([&](auto done) { a.acceptSuggestions({cId}, u"Hi!"_s, nullptr, done); }));
        QVERIFY(QTest::qWaitFor([&] { return a.suggestions().isEmpty() && c.requests().size() == 1; }, 20000));
        const FriendRequest r = c.requests().first();
        QCOMPARE(r.id, aId);
        QCOMPARE(r.via, bId);
        QVERIFY(r.introduced);
        QCOMPARE(r.note, u"You both climb"_s);
        QCOMPARE(r.message, u"Hi!"_s);
    }

    // Alice's identity moves to Bob's daemon, which restarts with it; the
    // client reconnects by itself.
    void identityBackup()
    {
        if (DaemonProcess::executable().isEmpty())
            QSKIP("set RELVIA_DAEMON to a relviad binary to run end-to-end tests");
        DaemonProcess alice, bob;
        QVERIFY(alice.start());
        QVERIFY(bob.start());
        FriendsService a(alice.local.get()), b(bob.local.get());
        QVERIFY(QTest::qWaitFor([&] { return a.isLoaded() && b.isLoaded(); }, 10000));
        QVERIFY(wait([&](auto done) { a.setName(u"Alice"_s, nullptr, done); }));

        QByteArray backup;
        bool exported = false;
        a.exportIdentity(u"pw"_s, nullptr, [&](const QByteArray &data, const RpcError *e) {
            QVERIFY(!e);
            backup = data;
            exported = true;
        });
        QVERIFY(QTest::qWaitFor([&] { return exported; }, 10000));
        QVERIFY(backup.contains("BEGIN RELVIA IDENTITY"));

        std::optional<IdentityImport> result;
        auto import = [&](const QString &pass, bool dryRun) {
            result.reset();
            bool done = false;
            b.importIdentity(backup, pass, dryRun, nullptr, [&](const IdentityImport *r, const RpcError *) {
                if (r)
                    result = *r;
                done = true;
            });
            return QTest::qWaitFor([&] { return done; }, 10000);
        };
        QVERIFY(import(QString(), true));
        QVERIFY(result && result->needsPassphrase);
        QVERIFY(import(u"wrong"_s, true));
        QVERIFY(!result);
        QVERIFY(import(u"pw"_s, true));
        QVERIFY(result && !result->same);
        QCOMPARE(result->name, u"Alice"_s);
        QCOMPARE(result->fingerprint, a.identity().fingerprint);

        QVERIFY(import(u"pw"_s, false));
        QVERIFY(result && result->restarting);
        QVERIFY(QTest::qWaitFor(
            [&] { return b.isLoaded() && b.identity().id == a.identity().id; }, 20000));
        QCOMPARE(b.identity().name, u"Alice"_s);
    }
};

QTEST_GUILESS_MAIN(TestFriends)
#include "tst_friends.moc"
