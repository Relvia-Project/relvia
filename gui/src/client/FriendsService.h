// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include "client/Friends.h"
#include "client/RpcError.h"

#include <QList>
#include <QObject>

#include <functional>

class DaemonClient;

// Keeps the connected daemon's identity, friends and friend requests up to
// date (by subscribing to its friend and identity events), and wraps the
// friends.* and identity.* methods.
class FriendsService : public QObject
{
    Q_OBJECT

public:
    // Called with nullptr on success, or the error.
    using Done = std::function<void(const RpcError *error)>;

    explicit FriendsService(DaemonClient *client, QObject *parent = nullptr);

    // True once the first full load after connecting has finished.
    bool isLoaded() const { return m_loaded; }
    const Identity &identity() const { return m_identity; }
    const QList<Friend> &friends() const { return m_friends; }
    const QList<FriendRequest> &requests() const { return m_requests; }
    bool acceptRequests() const { return m_acceptRequests; }
    int onlineCount() const;
    const Friend *findFriend(const QString &id) const;
    // The connected daemon's Relvia version, to compare friends' with.
    QString daemonVersion() const;
    // Whether a friend runs a newer Relvia release than our daemon (as they
    // say: it isn't verified, so it's only ever shown).
    bool runsNewerRelvia(const Friend &f) const;

    void parseCode(const QString &code, QObject *context,
                   std::function<void(const FriendCodeInfo &)> onResult,
                   std::function<void(const RpcError &)> onError);
    void addFriend(const QString &code, const QString &nickname, QObject *context, Done done);
    void removeFriend(const QString &id, QObject *context, Done done);
    void renameFriend(const QString &id, const QString &nickname, QObject *context, Done done);
    // Speed limits in bytes per second, 0 for none.
    void setLimits(const QString &id, qint64 upload, qint64 download, QObject *context, Done done);
    void block(const QString &id, QObject *context, Done done);
    void unblock(const QString &id, QObject *context, Done done);
    void acceptRequest(const QString &id, QObject *context, Done done);
    void rejectRequest(const QString &id, QObject *context, Done done);
    // Whether the daemon has friends.rejectAll (added after API version 1).
    bool canRejectAll() const;
    void rejectAllRequests(QObject *context, Done done);
    void setName(const QString &name, QObject *context, Done done);
    void setAcceptRequests(bool on, QObject *context, Done done);
    void fetchBlocked(QObject *context, std::function<void(const QList<BlockedPeer> &)> onResult);

    // Backs up the identity key, name, friends and blocked keys: done gets
    // the backup file's content, encrypted unless passphrase is empty.
    void exportIdentity(const QString &passphrase, QObject *context,
                        std::function<void(const QByteArray &data, const RpcError *error)> done);
    // Reads a backup (dryRun) or imports it, after which the daemon
    // restarts with that identity.
    void importIdentity(const QByteArray &data, const QString &passphrase, bool dryRun,
                        QObject *context,
                        std::function<void(const IdentityImport *result, const RpcError *error)> done);

    // Reloads everything (also done automatically on connect).
    void refresh();

Q_SIGNALS:
    void loadedChanged();
    void identityChanged();
    // The friend list was replaced (added/removed friends, or a reload).
    void friendsReset();
    // friends()[index] changed in place (state, latency, name).
    void friendUpdated(int index);
    void requestsChanged();
    void settingsChanged();
    void blockedChanged();
    // Online count or friend count may have changed.
    void summaryChanged();

private:
    void onClientState();
    void onNotification(const QString &method, const QJsonValue &params);
    void refreshFriends();
    void refreshRequests();
    void refreshIdentity();
    void simpleCall(const QString &method, const QJsonObject &params, QObject *context, Done done);
    void markPartLoaded();

    DaemonClient *m_client;
    bool m_connected = false;
    bool m_loaded = false;
    int m_pendingLoads = 0;
    // Bumped on every (dis)connect so replies from an old connection are
    // ignored.
    quint64 m_generation = 0;

    Identity m_identity;
    QList<Friend> m_friends;
    QList<FriendRequest> m_requests;
    bool m_acceptRequests = true;
};
