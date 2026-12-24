// SPDX-License-Identifier: GPL-3.0-or-later
#include "models/FriendsModel.h"

#include "client/FriendsService.h"
#include "models/StatusIcon.h"

#include <QLocale>

#include <algorithm>

using namespace Qt::StringLiterals;

FriendsModel::FriendsModel(FriendsService *service, QObject *parent)
    : QAbstractTableModel(parent)
    , m_service(service)
{
    connect(service, &FriendsService::friendsReset, this, &FriendsModel::sync);
    connect(service, &FriendsService::friendUpdated, this, &FriendsModel::updateOne);
    sync();
}

int FriendsModel::rowCount(const QModelIndex &parent) const
{
    return parent.isValid() ? 0 : int(m_rows.size());
}

int FriendsModel::columnCount(const QModelIndex &parent) const
{
    return parent.isValid() ? 0 : ColumnCount;
}

const Friend *FriendsModel::friendAt(int row) const
{
    return row >= 0 && row < m_rows.size() ? &m_rows[row] : nullptr;
}

int FriendsModel::rowOf(const QString &id) const
{
    for (int i = 0; i < m_rows.size(); ++i) {
        if (m_rows[i].id == id)
            return i;
    }
    return -1;
}

QString FriendsModel::statusText(const Friend &f, const Friend *requestVia)
{
    if (f.isOnline())
        return tr("Online");
    if (f.requestSent && !f.requestVia.isEmpty())
        return requestVia ? tr("Waiting for them to accept (sent through %1)").arg(requestVia->displayName())
                          : tr("Waiting for them to accept (sent through a friend)");
    if (f.requestSent)
        return tr("Waiting for them to accept");
    if (f.isConnecting())
        return tr("Connecting…");
    if (f.lastSeenAt.isValid()) {
        // Just the time for today, just the date before that; the tooltip
        // has both.
        const QDateTime seen = f.lastSeenAt.toLocalTime();
        const QString when = seen.date() == QDate::currentDate()
                                 ? QLocale().toString(seen.time(), QLocale::ShortFormat)
                                 : QLocale().toString(seen.date(), QLocale::ShortFormat);
        return tr("Last seen %1").arg(when);
    }
    return tr("Never connected");
}

QString FriendsModel::latencyText(const Friend &f)
{
    if (!f.isOnline() || f.latencyMs < 0)
        return {};
    if (f.latencyMs < 1)
        return tr("<1 ms");
    return tr("%1 ms").arg(qRound(f.latencyMs));
}

QString FriendsModel::sharedText(const Friend &f)
{
    if (f.listState == "none"_L1 || f.listState.isEmpty())
        return f.isOnline() ? tr("Receiving list…") : QString();
    if (f.listState == "syncing"_L1 && f.sharedFiles == 0)
        return tr("Receiving list…");
    if (f.sharedFiles == 0)
        return tr("Nothing");
    const QString size = QLocale().formattedDataSize(f.sharedBytes, 1, QLocale::DataSizeIecFormat);
    if (f.sharedFiles == 1)
        return tr("1 file, %1").arg(size);
    return tr("%1 files, %2").arg(QLocale().toString(f.sharedFiles), size);
}

QString FriendsModel::reachText(const Friend &f)
{
    if (f.reach == "public"_L1)
        return f.reachPort == "closed"_L1 ? tr("Public, firewalled") : tr("Public");
    if (f.reach == "mapped"_L1)
        return tr("Port mapped");
    if (f.reach == "nat"_L1)
        return f.reachPort == "open"_L1 ? tr("NAT, port open") : tr("Behind NAT");
    if (f.reach == "symmetric"_L1)
        return tr("Symmetric NAT");
    if (f.reach == "cgnat"_L1)
        return tr("Carrier-grade NAT");
    return {};
}

QString FriendsModel::addressText(const Friend &f, const Friend *relay)
{
    if (f.isOnline() && f.via == "relayed"_L1)
        return relay ? tr("Relayed by %1").arg(relay->displayName()) : tr("Relayed");
    return f.address;
}

QString FriendsModel::requestFromText(const FriendRequest &r, const Friend *via)
{
    if (r.via.isEmpty())
        return r.address;
    if (r.introduced)
        return via ? tr("Introduced by %1").arg(via->displayName()) : tr("Introduced by a friend");
    return via ? tr("Via %1").arg(via->displayName()) : tr("Via a friend");
}

QString FriendsModel::requestFromToolTip(const FriendRequest &r, const Friend *via)
{
    if (r.via.isEmpty())
        return {};
    const QString name = via ? via->displayName() : tr("A friend");
    if (r.introduced)
        return tr("%1, a friend of both of you, suggested you to this person, who then sent you a "
                  "friend request.")
            .arg(name);
    return tr("%1 passed this request on, because they're friends with both of you and the "
              "request couldn't reach you directly. Only accept it if you know this person.")
        .arg(name);
}

QString FriendsModel::reachToolTip(const Friend &f)
{
    if (f.reach == "public"_L1)
        return f.reachPort == "closed"_L1
                   ? tr("They have a public address, but a firewall blocks incoming connections.")
                   : tr("They have a public address: anyone can connect to them.");
    if (f.reach == "mapped"_L1)
        return tr("Their router forwards Relvia's port automatically: anyone can connect to them.");
    if (f.reach == "nat"_L1)
        return f.reachPort == "open"_L1
                   ? tr("They're behind a router whose port is open: anyone can connect to them.")
                   : tr("They're behind a router (NAT) without an open port. Friends with an open "
                        "port can connect to them, and others can when a friend you both have "
                        "introduces you.");
    if (f.reach == "symmetric"_L1)
        return tr("They're behind a symmetric NAT: only friends with an open port can connect to "
                  "them, and introductions rarely work.");
    if (f.reach == "cgnat"_L1)
        return tr("They're behind carrier-grade NAT (their provider shares one address among many "
                  "customers): only friends with an open port can connect to them.");
    return tr("Not known yet. Friends tell each other once they've worked it out.");
}

QVariant FriendsModel::data(const QModelIndex &index, int role) const
{
    const Friend *f = friendAt(index.row());
    if (!f || index.column() < 0 || index.column() >= ColumnCount)
        return {};

    switch (role) {
    case IdRole:
        return f->id;
    case OnlineRole:
        return f->isOnline();
    case Qt::DisplayRole:
        switch (index.column()) {
        case NameColumn:
            return f->fullName();
        case StatusColumn:
            return statusText(*f, m_service ? m_service->findFriend(f->requestVia) : nullptr);
        case SharedColumn:
            return sharedText(*f);
        case LatencyColumn:
            return latencyText(*f);
        case ReachColumn:
            return reachText(*f);
        case AddressColumn:
            return addressText(*f, m_service ? m_service->findFriend(f->relayedBy) : nullptr);
        case FingerprintColumn:
            return f->fingerprint;
        }
        break;
    case SortRole:
        switch (index.column()) {
        case NameColumn:
            return f->displayName().toLower();
        case StatusColumn:
            // Online first, then pending, then by last seen.
            {
                const qint64 rank = f->isOnline() ? 0 : (f->isConnecting() || f->requestSent) ? 1 : 2;
                const qint64 seen = f->lastSeenAt.isValid() ? f->lastSeenAt.toSecsSinceEpoch() : 0;
                return rank * 100'000'000'000LL + (10'000'000'000LL - seen);
            }
        case SharedColumn:
            return f->sharedBytes;
        case LatencyColumn:
            return f->latencyMs < 0 ? 1e12 : f->latencyMs;
        case ReachColumn:
            return reachText(*f);
        case AddressColumn:
            return addressText(*f, m_service ? m_service->findFriend(f->relayedBy) : nullptr);
        case FingerprintColumn:
            return f->fingerprint;
        }
        break;
    case Qt::DecorationRole:
        if (index.column() == NameColumn) {
            const QColor c = f->isOnline()                         ? StatusIcon::online()
                             : (f->isConnecting() || f->requestSent) ? StatusIcon::pending()
                                                                     : StatusIcon::offline();
            return StatusIcon::dot(c);
        }
        if (index.column() == StatusColumn && !f->isOnline() && !f->unreachable.isEmpty())
            return StatusIcon::warning();
        if (index.column() == StatusColumn && m_service && m_service->runsNewerRelvia(*f))
            return StatusIcon::newer();
        break;
    case Qt::ToolTipRole:
        switch (index.column()) {
        case StatusColumn:
            if (f->requestSent && !f->requestVia.isEmpty()) {
                const Friend *by = m_service ? m_service->findFriend(f->requestVia) : nullptr;
                return by ? tr("%1, a friend you both have, passed your friend request on to them. "
                               "You'll connect once they accept it.")
                                .arg(by->displayName())
                          : tr("A friend you both have passed your friend request on to them. "
                               "You'll connect once they accept it.");
            }
            if (f->requestSent)
                return tr("Your friend request reached them. You'll connect once they accept it.");
            if (!f->isOnline()) {
                QStringList lines;
                if (!f->unreachable.isEmpty())
                    lines << f->unreachable << QString();
                if (f->lastSeenAt.isValid())
                    lines << tr("Last seen %1").arg(QLocale().toString(f->lastSeenAt.toLocalTime(),
                                                                       QLocale::LongFormat));
                if (!f->lastError.isEmpty())
                    lines << tr("Last connection attempt: %1").arg(f->lastError);
                if (!lines.isEmpty())
                    return lines.join(u'\n');
            }
            if (f->isOnline()) {
                QStringList lines;
                if (f->connectedAt.isValid())
                    lines << tr("Connected since %1")
                                 .arg(QLocale().toString(f->connectedAt.toLocalTime(),
                                                         QLocale::ShortFormat));
                if (m_service && m_service->runsNewerRelvia(*f))
                    lines << tr("Running Relvia %1, newer than yours (%2)")
                                 .arg(f->version, m_service->daemonVersion());
                else if (!f->version.isEmpty())
                    lines << tr("Running Relvia %1").arg(f->version);
                if (f->via == "lan"_L1) {
                    lines << tr("Found on your local network.");
                } else if (f->via == "introduced"_L1) {
                    const Friend *by = m_service ? m_service->findFriend(f->introducedBy) : nullptr;
                    lines << (by ? tr("Introduced by %1, a friend you both have.").arg(by->displayName())
                                 : tr("Introduced by a friend you both have."));
                } else if (f->via == "relayed"_L1) {
                    const Friend *by = m_service ? m_service->findFriend(f->relayedBy) : nullptr;
                    const QString name = by ? by->displayName() : tr("a friend you both have");
                    lines << tr("Relayed by %1: neither of you can reach the other directly. The "
                                "connection is encrypted between the two of you, but its speed is "
                                "limited by %1's connection and relay limit. Relvia switches to a "
                                "direct connection by itself when one becomes possible.")
                                 .arg(name);
                }
                if (!lines.isEmpty())
                    return lines.join(u'\n');
            }
            break;
        case ReachColumn:
            return reachToolTip(*f);
        case AddressColumn:
            if (f->isOnline() && f->via == "relayed"_L1)
                return tr("Connected through a friend you both have. They pass on your "
                          "encrypted traffic but can't read it.");
            if (!f->addresses.isEmpty())
                return tr("Known addresses:\n%1").arg(f->addresses.join(u'\n'));
            break;
        case SharedColumn:
            if (f->listState == "error"_L1)
                return tr("Updating their list failed: %1\nShowing the copy from %2.")
                    .arg(f->listError, QLocale().toString(f->listSyncedAt.toLocalTime(),
                                                          QLocale::ShortFormat));
            if (f->listSyncedAt.isValid())
                return tr("List received %1")
                    .arg(QLocale().toString(f->listSyncedAt.toLocalTime(), QLocale::ShortFormat));
            break;
        }
        break;
    }
    return {};
}

QVariant FriendsModel::headerData(int section, Qt::Orientation orientation, int role) const
{
    if (orientation != Qt::Horizontal || role != Qt::DisplayRole)
        return {};
    switch (section) {
    case NameColumn:
        return tr("Name");
    case StatusColumn:
        return tr("Status");
    case SharedColumn:
        return tr("Shared");
    case LatencyColumn:
        return tr("Latency");
    case ReachColumn:
        return tr("Reachability");
    case AddressColumn:
        return tr("Address");
    case FingerprintColumn:
        return tr("Fingerprint");
    }
    return {};
}

void FriendsModel::sync()
{
    const QList<Friend> next = m_service ? m_service->friends() : QList<Friend>();

    // Remove rows that are gone (from the end, so indexes stay valid).
    for (int i = int(m_rows.size()) - 1; i >= 0; --i) {
        const QString &id = m_rows[i].id;
        const bool kept = std::any_of(next.begin(), next.end(), [&](const Friend &f) { return f.id == id; });
        if (!kept) {
            beginRemoveRows({}, i, i);
            m_rows.removeAt(i);
            endRemoveRows();
        }
    }
    // Update the rest and append new ones.
    for (const Friend &f : next) {
        const int row = rowOf(f.id);
        if (row >= 0) {
            m_rows[row] = f;
            Q_EMIT dataChanged(index(row, 0), index(row, ColumnCount - 1));
        } else {
            const int at = int(m_rows.size());
            beginInsertRows({}, at, at);
            m_rows.append(f);
            endInsertRows();
        }
    }
}

void FriendsModel::updateOne(int serviceIndex)
{
    if (!m_service || serviceIndex < 0 || serviceIndex >= m_service->friends().size())
        return;
    const Friend &f = m_service->friends().at(serviceIndex);
    const int row = rowOf(f.id);
    if (row < 0) {
        sync();
        return;
    }
    m_rows[row] = f;
    Q_EMIT dataChanged(index(row, 0), index(row, ColumnCount - 1));
}
