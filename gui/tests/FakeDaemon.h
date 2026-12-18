// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

// A minimal JSON-RPC server for tests: answers registered methods and can
// push notifications or drop clients.

#include <QJsonDocument>
#include <QJsonObject>
#include <QLocalServer>
#include <QLocalSocket>
#include <QPointer>
#include <QUuid>

#include <functional>
#include <map>

class FakeDaemon : public QObject
{
public:
    // Returns the "result" value; return a QJsonObject with key "__error"
    // to send an error object instead, or leave `reply` false to not answer.
    using Method = std::function<QJsonValue(const QJsonValue &params, bool &reply)>;

    explicit FakeDaemon(QObject *parent = nullptr)
        : QObject(parent)
        , m_name(QStringLiteral("relvia-test-") + QUuid::createUuid().toString(QUuid::Id128))
    {
        QObject::connect(&m_server, &QLocalServer::newConnection, this, [this] {
            while (QLocalSocket *s = m_server.nextPendingConnection()) {
                m_clients.append(s);
                QObject::connect(s, &QLocalSocket::readyRead, this, [this, s] { onReadyRead(s); });
            }
        });
    }

    bool listen() { return m_server.listen(m_name); }
    void close() { m_server.close(); }
    QString name() const { return m_name; }

    void on(const QString &method, Method m) { m_methods[method] = std::move(m); }
    int callCount(const QString &method) const { return m_calls.value(method); }
    qsizetype clientCount() const { return m_clients.size(); }

    void notifyAll(const QString &method, const QJsonValue &params)
    {
        writeAll(QJsonObject{{"jsonrpc", "2.0"}, {"method", method}, {"params", params}});
    }

    void sendRawToAll(const QByteArray &data)
    {
        for (const auto &c : std::as_const(m_clients))
            if (c)
                c->write(data);
    }

    void dropClients()
    {
        for (const auto &c : std::as_const(m_clients))
            if (c)
                c->abort();
        m_clients.clear();
    }

private:
    void onReadyRead(QLocalSocket *s)
    {
        QByteArray &buf = m_buffers[s];
        buf.append(s->readAll());
        qsizetype nl;
        while ((nl = buf.indexOf('\n')) >= 0) {
            const QByteArray line = buf.left(nl);
            buf.remove(0, nl + 1);
            const QJsonObject req = QJsonDocument::fromJson(line).object();
            const QString method = req.value("method").toString();
            m_calls[method]++;
            QJsonObject resp{{"jsonrpc", "2.0"}, {"id", req.value("id")}};
            auto it = m_methods.find(method);
            if (it == m_methods.end()) {
                resp["error"] = QJsonObject{{"code", -32601}, {"message", "method not found"}};
            } else {
                bool reply = true;
                const QJsonValue result = it->second(req.value("params"), reply);
                if (!reply)
                    continue;
                if (result.isObject() && result.toObject().contains("__error"))
                    resp["error"] = result.toObject().value("__error");
                else
                    resp["result"] = result;
            }
            write(s, resp);
        }
    }

    static void write(QLocalSocket *s, const QJsonObject &o)
    {
        s->write(QJsonDocument(o).toJson(QJsonDocument::Compact) + '\n');
    }

    void writeAll(const QJsonObject &o)
    {
        for (const auto &c : std::as_const(m_clients))
            if (c)
                write(c, o);
    }

    QString m_name;
    QLocalServer m_server;
    QList<QPointer<QLocalSocket>> m_clients;
    QHash<QLocalSocket *, QByteArray> m_buffers;
    std::map<QString, Method> m_methods;
    QHash<QString, int> m_calls;
};
