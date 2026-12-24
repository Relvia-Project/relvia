// SPDX-License-Identifier: GPL-3.0-or-later
#include "models/NewsModel.h"

#include "client/FriendsService.h"
#include "models/StatusIcon.h"

#include <QLocale>

#include <utility>

using namespace Qt::StringLiterals;

// internalId: 0 for entries, the entry's row + 1 for its files. Entries only
// change all at once, so rows stay valid.

NewsModel::NewsModel(FriendsService *friends, QObject *parent)
    : QAbstractItemModel(parent)
    , m_friends(friends)
{
    if (friends) {
        // Names and online states come from the friend list.
        auto refresh = [this] {
            if (!m_entries.isEmpty())
                Q_EMIT dataChanged(index(0, FriendColumn), index(rowCount() - 1, FriendColumn));
        };
        connect(friends, &FriendsService::friendsReset, this, refresh);
        connect(friends, &FriendsService::friendUpdated, this, refresh);
    }
}

void NewsModel::setIconProviders(std::function<QIcon(const QString &)> file, std::function<QIcon()> folder)
{
    m_fileIcon = std::move(file);
    m_folderIcon = std::move(folder);
}

void NewsModel::setMarkProvider(std::function<Mark(const BrowseFile &)> provider)
{
    m_marks = std::move(provider);
    refreshMarks();
}

void NewsModel::refreshMarks()
{
    if (m_entries.isEmpty())
        return;
    const QList<int> roles{Qt::ForegroundRole, Qt::ToolTipRole};
    Q_EMIT dataChanged(index(0, 0), index(rowCount() - 1, ColumnCount - 1), roles);
    for (int i = 0; i < rowCount(); ++i) {
        const QModelIndex parent = index(i, 0);
        if (const int n = rowCount(parent); n > 0)
            Q_EMIT dataChanged(index(0, 0, parent), index(n - 1, ColumnCount - 1, parent), roles);
    }
}

void NewsModel::setEntries(const QList<NewsEntry> &entries)
{
    beginResetModel();
    m_entries = entries;
    m_files.clear();
    endResetModel();
}

void NewsModel::setFiles(const QString &key, const QList<NewsFile> &files)
{
    const QModelIndex parent = indexOfKey(key);
    if (!parent.isValid() || m_files.contains(key) || files.isEmpty())
        return;
    beginInsertRows(parent, 0, int(files.size()) - 1);
    m_files.insert(key, files);
    endInsertRows();
}

const NewsEntry *NewsModel::entryAt(const QModelIndex &index) const
{
    if (!index.isValid() || index.model() != this)
        return nullptr;
    const qsizetype row = index.internalId() == 0 ? index.row() : qsizetype(index.internalId()) - 1;
    return row < m_entries.size() ? &m_entries[row] : nullptr;
}

const NewsFile *NewsModel::fileAt(const QModelIndex &index) const
{
    const NewsEntry *e = entryAt(index);
    if (!e)
        return nullptr;
    if (index.internalId() == 0)
        return e->isSingleFile() ? &*e->file : nullptr;
    const auto it = m_files.constFind(e->key());
    return it != m_files.cend() && index.row() < it->size() ? &it->at(index.row()) : nullptr;
}

QModelIndex NewsModel::indexOfKey(const QString &key) const
{
    for (int i = 0; i < m_entries.size(); ++i) {
        if (m_entries[i].key() == key)
            return index(i, 0);
    }
    return {};
}

QModelIndex NewsModel::index(int row, int column, const QModelIndex &parent) const
{
    if (row < 0 || column < 0 || column >= ColumnCount || row >= rowCount(parent))
        return {};
    return createIndex(row, column, parent.isValid() ? quintptr(parent.row()) + 1 : quintptr(0));
}

QModelIndex NewsModel::parent(const QModelIndex &child) const
{
    if (!child.isValid() || child.internalId() == 0)
        return {};
    return createIndex(int(child.internalId()) - 1, 0, quintptr(0));
}

int NewsModel::rowCount(const QModelIndex &parent) const
{
    if (!parent.isValid())
        return int(m_entries.size());
    if (parent.internalId() != 0 || parent.column() != 0)
        return 0;
    return int(m_files.value(m_entries[parent.row()].key()).size());
}

int NewsModel::columnCount(const QModelIndex &) const
{
    return ColumnCount;
}

bool NewsModel::hasChildren(const QModelIndex &parent) const
{
    if (!parent.isValid())
        return !m_entries.isEmpty();
    return parent.internalId() == 0 && parent.column() == 0 && !m_entries[parent.row()].isSingleFile();
}

bool NewsModel::canFetchMore(const QModelIndex &parent) const
{
    return parent.isValid() && hasChildren(parent) && !m_files.contains(m_entries[parent.row()].key());
}

QString NewsModel::entryName(const NewsEntry &e) const
{
    if (e.isSingleFile())
        return e.file->file.name;
    const QString files = e.files == 1 ? tr("1 file") : tr("%1 files").arg(QLocale().toString(e.files));
    if (!e.whole)
        return tr("%1 in %2").arg(files, e.folderName());
    return e.path.isEmpty() ? tr("New shared folder: %1 (%2)").arg(e.shareName, files)
                            : tr("%1 (%2)").arg(e.folderName(), files);
}

QString NewsModel::friendText(const NewsEntry &e) const
{
    const Friend *f = m_friends ? m_friends->findFriend(e.friendId) : nullptr;
    const QString name = f ? f->displayName() : e.friendId.left(8);
    return (f ? f->isOnline() : e.online) ? name : tr("%1 (offline)").arg(name);
}

QVariant NewsModel::data(const QModelIndex &index, int role) const
{
    const NewsEntry *e = entryAt(index);
    if (!e)
        return {};
    if (role == KeyRole)
        return e->key();
    const NewsFile *f = fileAt(index);
    if (role == Qt::ForegroundRole || (role == Qt::ToolTipRole && index.column() == NameColumn)) {
        // Ours or on its way: a different colour, as in search results.
        const Mark mark = f && m_marks ? m_marks(f->file) : Mark();
        if (mark.kind != Mark::None)
            return role == Qt::ToolTipRole ? QVariant(mark.text)
                   : mark.kind == Mark::Have ? QVariant(StatusIcon::alreadyHave())
                                             : QVariant(StatusIcon::downloading());
    }
    if (index.internalId() == 0)
        return entryData(*e, index.column(), role);
    return f ? fileData(*f, index.column(), role) : QVariant();
}

QVariant NewsModel::entryData(const NewsEntry &e, int column, int role) const
{
    const bool haveAll = !e.isSingleFile() && e.have == e.files;
    switch (role) {
    case Qt::DisplayRole:
        switch (column) {
        case NameColumn:
            return entryName(e);
        case SizeColumn:
            return QLocale().formattedDataSize(e.bytes, 1, QLocale::DataSizeIecFormat);
        case FriendColumn:
            return friendText(e);
        case AddedColumn:
            return QLocale().toString(e.seenAt.toLocalTime(), QLocale::ShortFormat);
        case FolderColumn:
            return e.displayPath();
        }
        break;
    case SortRole:
        switch (column) {
        case NameColumn:
            return (e.isSingleFile() ? e.file->file.name : e.folderName()).toLower();
        case SizeColumn:
            return e.bytes;
        case FriendColumn:
            return friendText(e).toLower();
        case AddedColumn:
            return e.seenAt;
        case FolderColumn:
            return e.displayPath().toLower();
        }
        break;
    case Qt::DecorationRole:
        if (column == NameColumn) {
            if (e.isSingleFile())
                return m_fileIcon ? m_fileIcon(e.file->file.name) : QVariant();
            return m_folderIcon ? m_folderIcon() : QVariant();
        }
        if (column == FriendColumn) {
            const Friend *f = m_friends ? m_friends->findFriend(e.friendId) : nullptr;
            return StatusIcon::dot((f ? f->isOnline() : e.online) ? StatusIcon::online() : StatusIcon::offline());
        }
        break;
    case Qt::ForegroundRole:
        if (haveAll)
            return StatusIcon::alreadyHave();
        break;
    case Qt::TextAlignmentRole:
        if (column == SizeColumn)
            return QVariant(Qt::AlignRight | Qt::AlignVCenter);
        break;
    case Qt::ToolTipRole:
        if (column == NameColumn) {
            if (haveAll)
                return tr("You already have these files.");
            if (e.have > 0)
                return tr("You already have %1 of these files.").arg(QLocale().toString(e.have));
            if (e.filtered)
                return tr("There are other new files here that the filters leave out.");
        }
        if (column == SizeColumn)
            return tr("%1 bytes").arg(QLocale().toString(e.bytes));
        if (column == FolderColumn)
            return e.displayPath();
        break;
    }
    return {};
}

QVariant NewsModel::fileData(const NewsFile &f, int column, int role) const
{
    const QString name = f.path.isEmpty() ? f.file.name : f.path + u'/' + f.file.name;
    switch (role) {
    case Qt::DisplayRole:
        if (column == NameColumn)
            return name;
        if (column == SizeColumn)
            return QLocale().formattedDataSize(f.file.size, 1, QLocale::DataSizeIecFormat);
        break;
    case SortRole:
        if (column == NameColumn)
            return name.toLower();
        if (column == SizeColumn)
            return f.file.size;
        break;
    case Qt::DecorationRole:
        if (column == NameColumn && m_fileIcon)
            return m_fileIcon(f.file.name);
        break;
    case Qt::TextAlignmentRole:
        if (column == SizeColumn)
            return QVariant(Qt::AlignRight | Qt::AlignVCenter);
        break;
    }
    return {};
}

QVariant NewsModel::headerData(int section, Qt::Orientation orientation, int role) const
{
    if (orientation != Qt::Horizontal || role != Qt::DisplayRole)
        return {};
    switch (section) {
    case NameColumn:
        return tr("Name");
    case SizeColumn:
        return tr("Size");
    case FriendColumn:
        return tr("Friend");
    case AddedColumn:
        return tr("Added");
    case FolderColumn:
        return tr("Folder");
    }
    return {};
}
