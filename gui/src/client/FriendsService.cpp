// SPDX-License-Identifier: GPL-3.0-or-later
#include "client/FriendsService.h"

#include "client/DaemonClient.h"
#include "client/Updates.h"

#include <QJsonArray>

#include <algorithm>

using namespace Qt::StringLiterals;

FriendsService::FriendsService(DaemonClient *client, QObject *parent)
    : QObject(parent)
    , m_client(client)
{
    connect(client, &DaemonClient::stateChanged, this, &FriendsService::onClientState);
    connect(client->rpc(), &JsonRpcConnection::notificationReceived, this,
            &FriendsService::onNotification);
    onClientState();
}

int FriendsService::onlineCount() const
{
    return int(std::count_if(m_friends.begin(), m_friends.end(),
                             [](const Friend &f) { return f.isOnline(); }));
}

const Friend *FriendsService::findFriend(const QString &id) const
{
    for (const Friend &f : m_friends) {
        if (f.id == id)
            return &f;
    }
    return nullptr;
}

QString FriendsService::nameOf(const QString &id) const
{
    const Friend *f = findFriend(id);
    return f ? f->displayName() : tr("a friend");
}

bool FriendsService::isSuggested(const QString &id) const
{
    return std::any_of(m_suggestions.begin(), m_suggestions.end(),
                       [&](const Suggestion &s) { return s.id == id; });
}

QString FriendsService::suggestionsText() const
{
    if (m_suggestions.isEmpty())
        return {};
    QStringList by;
    for (const Suggestion &s : m_suggestions) {
        for (const Suggestion::From &from : s.from) {
            if (!by.contains(from.by))
                by.append(from.by);
        }
    }
    const int n = int(m_suggestions.size());
    if (by.size() == 1) {
        const Friend *f = findFriend(by.first());
        const QString name = f ? f->displayName() : tr("A friend");
        // One arg() call each, as a name may contain "%2" itself.
        return n == 1 ? tr("%1 wants to introduce you to %2.").arg(name, m_suggestions.first().displayName())
                      : tr("%1 wants to introduce you to %n people.", nullptr, n).arg(name);
    }
    return n == 1 ? tr("%1 friends want to introduce you to %2.")
                        .arg(QString::number(by.size()), m_suggestions.first().displayName())
                  : tr("%1 friends want to introduce you to %n people.", nullptr, n).arg(by.size());
}

QString FriendsService::daemonVersion() const
{
    return m_client->state() == DaemonClient::State::Connected ? m_client->status().version : QString();
}

bool FriendsService::runsNewerRelvia(const Friend &f) const
{
    return f.isOnline() && ReleaseVersion::isNewer(f.version, daemonVersion());
}

void FriendsService::onClientState()
{
    const bool connected = m_client->state() == DaemonClient::State::Connected;
    if (connected == m_connected)
        return;
    m_connected = connected;
    ++m_generation;
    if (!connected) {
        const bool wasLoaded = m_loaded;
        m_loaded = false;
        m_identity = {};
        m_friends.clear();
        m_requests.clear();
        m_suggestions.clear();
        Q_EMIT friendsReset();
        Q_EMIT requestsChanged();
        Q_EMIT suggestionsChanged();
        Q_EMIT identityChanged();
        Q_EMIT summaryChanged();
        if (wasLoaded)
            Q_EMIT loadedChanged();
        return;
    }
    // Subscribe before loading so no change between the two is missed.
    m_client->rpc()->call(u"daemon.subscribe"_s,
                          QJsonObject{{u"topics"_s, QJsonArray{u"friend"_s, u"identity"_s}}},
                          this, [](const QJsonValue &) {});
    refresh();
}

void FriendsService::refresh()
{
    if (!m_connected)
        return;
    m_pendingLoads = 4;
    refreshIdentity();
    refreshFriends();
    refreshRequests();
    if (canIntroduce()) {
        ++m_pendingLoads;
        refreshSuggestions();
    }
    const quint64 gen = m_generation;
    m_client->rpc()->call(u"friends.getSettings"_s, QJsonValue(), this,
                          [this, gen](const QJsonValue &v) {
                              if (gen != m_generation)
                                  return;
                              m_acceptRequests = v.toObject().value("acceptRequests"_L1).toBool(true);
                              Q_EMIT settingsChanged();
                              markPartLoaded();
                          });
}

void FriendsService::markPartLoaded()
{
    if (m_loaded || m_pendingLoads <= 0)
        return;
    if (--m_pendingLoads == 0) {
        m_loaded = true;
        Q_EMIT loadedChanged();
    }
}

void FriendsService::refreshIdentity()
{
    const quint64 gen = m_generation;
    m_client->rpc()->call(u"identity.get"_s, QJsonValue(), this, [this, gen](const QJsonValue &v) {
        if (gen != m_generation)
            return;
        m_identity = Identity::fromJson(v.toObject());
        Q_EMIT identityChanged();
        markPartLoaded();
    });
}

void FriendsService::refreshFriends()
{
    const quint64 gen = m_generation;
    m_client->rpc()->call(u"friends.list"_s, QJsonValue(), this, [this, gen](const QJsonValue &v) {
        if (gen != m_generation)
            return;
        m_friends.clear();
        const QJsonArray a = v.toArray();
        for (const QJsonValue &f : a)
            m_friends.append(Friend::fromJson(f.toObject()));
        Q_EMIT friendsReset();
        Q_EMIT summaryChanged();
        markPartLoaded();
    });
}

void FriendsService::refreshRequests()
{
    const quint64 gen = m_generation;
    m_client->rpc()->call(u"friends.requests"_s, QJsonValue(), this, [this, gen](const QJsonValue &v) {
        if (gen != m_generation)
            return;
        m_requests.clear();
        const QJsonArray a = v.toArray();
        for (const QJsonValue &r : a)
            m_requests.append(FriendRequest::fromJson(r.toObject()));
        Q_EMIT requestsChanged();
        markPartLoaded();
    });
}

void FriendsService::refreshSuggestions()
{
    const quint64 gen = m_generation;
    m_client->rpc()->call(u"friends.suggestions"_s, QJsonValue(), this, [this, gen](const QJsonValue &v) {
        if (gen != m_generation)
            return;
        m_suggestions.clear();
        const QJsonArray a = v.toArray();
        for (const QJsonValue &s : a)
            m_suggestions.append(Suggestion::fromJson(s.toObject()));
        Q_EMIT suggestionsChanged();
        markPartLoaded();
    });
}

void FriendsService::onNotification(const QString &method, const QJsonValue &params)
{
    if (!m_connected)
        return;
    if (method == "friend.status"_L1) {
        const Friend f = Friend::fromJson(params.toObject());
        for (int i = 0; i < m_friends.size(); ++i) {
            if (m_friends[i].id == f.id) {
                const bool wasOnline = m_friends[i].isOnline();
                m_friends[i] = f;
                Q_EMIT friendUpdated(i);
                if (wasOnline != f.isOnline())
                    Q_EMIT summaryChanged();
                return;
            }
        }
        // Not in our list yet: the list change event may still be coming.
        refreshFriends();
    } else if (method == "friend.listChanged"_L1) {
        refreshFriends();
    } else if (method == "friend.requestsChanged"_L1) {
        refreshRequests();
    } else if (method == "friend.suggestionsChanged"_L1) {
        refreshSuggestions();
    } else if (method == "friend.blockedChanged"_L1) {
        Q_EMIT blockedChanged();
    } else if (method == "friend.settingsChanged"_L1) {
        m_acceptRequests = params.toObject().value("acceptRequests"_L1).toBool(true);
        Q_EMIT settingsChanged();
    } else if (method == "identity.changed"_L1) {
        m_identity = Identity::fromJson(params.toObject());
        Q_EMIT identityChanged();
    } else if (DaemonClient::eventsDropped(method, params, {"friend"_L1, "identity"_L1})) {
        refresh();
        Q_EMIT blockedChanged();
    }
}

void FriendsService::simpleCall(const QString &method, const QJsonObject &params, QObject *context,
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

void FriendsService::parseCode(const QString &code, QObject *context,
                               std::function<void(const FriendCodeInfo &)> onResult,
                               std::function<void(const RpcError &)> onError)
{
    if (!m_connected) {
        if (onError)
            onError(RpcError{RpcError::ConnectionLost, tr("Not connected to the daemon."), {}});
        return;
    }
    m_client->rpc()->call(
        u"friends.parseCode"_s, QJsonObject{{u"code"_s, code}}, context,
        [onResult](const QJsonValue &v) { onResult(FriendCodeInfo::fromJson(v.toObject())); },
        [onError](const RpcError &e) {
            if (onError)
                onError(e);
        });
}

void FriendsService::addFriend(const QString &code, const QString &nickname, QObject *context, Done done)
{
    QJsonObject p{{u"code"_s, code}};
    if (!nickname.trimmed().isEmpty())
        p.insert(u"nickname"_s, nickname.trimmed());
    simpleCall(u"friends.add"_s, p, context, std::move(done));
}

void FriendsService::removeFriend(const QString &id, QObject *context, Done done)
{
    simpleCall(u"friends.remove"_s, QJsonObject{{u"id"_s, id}}, context, std::move(done));
}

void FriendsService::renameFriend(const QString &id, const QString &nickname, QObject *context, Done done)
{
    simpleCall(u"friends.rename"_s, QJsonObject{{u"id"_s, id}, {u"nickname"_s, nickname.trimmed()}},
               context, std::move(done));
}

void FriendsService::setLimits(const QString &id, qint64 upload, qint64 download, QObject *context,
                               Done done)
{
    simpleCall(u"friends.setLimits"_s,
               QJsonObject{{u"id"_s, id}, {u"uploadLimit"_s, upload}, {u"downloadLimit"_s, download}},
               context, std::move(done));
}

void FriendsService::block(const QString &id, QObject *context, Done done)
{
    simpleCall(u"friends.block"_s, QJsonObject{{u"id"_s, id}}, context, std::move(done));
}

void FriendsService::unblock(const QString &id, QObject *context, Done done)
{
    simpleCall(u"friends.unblock"_s, QJsonObject{{u"id"_s, id}}, context, std::move(done));
}

void FriendsService::acceptRequest(const QString &id, QObject *context, Done done)
{
    simpleCall(u"friends.acceptRequest"_s, QJsonObject{{u"id"_s, id}}, context, std::move(done));
}

void FriendsService::rejectRequest(const QString &id, QObject *context, Done done)
{
    simpleCall(u"friends.rejectRequest"_s, QJsonObject{{u"id"_s, id}}, context, std::move(done));
}

bool FriendsService::canRejectAll() const
{
    return m_client->status().has("friends.rejectAll"_L1);
}

void FriendsService::rejectAllRequests(QObject *context, Done done)
{
    simpleCall(u"friends.rejectAll"_s, QJsonObject(), context, std::move(done));
}

bool FriendsService::canIntroduce() const
{
    return m_client->status().has("friends.introduce"_L1);
}

QList<Friend> FriendsService::introducible(const QString &id) const
{
    // Someone we were never connected to may not have added us.
    const auto known = [](const Friend &f) { return f.isOnline() || f.lastSeenAt.isValid(); };
    const Friend *who = findFriend(id);
    QList<Friend> out;
    if (!who || !known(*who))
        return out;
    for (const Friend &f : m_friends) {
        if (f.id != id && known(f))
            out.append(f);
    }
    return out;
}

void FriendsService::introduce(const QString &id, const QStringList &to, const QString &note,
                               QObject *context,
                               std::function<void(bool queued, const RpcError *error)> done)
{
    if (!m_connected) {
        const RpcError e{RpcError::ConnectionLost, tr("Not connected to the daemon."), {}};
        done(false, &e);
        return;
    }
    m_client->rpc()->call(
        u"friends.introduce"_s,
        QJsonObject{{u"id"_s, id}, {u"to"_s, QJsonArray::fromStringList(to)}, {u"note"_s, note}}, context,
        [done](const QJsonValue &v) { done(v.toObject().value("state"_L1).toString() == "queued"_L1, nullptr); },
        [done](const RpcError &e) { done(false, &e); });
}

void FriendsService::acceptSuggestions(const QStringList &ids, const QString &message, QObject *context,
                                       Done done)
{
    simpleCall(u"friends.acceptSuggestions"_s,
               QJsonObject{{u"ids"_s, QJsonArray::fromStringList(ids)}, {u"message"_s, message}}, context,
               std::move(done));
}

void FriendsService::dismissSuggestions(const QStringList &ids, QObject *context, Done done)
{
    simpleCall(u"friends.dismissSuggestions"_s, QJsonObject{{u"ids"_s, QJsonArray::fromStringList(ids)}},
               context, std::move(done));
}

void FriendsService::setName(const QString &name, QObject *context, Done done)
{
    simpleCall(u"identity.setName"_s, QJsonObject{{u"name"_s, name}}, context, std::move(done));
}

void FriendsService::setAcceptRequests(bool on, QObject *context, Done done)
{
    simpleCall(u"friends.setSettings"_s, QJsonObject{{u"acceptRequests"_s, on}}, context,
               std::move(done));
}

void FriendsService::exportIdentity(const QString &passphrase, QObject *context,
                                    std::function<void(const QByteArray &, const RpcError *)> done)
{
    QJsonObject p;
    if (!passphrase.isEmpty())
        p.insert(u"passphrase"_s, passphrase);
    m_client->rpc()->call(
        u"identity.export"_s, p, context,
        [done](const QJsonValue &v) { done(v.toObject().value("data"_L1).toString().toUtf8(), nullptr); },
        [done](const RpcError &e) { done({}, &e); });
}

void FriendsService::importIdentity(const QByteArray &data, const QString &passphrase, bool dryRun,
                                    QObject *context,
                                    std::function<void(const IdentityImport *, const RpcError *)> done)
{
    QJsonObject p{{u"data"_s, QString::fromUtf8(data)}, {u"dryRun"_s, dryRun}};
    if (!passphrase.isEmpty())
        p.insert(u"passphrase"_s, passphrase);
    m_client->rpc()->call(
        u"identity.import"_s, p, context,
        [done](const QJsonValue &v) {
            const IdentityImport r = IdentityImport::fromJson(v.toObject());
            done(&r, nullptr);
        },
        [done](const RpcError &e) { done(nullptr, &e); });
}

void FriendsService::fetchBlocked(QObject *context,
                                  std::function<void(const QList<BlockedPeer> &)> onResult)
{
    if (!m_connected)
        return;
    m_client->rpc()->call(u"friends.blocked"_s, QJsonValue(), context, [onResult](const QJsonValue &v) {
        QList<BlockedPeer> out;
        const QJsonArray a = v.toArray();
        for (const QJsonValue &b : a)
            out.append(BlockedPeer::fromJson(b.toObject()));
        onResult(out);
    });
}
