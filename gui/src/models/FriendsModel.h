// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include "client/Friends.h"

#include <QAbstractTableModel>
#include <QPointer>

class FriendsService;

// The friend list as a table, kept in step with a FriendsService. Changes
// are applied as row inserts, removals and updates (not resets), so views
// keep their selection.
class FriendsModel : public QAbstractTableModel
{
    Q_OBJECT

public:
    enum Column {
        NameColumn,
        StatusColumn,
        SharedColumn,
        LatencyColumn,
        ReachColumn,
        AddressColumn,
        FingerprintColumn,
        ColumnCount
    };
    enum Role {
        IdRole = Qt::UserRole,
        SortRole,
        OnlineRole,
    };

    explicit FriendsModel(FriendsService *service, QObject *parent = nullptr);

    int rowCount(const QModelIndex &parent = {}) const override;
    int columnCount(const QModelIndex &parent = {}) const override;
    QVariant data(const QModelIndex &index, int role = Qt::DisplayRole) const override;
    QVariant headerData(int section, Qt::Orientation orientation, int role) const override;

    const Friend *friendAt(int row) const;
    int rowOf(const QString &id) const;

    // Human-readable state, e.g. "Online" or "Offline, last seen …".
    // requestVia is the friend who passed our request on, if known.
    static QString statusText(const Friend &f, const Friend *requestVia = nullptr);
    static QString latencyText(const Friend &f);
    // What they share with us, e.g. "1,234 files, 5.6 GiB".
    static QString sharedText(const Friend &f);
    // Their reachability, e.g. "Behind NAT", and what it means.
    static QString reachText(const Friend &f);
    static QString reachToolTip(const Friend &f);
    // The address column: the live address, or who relays the connection
    // (relay, if known).
    static QString addressText(const Friend &f, const Friend *relay);
    // A friend request's "From" column and its tooltip: where it came
    // from, or who passed it on (via, if known).
    static QString requestFromText(const FriendRequest &r, const Friend *via);
    static QString requestFromToolTip(const FriendRequest &r, const Friend *via);

private:
    void sync();
    void updateOne(int serviceIndex);

    QPointer<FriendsService> m_service;
    QList<Friend> m_rows;
};
