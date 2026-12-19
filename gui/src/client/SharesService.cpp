// SPDX-License-Identifier: GPL-3.0-or-later
#include "client/SharesService.h"

#include "client/DaemonClient.h"

#include <QJsonArray>

using namespace Qt::StringLiterals;

SharesService::SharesService(DaemonClient *client, QObject *parent)
    : QObject(parent)
    , m_client(client)
{
    connect(client, &DaemonClient::stateChanged, this, &SharesService::onClientState);
    connect(client->rpc(), &JsonRpcConnection::notificationReceived, this,
            &SharesService::onNotification);
    onClientState();
}

void SharesService::onClientState()
{
    const bool connected = m_client->state() == DaemonClient::State::Connected;
    if (connected == m_connected)
        return;
    m_connected = connected;
    ++m_generation;
    if (!connected) {
        const bool wasLoaded = m_loaded;
        m_loaded = false;
        m_shares.clear();
        m_status = {};
        Q_EMIT sharesReset();
        Q_EMIT indexStatusChanged();
        if (wasLoaded)
            Q_EMIT loadedChanged();
        return;
    }
    m_client->rpc()->call(u"daemon.subscribe"_s,
                          QJsonObject{{u"topics"_s, QJsonArray{u"share"_s, u"index"_s}}}, this,
                          [](const QJsonValue &) {});
    refresh();
}

void SharesService::refresh()
{
    if (!m_connected)
        return;
    refreshShares();
    const quint64 gen = m_generation;
    m_client->rpc()->call(u"index.status"_s, QJsonValue(), this, [this, gen](const QJsonValue &v) {
        if (gen != m_generation)
            return;
        m_status = IndexStatus::fromJson(v.toObject());
        Q_EMIT indexStatusChanged();
    });
}

void SharesService::refreshShares()
{
    const quint64 gen = m_generation;
    m_client->rpc()->call(u"shares.list"_s, QJsonValue(), this, [this, gen](const QJsonValue &v) {
        if (gen != m_generation)
            return;
        m_shares.clear();
        for (const QJsonValue &s : v.toArray())
            m_shares.append(Share::fromJson(s.toObject()));
        Q_EMIT sharesReset();
        if (!m_loaded) {
            m_loaded = true;
            Q_EMIT loadedChanged();
        }
    });
}

void SharesService::onNotification(const QString &method, const QJsonValue &params)
{
    if (!m_connected)
        return;
    if (method == "index.progress"_L1) {
        m_status = IndexStatus::fromJson(params.toObject());
        Q_EMIT indexStatusChanged();
    } else if (method == "share.listChanged"_L1) {
        refreshShares();
    } else if (DaemonClient::eventsDropped(method, params, {"share"_L1, "index"_L1})) {
        refresh();
    }
}

void SharesService::call(const QString &method, const QJsonValue &params, QObject *context,
                         Done done)
{
    if (!m_connected) {
        const RpcError e{RpcError::ConnectionLost, tr("Not connected to the daemon."), {}};
        if (done)
            done(&e);
        return;
    }
    m_client->rpc()->call(
        method, params, context,
        [done](const QJsonValue &) {
            if (done)
                done(nullptr);
        },
        [done](const RpcError &e) {
            if (done)
                done(&e);
        });
}

namespace {
QJsonObject settingsJson(const ShareSettings &s)
{
    QJsonObject p{{u"allFriends"_s, s.allFriends},
                  {u"watch"_s, s.watch},
                  {u"rescanMinutes"_s, qMax(0, s.rescanMinutes)}};
    if (!s.name.trimmed().isEmpty())
        p.insert(u"name"_s, s.name.trimmed());
    if (!s.allFriends)
        p.insert(u"friends"_s, QJsonArray::fromStringList(s.friends));
    return p;
}
} // namespace

void SharesService::addShare(const QString &path, const ShareSettings &settings, QObject *context,
                             Done done)
{
    QJsonObject p = settingsJson(settings);
    p.insert(u"path"_s, path);
    call(u"shares.add"_s, p, context, std::move(done));
}

void SharesService::removeShare(qint64 id, QObject *context, Done done)
{
    call(u"shares.remove"_s, QJsonObject{{u"id"_s, id}}, context, std::move(done));
}

void SharesService::updateShare(qint64 id, const ShareSettings &settings, QObject *context,
                                Done done)
{
    QJsonObject p = settingsJson(settings);
    p.insert(u"id"_s, id);
    call(u"shares.update"_s, p, context, std::move(done));
}

void SharesService::rescan(qint64 id, QObject *context, Done done)
{
    call(u"shares.rescan"_s, QJsonObject{{u"id"_s, id}}, context, std::move(done));
}

void SharesService::setPaused(bool paused, QObject *context, Done done)
{
    call(paused ? u"index.pause"_s : u"index.resume"_s, QJsonValue(), context, std::move(done));
}
