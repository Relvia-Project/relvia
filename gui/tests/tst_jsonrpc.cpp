// SPDX-License-Identifier: GPL-3.0-or-later
#include "FakeDaemon.h"
#include "client/JsonRpcConnection.h"

#include <QSignalSpy>
#include <QTest>

#include <optional>

class TestJsonRpc : public QObject
{
    Q_OBJECT

private:
    // Connects a fresh client to `d`.
    static void connectTo(JsonRpcConnection &c, FakeDaemon &d)
    {
        QSignalSpy spy(&c, &JsonRpcConnection::connected);
        c.connectLocal(d.name());
        // On Windows the connection may complete synchronously.
        QVERIFY(spy.count() > 0 || spy.wait(5000));
    }

private Q_SLOTS:
    void callResult()
    {
        FakeDaemon d;
        d.on("echo", [](const QJsonValue &p, bool &) { return p; });
        QVERIFY(d.listen());
        JsonRpcConnection c;
        connectTo(c, d);

        std::optional<QJsonValue> got;
        c.call("echo", QJsonObject{{"x", 42}}, nullptr, [&](const QJsonValue &r) { got = r; });
        QTRY_VERIFY(got.has_value());
        QCOMPARE(got->toObject().value("x").toInt(), 42);
    }

    void callError()
    {
        FakeDaemon d;
        d.on("bad", [](const QJsonValue &, bool &) {
            return QJsonObject{{"__error", QJsonObject{{"code", -32602}, {"message", "nope"}}}};
        });
        QVERIFY(d.listen());
        JsonRpcConnection c;
        connectTo(c, d);

        std::optional<RpcError> err;
        c.call("bad", {}, nullptr, [](const QJsonValue &) { QFAIL("unexpected result"); },
               [&](const RpcError &e) { err = e; });
        QTRY_VERIFY(err.has_value());
        QCOMPARE(err->code, int(RpcError::InvalidParams));
        QCOMPARE(err->message, QStringLiteral("nope"));

        err.reset();
        c.call("missing", {}, nullptr, {}, [&](const RpcError &e) { err = e; });
        QTRY_VERIFY(err.has_value());
        QCOMPARE(err->code, int(RpcError::MethodNotFound));
    }

    void notCalledWhenContextDestroyed()
    {
        FakeDaemon d;
        d.on("echo", [](const QJsonValue &p, bool &) { return p; });
        QVERIFY(d.listen());
        JsonRpcConnection c;
        connectTo(c, d);

        bool called = false;
        auto *ctx = new QObject;
        c.call("echo", 1, ctx, [&](const QJsonValue &) { called = true; });
        delete ctx;
        // A second call proves the first reply has been processed.
        bool second = false;
        c.call("echo", 2, nullptr, [&](const QJsonValue &) { second = true; });
        QTRY_VERIFY(second);
        QVERIFY(!called);
    }

    void notifications()
    {
        FakeDaemon d;
        QVERIFY(d.listen());
        JsonRpcConnection c;
        connectTo(c, d);
        QTRY_COMPARE(d.clientCount(), 1); // server side has accepted us

        QSignalSpy spy(&c, &JsonRpcConnection::notificationReceived);
        // Two messages in one write, split across lines, plus junk.
        d.sendRawToAll("not json\n{\"jsonrpc\":\"2.0\",\"method\":\"friend.status\",\"params\":{\"a\":1}}\n"
                       "{\"jsonrpc\":\"2.0\",\"method\":\"download.progress\"}\n");
        QTRY_COMPARE(spy.count(), 2);
        QCOMPARE(spy.at(0).at(0).toString(), QStringLiteral("friend.status"));
        QCOMPARE(spy.at(1).at(0).toString(), QStringLiteral("download.progress"));
    }

    // Messages arriving over several reads, some reads ending one and
    // starting the next: the newline search picks up where it left off.
    void messageInPieces()
    {
        FakeDaemon d;
        QVERIFY(d.listen());
        JsonRpcConnection c;
        connectTo(c, d);
        QTRY_COMPARE(d.clientCount(), 1);

        QSignalSpy spy(&c, &JsonRpcConnection::notificationReceived);
        const QByteArray big(100000, 'x');
        const QList<QByteArray> pieces{
            "{\"jsonrpc\":\"2.0\",\"method\":\"one\",\"params\":{\"pad\":\"",
            big.left(60000),
            big.mid(60000) + "\"}}",
            "\n{\"jsonrpc\":\"2.0\",\"method\":\"two\"}\n{\"jsonrpc\":",
            // Its newline lies within what the long message filled.
            "\"2.0\",\"method\":\"three\"}\n",
            "{\"jsonrpc\":\"2.0\",\"method\":\"four\"}",
            "\n", // just where the search stopped
        };
        for (const QByteArray &p : pieces) {
            d.sendRawToAll(p);
            QTest::qWait(50); // read before the next piece comes
        }
        QTRY_COMPARE(spy.count(), 4);
        QCOMPARE(spy.at(0).at(0).toString(), QStringLiteral("one"));
        QCOMPARE(spy.at(0).at(1).toJsonValue().toObject().value("pad").toString().size(), big.size());
        QCOMPARE(spy.at(1).at(0).toString(), QStringLiteral("two"));
        QCOMPARE(spy.at(2).at(0).toString(), QStringLiteral("three"));
        QCOMPARE(spy.at(3).at(0).toString(), QStringLiteral("four"));
    }

    void disconnectFailsPending()
    {
        FakeDaemon d;
        d.on("hang", [](const QJsonValue &, bool &reply) {
            reply = false;
            return QJsonValue();
        });
        QVERIFY(d.listen());
        JsonRpcConnection c;
        connectTo(c, d);

        std::optional<RpcError> err;
        c.call("hang", {}, nullptr, {}, [&](const RpcError &e) { err = e; });
        QTRY_COMPARE(d.callCount("hang"), 1);
        QSignalSpy disc(&c, &JsonRpcConnection::disconnected);
        d.dropClients();
        QTRY_VERIFY(err.has_value());
        QCOMPARE(err->code, int(RpcError::ConnectionLost));
        QVERIFY(disc.count() == 1 || disc.wait(2000));
    }

    void timeout()
    {
        FakeDaemon d;
        d.on("hang", [](const QJsonValue &, bool &reply) {
            reply = false;
            return QJsonValue();
        });
        QVERIFY(d.listen());
        JsonRpcConnection c;
        c.setCallTimeout(200);
        connectTo(c, d);

        std::optional<RpcError> err;
        c.call("hang", {}, nullptr, {}, [&](const RpcError &e) { err = e; });
        QTRY_VERIFY_WITH_TIMEOUT(err.has_value(), 5000);
        QCOMPARE(err->code, int(RpcError::Timeout));
    }

    void callWhileDisconnected()
    {
        JsonRpcConnection c;
        std::optional<RpcError> err;
        c.call("x", {}, nullptr, {}, [&](const RpcError &e) { err = e; });
        QVERIFY(!err.has_value()); // asynchronous even when failing immediately
        QTRY_VERIFY(err.has_value());
        QCOMPARE(err->code, int(RpcError::ConnectionLost));
    }
};

QTEST_GUILESS_MAIN(TestJsonRpc)
#include "tst_jsonrpc.moc"
