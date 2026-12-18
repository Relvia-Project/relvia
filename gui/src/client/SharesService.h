// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include "client/RpcError.h"
#include "client/Shares.h"

#include <QList>
#include <QObject>

#include <functional>

class DaemonClient;

// Keeps the connected daemon's shares and indexing progress up to date (by
// subscribing to its share and index events), and wraps shares.* and
// index.*.
class SharesService : public QObject
{
    Q_OBJECT

public:
    using Done = std::function<void(const RpcError *error)>;

    explicit SharesService(DaemonClient *client, QObject *parent = nullptr);

    bool isLoaded() const { return m_loaded; }
    const QList<Share> &shares() const { return m_shares; }
    const IndexStatus &indexStatus() const { return m_status; }

    // Visibility: allFriends, or only the given friend IDs.
    void addShare(const QString &path, const QString &name, bool allFriends,
                  const QStringList &friends, QObject *context, Done done);
    void removeShare(qint64 id, QObject *context, Done done);
    // Changes name and visibility; an empty name keeps the current one.
    void updateShare(qint64 id, const QString &name, bool allFriends, const QStringList &friends,
                     QObject *context, Done done);
    void rescan(qint64 id, QObject *context, Done done); // id 0 = all shares
    void setPaused(bool paused, QObject *context, Done done);

    void refresh();

Q_SIGNALS:
    void loadedChanged();
    void sharesReset();
    void indexStatusChanged();

private:
    void onClientState();
    void onNotification(const QString &method, const QJsonValue &params);
    void refreshShares();
    void call(const QString &method, const QJsonValue &params, QObject *context, Done done);

    DaemonClient *m_client;
    bool m_connected = false;
    bool m_loaded = false;
    quint64 m_generation = 0;
    QList<Share> m_shares;
    IndexStatus m_status;
};
