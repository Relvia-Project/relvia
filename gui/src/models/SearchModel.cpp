// SPDX-License-Identifier: GPL-3.0-or-later
#include "models/SearchModel.h"

#include "client/FriendsService.h"
#include "models/StatusIcon.h"

#include <QLocale>

#include <algorithm>
#include <numeric>
#include <utility>

using namespace Qt::StringLiterals;

// internalId: 0 for result rows, the result's key (never 0) for copies.

SearchModel::SearchModel(FriendsService *friends, QObject *parent)
    : QAbstractItemModel(parent)
    , m_friends(friends)
{
    if (friends) {
        // Names and online states shown in rows come from the friend list.
        auto refresh = [this] {
            if (!m_results.results.isEmpty())
                Q_EMIT dataChanged(index(0, 0), index(rowCount() - 1, ColumnCount - 1));
        };
        connect(friends, &FriendsService::friendsReset, this, refresh);
        connect(friends, &FriendsService::friendUpdated, this, refresh);
    }
}

void SearchModel::setFileIconProvider(std::function<QIcon(const QString &)> provider)
{
    m_icons = std::move(provider);
}

void SearchModel::setMarkProvider(std::function<Mark(const SearchResult &)> provider)
{
    m_marks = std::move(provider);
    refreshMarks();
}

void SearchModel::refreshMarks()
{
    m_markCache.clear();
    if (m_results.results.isEmpty())
        return;
    Q_EMIT dataChanged(index(0, 0), index(rowCount() - 1, ColumnCount - 1),
                       {Qt::ForegroundRole, Qt::ToolTipRole});
    for (int i = 0; i < rowCount(); ++i) {
        const QModelIndex parent = index(i, 0);
        if (const int n = rowCount(parent); n > 0)
            Q_EMIT dataChanged(index(0, 0, parent), index(n - 1, ColumnCount - 1, parent),
                               {Qt::ForegroundRole, Qt::ToolTipRole});
    }
}

SearchModel::Mark SearchModel::markOf(const SearchResult &r) const
{
    if (r.folder)
        return {};
    if (m_marks)
        return m_marks(r);
    if (r.have.isValid())
        return {Mark::Have, tr("You already have this file: %1").arg(r.have.displayPath())};
    return {};
}

const SearchModel::Mark &SearchModel::cachedMark(qsizetype row) const
{
    if (m_markCache.size() != m_results.results.size())
        m_markCache.resize(m_results.results.size());
    std::optional<Mark> &mark = m_markCache[row];
    if (!mark)
        mark = markOf(m_results.results[row]);
    return *mark;
}

void SearchModel::setResults(const SearchResults &results)
{
    beginResetModel();
    m_results = results;
    m_keys.resize(results.results.size());
    std::iota(m_keys.begin(), m_keys.end(), quintptr(1));
    setKeys();
    m_markCache.clear();
    endResetModel();
}

void SearchModel::setKeys()
{
    m_rowOfKey.clear();
    for (int i = 0; i < m_keys.size(); ++i)
        m_rowOfKey.insert(m_keys[i], i);
}

bool SearchModel::updateResults(const SearchResults &results)
{
    QHash<QString, const SearchResult *> next;
    for (const SearchResult &r : results.results)
        next.insert(r.key(), &r);
    QList<SearchResult> &rows = m_results.results;
    const auto kept = std::count_if(rows.begin(), rows.end(),
                                    [&next](const SearchResult &r) { return next.contains(r.key()); });
    if (kept != next.size())
        return false;

    m_markCache.clear();
    for (int i = int(rows.size()) - 1; i >= 0; --i) {
        if (next.contains(rows[i].key()))
            continue;
        beginRemoveRows({}, i, i);
        rows.removeAt(i);
        m_keys.removeAt(i);
        setKeys();
        endRemoveRows();
    }

    const auto same = [](const SearchLocation &a, const SearchLocation &b) {
        return a.friendId == b.friendId && a.shareId == b.shareId && a.path == b.path && a.name == b.name;
    };
    for (int i = 0; i < rows.size(); ++i) {
        SearchResult r = *next.value(rows[i].key());
        // The copies keep their order too, with new ones at the end.
        const QList<SearchLocation> old = rows[i].locations;
        const auto was = [&](const SearchLocation &l) {
            return std::find_if(old.begin(), old.end(), [&](const SearchLocation &o) { return same(o, l); })
                   - old.begin();
        };
        std::stable_sort(r.locations.begin(), r.locations.end(),
                         [&](const SearchLocation &a, const SearchLocation &b) { return was(a) < was(b); });
        const QModelIndex parent = index(i, 0);
        const int children = rowCount(parent);
        if (std::equal(old.begin(), old.end(), r.locations.begin(), r.locations.end(), same)) {
            rows[i] = r;
            if (children > 0)
                Q_EMIT dataChanged(index(0, 0, parent), index(children - 1, ColumnCount - 1, parent));
            continue;
        }
        if (children > 0) {
            beginRemoveRows(parent, 0, children - 1);
            rows[i].locations.clear();
            endRemoveRows();
        }
        const QList<SearchLocation> copies = std::exchange(r.locations, {});
        rows[i] = r;
        if (copies.size() > 1) {
            beginInsertRows(parent, 0, int(copies.size()) - 1);
            rows[i].locations = copies;
            endInsertRows();
        } else {
            rows[i].locations = copies;
        }
    }
    m_results.total = results.total;
    m_results.totalFiles = results.totalFiles;
    m_results.elapsedMs = results.elapsedMs;
    if (!rows.isEmpty())
        Q_EMIT dataChanged(index(0, 0), index(rowCount() - 1, ColumnCount - 1));
    return true;
}

void SearchModel::clear()
{
    setResults({});
}

const SearchResult *SearchModel::resultAt(const QModelIndex &index) const
{
    if (!index.isValid() || index.model() != this)
        return nullptr;
    const qsizetype row = index.internalId() == 0 ? index.row() : rowOfKey(index.internalId());
    return row >= 0 && row < m_results.results.size() ? &m_results.results[row] : nullptr;
}

const SearchLocation *SearchModel::locationAt(const QModelIndex &index) const
{
    const SearchResult *r = resultAt(index);
    if (!r)
        return nullptr;
    const qsizetype i = index.internalId() == 0 ? 0 : index.row();
    return i >= 0 && i < r->locations.size() ? &r->locations[i] : nullptr;
}

QModelIndex SearchModel::indexOfKey(const QString &key) const
{
    for (int i = 0; i < m_results.results.size(); ++i) {
        if (m_results.results[i].key() == key)
            return index(i, 0);
    }
    return {};
}

QModelIndex SearchModel::index(int row, int column, const QModelIndex &parent) const
{
    if (column < 0 || column >= ColumnCount || row < 0)
        return {};
    if (!parent.isValid())
        return row < m_results.results.size() ? createIndex(row, column, quintptr(0)) : QModelIndex();
    if (parent.internalId() != 0)
        return {};
    const SearchResult &r = m_results.results[parent.row()];
    return row < r.locations.size() ? createIndex(row, column, m_keys[parent.row()]) : QModelIndex();
}

QModelIndex SearchModel::parent(const QModelIndex &child) const
{
    if (!child.isValid() || child.internalId() == 0)
        return {};
    const int row = rowOfKey(child.internalId());
    return row < 0 ? QModelIndex() : createIndex(row, 0, quintptr(0));
}

int SearchModel::rowCount(const QModelIndex &parent) const
{
    if (!parent.isValid())
        return int(m_results.results.size());
    if (parent.internalId() != 0 || parent.column() != 0)
        return 0;
    const SearchResult &r = m_results.results[parent.row()];
    // A single copy needs no child row: the result row shows it.
    return r.locations.size() > 1 ? int(r.locations.size()) : 0;
}

int SearchModel::columnCount(const QModelIndex &) const
{
    return ColumnCount;
}

QString SearchModel::friendName(const QString &id) const
{
    if (m_friends) {
        if (const Friend *f = m_friends->findFriend(id))
            return f->displayName();
    }
    return id.left(8);
}

QString SearchModel::sourcesText(const SearchResult &r) const
{
    if (r.sources == 1 && !r.locations.isEmpty()) {
        const SearchLocation &l = r.locations.first();
        return l.online ? friendName(l.friendId) : tr("%1 (offline)").arg(friendName(l.friendId));
    }
    const QString n = r.sources == 1 ? tr("1 friend") : tr("%1 friends").arg(r.sources);
    if (r.online == r.sources)
        return n;
    return tr("%1, %2 online").arg(n).arg(r.online);
}

QVariant SearchModel::data(const QModelIndex &index, int role) const
{
    const SearchResult *r = resultAt(index);
    if (!r)
        return {};
    if (role == KeyRole)
        return r->key();
    if (role == IsResultRole)
        return index.internalId() == 0;
    if (role == Qt::ForegroundRole || (role == Qt::ToolTipRole && index.column() == NameColumn)) {
        // Ours or on its way: a different colour on the result and its copies.
        const Mark &mark = cachedMark(r - m_results.results.constData());
        if (mark.kind != Mark::None) {
            if (role == Qt::ForegroundRole)
                return mark.kind == Mark::Have ? StatusIcon::alreadyHave() : StatusIcon::downloading();
            const QVariant more = index.internalId() == 0 ? resultData(*r, NameColumn, role) : QVariant();
            return more.isValid() ? mark.text + u"\n\n"_s + more.toString() : mark.text;
        }
    }
    if (index.internalId() == 0)
        return resultData(*r, index.column(), role);
    const SearchLocation *l = locationAt(index);
    return l ? locationData(*l, index.column(), role) : QVariant();
}

QVariant SearchModel::resultData(const SearchResult &r, int column, int role) const
{
    const SearchLocation *first = r.locations.isEmpty() ? nullptr : &r.locations.first();
    switch (role) {
    case Qt::DisplayRole:
        switch (column) {
        case NameColumn:
            if (r.folder)
                return (r.folder->files == 1 ? tr("%1 (1 file)") : tr("%1 (%2 files)"))
                    .arg(r.name, QLocale().toString(r.folder->files));
            return r.name;
        case SizeColumn:
            return QLocale().formattedDataSize(r.size, 1, QLocale::DataSizeIecFormat);
        case TypeColumn:
            if (r.folder)
                return r.folder->path.isEmpty() ? tr("Shared folder") : tr("Folder");
            return FileKinds::label(r.kind);
        case SourcesColumn:
            return sourcesText(r);
        case FolderColumn:
            if (r.copies > 1)
                return tr("%1 copies").arg(r.copies);
            if (r.folder && r.folder->path.isEmpty())
                return {}; // it isn't in one
            return first ? first->displayPath() : QString();
        }
        break;
    case SortRole:
        switch (column) {
        case NameColumn:
            return r.name.toLower();
        case SizeColumn:
            return r.size;
        case TypeColumn:
            return r.folder ? u"folder"_s : r.kind;
        case SourcesColumn:
            return r.online * 10000 + r.sources;
        case FolderColumn:
            return first ? first->displayPath().toLower() : QString();
        }
        break;
    case Qt::DecorationRole:
        if (column == NameColumn && r.folder)
            return m_folderIcon;
        if (column == NameColumn && m_icons)
            return m_icons(r.name);
        if (column == SourcesColumn)
            return StatusIcon::dot(r.online > 0 ? StatusIcon::online() : StatusIcon::offline());
        break;
    case Qt::TextAlignmentRole:
        if (column == SizeColumn)
            return QVariant(Qt::AlignRight | Qt::AlignVCenter);
        break;
    case Qt::ToolTipRole:
        switch (column) {
        case NameColumn: {
            QStringList names;
            for (const SearchLocation &l : r.locations) {
                if (!names.contains(l.name))
                    names.append(l.name);
            }
            if (names.size() > 1)
                return tr("Also named:\n%1").arg(names.mid(1, 10).join(u'\n'));
            break;
        }
        case SizeColumn:
            return tr("%1 bytes").arg(QLocale().toString(r.size));
        case SourcesColumn:
            if (r.sources > 1)
                return tr("Identical copies from several friends download from all of them at once.");
            break;
        case FolderColumn:
            if (first)
                return first->displayPath();
            break;
        }
        break;
    }
    return {};
}

QVariant SearchModel::locationData(const SearchLocation &l, int column, int role) const
{
    switch (role) {
    case Qt::DisplayRole:
        switch (column) {
        case NameColumn:
            return l.name;
        case SourcesColumn:
            return l.online ? friendName(l.friendId) : tr("%1 (offline)").arg(friendName(l.friendId));
        case FolderColumn:
            return l.displayPath();
        }
        break;
    case SortRole:
        switch (column) {
        case NameColumn:
            return l.name.toLower();
        case SourcesColumn:
            return friendName(l.friendId).toLower();
        case FolderColumn:
            return l.displayPath().toLower();
        }
        return {};
    case Qt::DecorationRole:
        if (column == SourcesColumn)
            return StatusIcon::dot(l.online ? StatusIcon::online() : StatusIcon::offline());
        break;
    case Qt::ToolTipRole:
        if (column == FolderColumn)
            return l.displayPath();
        if (column == NameColumn && l.modTime.isValid())
            return tr("Modified %1").arg(QLocale().toString(l.modTime.toLocalTime(), QLocale::ShortFormat));
        break;
    }
    return {};
}

QVariant SearchModel::headerData(int section, Qt::Orientation orientation, int role) const
{
    if (orientation != Qt::Horizontal || role != Qt::DisplayRole)
        return {};
    switch (section) {
    case NameColumn:
        return tr("Name");
    case SizeColumn:
        return tr("Size");
    case TypeColumn:
        return tr("Type");
    case SourcesColumn:
        return tr("Sources");
    case FolderColumn:
        return tr("Folder");
    }
    return {};
}
