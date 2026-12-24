// SPDX-License-Identifier: GPL-3.0-or-later
#include "models/TransfersModel.h"

#include "client/FriendsService.h"
#include "client/TransfersService.h"

#include <QLocale>
#include <QSet>

#include <algorithm>
#include <cmath>
#include <limits>

using namespace Qt::StringLiterals;

namespace {

QString size(qint64 bytes)
{
    return QLocale().formattedDataSize(bytes, 1, QLocale::DataSizeIecFormat);
}

QString percent(qint64 done, qint64 total)
{
    if (total <= 0)
        return done >= total ? u"100%"_s : u"0%"_s;
    // Floor, so 99.96% doesn't show as done.
    return QLocale().toString(int(done * 100 / total)) + u'%';
}

double fraction(qint64 done, qint64 total)
{
    return total <= 0 ? 1.0 : qBound(0.0, double(done) / double(total), 1.0);
}

qint64 etaFor(qint64 left, double rate)
{
    return rate > 0 ? qint64(double(left) / rate) : -1;
}

QString joinPath(const QString &dir, const QString &name)
{
    if (dir.isEmpty())
        return name;
    const QChar sep = dir.contains(u'\\') ? u'\\' : u'/';
    return dir.endsWith(sep) ? dir + name : dir + sep + name;
}

// Sort order of states: what needs attention first.
int stateRank(const QString &state)
{
    static const QStringList order{u"active"_s, u"queued"_s, u"paused"_s, u"failed"_s,
                                   u"completed"_s};
    const int i = int(order.indexOf(state));
    return i < 0 ? int(order.size()) : i;
}

} // namespace

// --- DownloadsModel ----------------------------------------------------------
// internalId: 0 for top-level rows, top row + 1 for a folder download's files.

DownloadsModel::DownloadsModel(TransfersService *transfers, FriendsService *friends,
                               QObject *parent)
    : QAbstractItemModel(parent)
    , m_transfers(transfers)
    , m_friends(friends)
{
    connect(transfers, &TransfersService::downloadsReset, this, &DownloadsModel::rebuild);
    connect(transfers, &TransfersService::downloadChanged, this,
            [this](int row) { rowsChanged({row}); });
    connect(transfers, &TransfersService::progressChanged, this, &DownloadsModel::rowsChanged);
    if (friends) {
        auto refresh = [this] {
            if (!m_top.isEmpty())
                Q_EMIT dataChanged(index(0, FromColumn), index(rowCount() - 1, FromColumn));
        };
        connect(friends, &FriendsService::friendsReset, this, refresh);
        connect(friends, &FriendsService::friendUpdated, this, refresh);
    }
    rebuild();
}

void DownloadsModel::setFileIconProvider(std::function<QIcon(const QString &)> provider)
{
    m_icons = std::move(provider);
}

void DownloadsModel::rebuild()
{
    beginResetModel();
    m_top.clear();
    m_where.clear();
    m_groupTop.clear();
    m_counted.clear();
    const QList<Download> &all = m_transfers->downloads();
    QHash<qint64, int> groups; // group id -> top row
    for (int i = 0; i < all.size(); ++i) {
        const Download &d = all.at(i);
        if (d.groupId == 0) {
            Top t;
            t.row = i;
            t.position = d.position;
            m_top.append(t);
            continue;
        }
        auto it = groups.find(d.groupId);
        if (it == groups.end()) {
            it = groups.insert(d.groupId, int(m_top.size()));
            Top t;
            t.groupId = d.groupId;
            t.position = d.position;
            m_top.append(t);
        }
        Top &t = m_top[*it];
        t.members.append(i);
        t.position = std::min(t.position, d.position);
    }
    for (Top &t : m_top) {
        std::stable_sort(t.members.begin(), t.members.end(), [&all](int a, int b) {
            return all.at(a).position < all.at(b).position;
        });
    }
    std::stable_sort(m_top.begin(), m_top.end(),
                     [](const Top &a, const Top &b) { return a.position < b.position; });
    for (int r = 0; r < m_top.size(); ++r) {
        Top &t = m_top[r];
        if (t.groupId == 0) {
            m_where.insert(t.row, {r, -1});
            continue;
        }
        m_groupTop.insert(t.groupId, r);
        QSet<QString> friends;
        for (int c = 0; c < t.members.size(); ++c) {
            const int row = t.members.at(c);
            const Download &d = all.at(row);
            m_where.insert(row, {r, c});
            const Totals one = totalsOf(d);
            m_counted.insert(row, one);
            t.totals += one;
            if (!friends.contains(d.friendId)) {
                friends.insert(d.friendId);
                t.friendIds.append(d.friendId);
            }
        }
    }
    endResetModel();
}

void DownloadsModel::rowsChanged(const QList<int> &rows)
{
    QList<int> tops;
    const QList<Download> &all = m_transfers->downloads();
    for (int row : rows) {
        const auto it = m_where.constFind(row);
        if (it == m_where.cend())
            continue;
        const auto [top, child] = *it;
        if (child >= 0) {
            // Swap this file's old share of the folder's totals for its new one.
            Totals &counted = m_counted[row];
            const Totals now = totalsOf(all.at(row));
            Totals &tot = m_top[top].totals;
            tot -= counted;
            tot += now;
            counted = now;
            const QModelIndex parent = index(top, 0);
            Q_EMIT dataChanged(index(child, 0, parent), index(child, ColumnCount - 1, parent));
        }
        if (!tops.contains(top))
            tops.append(top);
    }
    for (int top : tops)
        Q_EMIT dataChanged(index(top, 0), index(top, ColumnCount - 1));
}

const Download *DownloadsModel::downloadAt(const QModelIndex &index) const
{
    if (!index.isValid() || index.model() != this || !m_transfers)
        return nullptr;
    const QList<Download> &all = m_transfers->downloads();
    if (index.internalId() == 0) {
        const Top &t = m_top.at(index.row());
        return t.groupId == 0 && t.row < all.size() ? &all.at(t.row) : nullptr;
    }
    const Top &t = m_top.at(int(index.internalId() - 1));
    const int row = t.members.value(index.row(), -1);
    return row >= 0 && row < all.size() ? &all.at(row) : nullptr;
}

const DownloadGroup *DownloadsModel::groupAt(const QModelIndex &index) const
{
    if (!index.isValid() || index.model() != this || index.internalId() != 0 || !m_transfers)
        return nullptr;
    const Top &t = m_top.at(index.row());
    return t.groupId == 0 ? nullptr : m_transfers->group(t.groupId);
}

QList<const Download *> DownloadsModel::downloadsAt(const QModelIndex &index) const
{
    if (const Download *d = downloadAt(index))
        return {d};
    QList<const Download *> out;
    if (!index.isValid() || index.model() != this || index.internalId() != 0 || !m_transfers)
        return out;
    const QList<Download> &all = m_transfers->downloads();
    for (int row : m_top.at(index.row()).members) {
        if (row < all.size())
            out.append(&all.at(row));
    }
    return out;
}

QModelIndex DownloadsModel::indexOfDownload(qint64 id) const
{
    if (!m_transfers)
        return {};
    const auto it = m_where.constFind(m_transfers->indexOf(id));
    if (it == m_where.cend())
        return {};
    const auto [top, child] = *it;
    return child < 0 ? index(top, 0) : index(child, 0, index(top, 0));
}

const DownloadsModel::Totals *DownloadsModel::groupTotals(const QModelIndex &index) const
{
    if (!index.isValid() || index.model() != this || index.internalId() != 0)
        return nullptr;
    const Top &t = m_top.at(index.row());
    return t.groupId == 0 ? nullptr : &t.totals;
}

QModelIndex DownloadsModel::indexOfGroup(qint64 id) const
{
    const int r = m_groupTop.value(id, -1);
    return r < 0 ? QModelIndex() : index(r, 0);
}

QModelIndex DownloadsModel::index(int row, int column, const QModelIndex &parent) const
{
    if (column < 0 || column >= ColumnCount || row < 0)
        return {};
    if (!parent.isValid())
        return row < m_top.size() ? createIndex(row, column, quintptr(0)) : QModelIndex();
    if (parent.internalId() != 0)
        return {};
    return row < m_top.at(parent.row()).members.size()
               ? createIndex(row, column, quintptr(parent.row() + 1))
               : QModelIndex();
}

QModelIndex DownloadsModel::parent(const QModelIndex &child) const
{
    if (!child.isValid() || child.internalId() == 0)
        return {};
    return createIndex(int(child.internalId() - 1), 0, quintptr(0));
}

int DownloadsModel::rowCount(const QModelIndex &parent) const
{
    if (!parent.isValid())
        return int(m_top.size());
    if (parent.internalId() != 0 || parent.column() != 0)
        return 0;
    return int(m_top.at(parent.row()).members.size());
}

int DownloadsModel::columnCount(const QModelIndex &) const
{
    return ColumnCount;
}

QString DownloadsModel::friendName(const QString &id) const
{
    if (m_friends) {
        if (const Friend *f = m_friends->findFriend(id))
            return f->displayName();
    }
    return id.left(8);
}

QString DownloadsModel::statusText(const Download &d)
{
    if (d.isCompleted())
        return tr("Completed");
    if (d.isFailed())
        return d.error.isEmpty() ? tr("Failed") : tr("Failed: %1").arg(d.error);
    if (d.isPaused())
        return d.error.isEmpty() ? tr("Paused") : tr("Paused: %1").arg(d.error);
    if (d.isActive()) {
        if (d.status == "connecting"_L1)
            return tr("Connecting");
        if (d.status == "checking"_L1)
            return tr("Checking");
        if (d.status == "finishing"_L1)
            return tr("Finishing");
        return tr("Downloading");
    }
    if (d.status == "waiting"_L1)
        return tr("Waiting for a source");
    if (!d.error.isEmpty())
        return tr("Queued (retrying: %1)").arg(d.error);
    return tr("Queued");
}

QString DownloadsModel::statusText(const Totals &tot, bool full)
{
    QString files;
    if (!full)
        files = tr("%1/%2").arg(tot.completed).arg(tot.files);
    else if (tot.files == 1)
        files = tr("%1 of 1 file").arg(tot.completed);
    else
        files = tr("%1 of %n files", nullptr, tot.files).arg(tot.completed);
    const QString state = tot.state();
    if (state == "active"_L1)
        return tr("Downloading (%1)").arg(files);
    if (state == "queued"_L1)
        return tr("Queued (%1)").arg(files);
    if (state == "paused"_L1)
        return tr("Paused (%1)").arg(files);
    if (state == "failed"_L1)
        return tr("%n failed", nullptr, tot.failed) + u" ("_s + files + u')';
    return tot.files == 1 ? tr("Completed (1 file)") : tr("Completed (%n files)", nullptr, tot.files);
}

QString DownloadsModel::Totals::state() const
{
    if (active > 0)
        return u"active"_s;
    if (queued > 0)
        return u"queued"_s;
    if (paused > 0)
        return u"paused"_s;
    if (failed > 0)
        return u"failed"_s;
    return u"completed"_s;
}

DownloadsModel::Totals &DownloadsModel::Totals::operator+=(const Totals &o)
{
    size += o.size;
    done += o.done;
    rate += o.rate;
    files += o.files;
    completed += o.completed;
    failed += o.failed;
    active += o.active;
    queued += o.queued;
    paused += o.paused;
    return *this;
}

DownloadsModel::Totals &DownloadsModel::Totals::operator-=(const Totals &o)
{
    size -= o.size;
    done -= o.done;
    rate -= o.rate;
    files -= o.files;
    completed -= o.completed;
    failed -= o.failed;
    active -= o.active;
    queued -= o.queued;
    paused -= o.paused;
    return *this;
}

DownloadsModel::Totals DownloadsModel::totalsOf(const Download &d)
{
    Totals t;
    t.files = 1;
    t.size = d.size;
    t.done = d.isCompleted() ? d.size : d.doneBytes;
    if (d.isActive()) {
        t.active = 1;
        // Whole bytes per second: sums of whole numbers stay exact however
        // often shares are added and taken out again.
        t.rate = std::round(d.bytesPerSec);
    } else if (d.isQueued()) {
        t.queued = 1;
    } else if (d.isPaused()) {
        t.paused = 1;
    } else if (d.isFailed()) {
        t.failed = 1;
    } else if (d.isCompleted()) {
        t.completed = 1;
    }
    return t;
}

DownloadsModel::Totals DownloadsModel::totals(const QList<const Download *> &downloads)
{
    Totals t;
    for (const Download *d : downloads)
        t += totalsOf(*d);
    return t;
}

QVariant DownloadsModel::data(const QModelIndex &index, int role) const
{
    if (!index.isValid() || index.model() != this)
        return {};
    if (const Download *d = downloadAt(index))
        return downloadData(*d, index.column(), role);
    if (index.internalId() == 0)
        return groupData(m_top.at(index.row()), index.column(), role);
    return {};
}

QVariant DownloadsModel::downloadData(const Download &d, int column, int role) const
{
    const qint64 done = d.isCompleted() ? d.size : d.doneBytes;
    switch (role) {
    case Qt::DisplayRole:
        switch (column) {
        case NameColumn:
            return d.name;
        case SizeColumn:
            return size(d.size);
        case ProgressColumn:
            return percent(done, d.size);
        case StatusColumn:
            return statusText(d);
        case SpeedColumn:
            return d.isActive() && d.bytesPerSec > 0 ? TransferFormat::rate(d.bytesPerSec)
                                                     : QString();
        case EtaColumn:
            return d.isActive() ? TransferFormat::eta(d.etaSeconds) : QString();
        case FromColumn: {
            const QString name = friendName(d.current.isEmpty() ? d.friendId : d.current);
            if (d.isActive() && d.sources > 1)
                return tr("%1 + %n more", nullptr, d.sources - 1).arg(name);
            return name;
        }
        case FolderColumn:
            return d.dir;
        }
        break;
    case ProgressRole:
        return fraction(done, d.size);
    case StateRole:
        return d.state;
    case SortRole:
        switch (column) {
        case NameColumn:
            return d.name.toLower();
        case SizeColumn:
            return d.size;
        case ProgressColumn:
            return fraction(done, d.size);
        case StatusColumn:
            return stateRank(d.state);
        case SpeedColumn:
            return d.isActive() ? d.bytesPerSec : 0.0;
        case EtaColumn:
            return d.isActive() && d.etaSeconds >= 0 ? d.etaSeconds
                                                     : std::numeric_limits<qint64>::max();
        case FromColumn:
            return friendName(d.friendId).toLower();
        case FolderColumn:
            return d.dir.toLower();
        }
        break;
    case Qt::DecorationRole:
        if (column == NameColumn && m_icons)
            return m_icons(d.name);
        break;
    case Qt::ForegroundRole:
        if (d.isFailed() || (d.isPaused() && !d.error.isEmpty()))
            return QColor(0xc0, 0x39, 0x2b);
        break;
    case Qt::TextAlignmentRole:
        if (column == SizeColumn || column == ProgressColumn || column == SpeedColumn
            || column == EtaColumn)
            return QVariant(Qt::AlignRight | Qt::AlignVCenter);
        break;
    case Qt::ToolTipRole:
        switch (column) {
        case NameColumn:
            if (d.isCompleted() && !d.path.isEmpty())
                return d.path;
            return d.relDir.isEmpty() ? d.name : d.relDir + u'/' + d.name;
        case SizeColumn:
        case ProgressColumn:
            return tr("%1 of %2 bytes").arg(QLocale().toString(done), QLocale().toString(d.size));
        case StatusColumn: {
            QString tip = !d.isFinished() && d.status == "waiting"_L1
                              ? tr("Waiting for a friend with the file to come online")
                              : statusText(d);
            if (d.sequential && !d.isFinished())
                tip += u'\n' + tr("Downloading in order, so the start of the file can be "
                                   "opened before it finishes");
            return tip;
        }
        case FromColumn: {
            QStringList lines;
            if (d.isActive() && d.sources > 1)
                lines.append(tr("Coming from %n friends at once", nullptr, d.sources));
            if (!d.current.isEmpty() && d.current != d.friendId)
                lines.append(tr("Added from %1").arg(friendName(d.friendId)));
            if (!lines.isEmpty())
                return lines.join(u'\n');
            break;
        }
        case FolderColumn:
            return d.dir;
        }
        break;
    }
    return {};
}

QVariant DownloadsModel::groupData(const Top &t, int column, int role) const
{
    const DownloadGroup *g = m_transfers ? m_transfers->group(t.groupId) : nullptr;
    const Totals &tot = t.totals;
    const QString name = g ? g->name : QString();
    switch (role) {
    case Qt::DisplayRole:
        switch (column) {
        case NameColumn:
            return name;
        case SizeColumn:
            return size(tot.size);
        case ProgressColumn:
            return percent(tot.done, tot.size);
        case StatusColumn:
            return statusText(tot, false);
        case SpeedColumn:
            return tot.rate > 0 ? TransferFormat::rate(tot.rate) : QString();
        case EtaColumn:
            return tot.active > 0 ? TransferFormat::eta(etaFor(tot.size - tot.done, tot.rate))
                                  : QString();
        case FromColumn: {
            QStringList names;
            for (const QString &id : t.friendIds) {
                const QString n = friendName(id);
                if (!names.contains(n))
                    names.append(n);
            }
            return names.join(u", "_s);
        }
        case FolderColumn:
            return g ? joinPath(g->dir, name) : QString();
        }
        break;
    case ProgressRole:
        return fraction(tot.done, tot.size);
    case StateRole:
        return tot.state();
    case SortRole:
        switch (column) {
        case NameColumn:
            return name.toLower();
        case SizeColumn:
            return tot.size;
        case ProgressColumn:
            return fraction(tot.done, tot.size);
        case StatusColumn:
            return stateRank(tot.state());
        case SpeedColumn:
            return tot.rate;
        case EtaColumn: {
            const qint64 eta = etaFor(tot.size - tot.done, tot.rate);
            return eta >= 0 ? eta : std::numeric_limits<qint64>::max();
        }
        case FolderColumn:
            return g ? g->dir.toLower() : QString();
        }
        return {};
    case Qt::DecorationRole:
        if (column == NameColumn && !m_folderIcon.isNull())
            return m_folderIcon;
        break;
    case Qt::ForegroundRole:
        if (tot.failed > 0)
            return QColor(0xc0, 0x39, 0x2b);
        break;
    case Qt::TextAlignmentRole:
        if (column == SizeColumn || column == ProgressColumn || column == SpeedColumn
            || column == EtaColumn)
            return QVariant(Qt::AlignRight | Qt::AlignVCenter);
        break;
    case Qt::ToolTipRole:
        if (column == SizeColumn || column == ProgressColumn)
            return tr("%1 of %2 bytes").arg(QLocale().toString(tot.done), QLocale().toString(tot.size));
        if (column == StatusColumn)
            return statusText(tot, true);
        if (column == FolderColumn && g)
            return joinPath(g->dir, name);
        break;
    }
    return {};
}

QVariant DownloadsModel::headerData(int section, Qt::Orientation orientation, int role) const
{
    if (orientation != Qt::Horizontal || role != Qt::DisplayRole)
        return {};
    switch (section) {
    case NameColumn:
        return tr("Name");
    case SizeColumn:
        return tr("Size");
    case ProgressColumn:
        return tr("Progress");
    case StatusColumn:
        return tr("Status");
    case SpeedColumn:
        return tr("Speed");
    case EtaColumn:
        return tr("Time left");
    case FromColumn:
        return tr("From");
    case FolderColumn:
        return tr("Saved to");
    }
    return {};
}

Qt::ItemFlags DownloadsModel::flags(const QModelIndex &index) const
{
    Qt::ItemFlags f = QAbstractItemModel::flags(index);
    if (const Download *d = downloadAt(index); d && d->isCompleted())
        f |= Qt::ItemIsDragEnabled;
    return f;
}

// --- UploadsModel ------------------------------------------------------------

UploadsModel::UploadsModel(TransfersService *transfers, FriendsService *friends, QObject *parent)
    : QAbstractTableModel(parent)
    , m_transfers(transfers)
    , m_friends(friends)
{
    connect(transfers, &TransfersService::uploadsChanged, this, &UploadsModel::update);
    if (friends) {
        auto refresh = [this] {
            if (!m_uploads.isEmpty())
                Q_EMIT dataChanged(index(0, ToColumn), index(rowCount() - 1, ToColumn));
        };
        connect(friends, &FriendsService::friendsReset, this, refresh);
        connect(friends, &FriendsService::friendUpdated, this, refresh);
    }
    update();
}

void UploadsModel::setFileIconProvider(std::function<QIcon(const QString &)> provider)
{
    m_icons = std::move(provider);
}

void UploadsModel::update()
{
    // Only uploads in progress: the daemon also lists those that finished
    // recently, which aren't worth a row once they're done.
    QList<Upload> next;
    for (const Upload &u : m_transfers->uploads()) {
        if (u.active)
            next.append(u);
    }
    // Rows are updated in place, whatever order the daemon lists them in, so
    // selections survive and nothing moves.
    const auto find = [](const QList<Upload> &list, const Upload &u) {
        return std::find_if(list.begin(), list.end(), [&u](const Upload &o) {
            return o.friendId == u.friendId && o.hash == u.hash && o.shareId == u.shareId && o.path == u.path;
        });
    };
    for (int i = int(m_uploads.size()) - 1; i >= 0; --i) {
        if (find(next, m_uploads.at(i)) != next.end())
            continue;
        beginRemoveRows({}, i, i);
        m_uploads.removeAt(i);
        endRemoveRows();
    }
    QList<Upload> added;
    for (const Upload &u : std::as_const(next)) {
        const auto it = find(m_uploads, u);
        if (it == m_uploads.end())
            added.append(u);
        else
            m_uploads[it - m_uploads.begin()] = u;
    }
    if (!m_uploads.isEmpty())
        Q_EMIT dataChanged(index(0, 0), index(rowCount() - 1, ColumnCount - 1));
    if (!added.isEmpty()) {
        beginInsertRows({}, int(m_uploads.size()), int(m_uploads.size() + added.size()) - 1);
        m_uploads.append(added);
        endInsertRows();
    }
}

const Upload *UploadsModel::uploadAt(const QModelIndex &index) const
{
    if (!index.isValid() || index.model() != this || index.row() >= m_uploads.size())
        return nullptr;
    return &m_uploads.at(index.row());
}

int UploadsModel::rowCount(const QModelIndex &parent) const
{
    return parent.isValid() ? 0 : int(m_uploads.size());
}

int UploadsModel::columnCount(const QModelIndex &parent) const
{
    return parent.isValid() ? 0 : ColumnCount;
}

QVariant UploadsModel::data(const QModelIndex &index, int role) const
{
    const Upload *u = uploadAt(index);
    if (!u)
        return {};
    auto friendName = [this](const QString &id) {
        if (m_friends) {
            if (const Friend *f = m_friends->findFriend(id))
                return f->displayName();
        }
        return id.left(8);
    };
    const QString where = u->partial ? tr("(you're downloading it too)") : u->shareName + u'/' + u->path;
    switch (role) {
    case Qt::DisplayRole:
        switch (index.column()) {
        case NameColumn:
            return u->name;
        case SizeColumn:
            return size(u->size);
        case SentColumn:
            return size(u->bytes);
        case SpeedColumn:
            return TransferFormat::rate(u->bytesPerSec);
        case ToColumn:
            return friendName(u->friendId);
        case ShareColumn:
            return where;
        }
        break;
    case SortRole:
        switch (index.column()) {
        case NameColumn:
            return u->name.toLower();
        case SizeColumn:
            return u->size;
        case SentColumn:
            return u->bytes;
        case SpeedColumn:
            return u->bytesPerSec;
        case ToColumn:
            return friendName(u->friendId).toLower();
        case ShareColumn:
            return where.toLower();
        }
        break;
    case Qt::DecorationRole:
        if (index.column() == NameColumn && m_icons)
            return m_icons(u->name);
        break;
    case Qt::TextAlignmentRole:
        if (index.column() == SizeColumn || index.column() == SentColumn)
            return QVariant(Qt::AlignRight | Qt::AlignVCenter);
        break;
    case Qt::ToolTipRole:
        if (index.column() == ShareColumn)
            return where;
        if (index.column() == SentColumn)
            return tr("%1 bytes sent since %2")
                .arg(QLocale().toString(u->bytes),
                     QLocale().toString(u->startedAt.toLocalTime(), QLocale::ShortFormat));
        break;
    }
    return {};
}

QVariant UploadsModel::headerData(int section, Qt::Orientation orientation, int role) const
{
    if (orientation != Qt::Horizontal || role != Qt::DisplayRole)
        return {};
    switch (section) {
    case NameColumn:
        return tr("Name");
    case SizeColumn:
        return tr("Size");
    case SentColumn:
        return tr("Sent");
    case SpeedColumn:
        return tr("Speed");
    case ToColumn:
        return tr("To");
    case ShareColumn:
        return tr("From share");
    }
    return {};
}
