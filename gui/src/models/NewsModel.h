// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include "client/FileLists.h"

#include <QAbstractItemModel>
#include <QHash>
#include <QIcon>
#include <QPointer>

#include <functional>

class FriendsService;

// What friends added lately, as a two-level tree: one row per entry (a new
// folder, or new files in a folder), with a child row for each of its files
// once they're loaded (setFiles).
class NewsModel : public QAbstractItemModel
{
    Q_OBJECT

public:
    enum Column { NameColumn, SizeColumn, FriendColumn, AddedColumn, FolderColumn, ColumnCount };
    enum Role {
        SortRole = Qt::UserRole,
        KeyRole, // NewsEntry::key(), also on its files
    };

    explicit NewsModel(FriendsService *friends = nullptr, QObject *parent = nullptr);

    // The model has no access to widgets' styles.
    void setIconProviders(std::function<QIcon(const QString &name)> file, std::function<QIcon()> folder);
    // How a file stands for us, for its colour and tooltip.
    struct Mark
    {
        enum Kind { None, Have, Downloading } kind = None;
        QString text;
    };
    void setMarkProvider(std::function<Mark(const BrowseFile &)> provider);
    // Marks changed (e.g. a download started): repaint.
    void refreshMarks();

    void setEntries(const QList<NewsEntry> &entries);
    void clear() { setEntries({}); }
    const QList<NewsEntry> &entries() const { return m_entries; }
    // The files of an entry (nothing happens if it's gone).
    void setFiles(const QString &key, const QList<NewsFile> &files);
    bool hasFiles(const QString &key) const { return m_files.contains(key); }

    // The entry a row belongs to.
    const NewsEntry *entryAt(const QModelIndex &index) const;
    // The file a row stands for: a file's row, or an entry of one file that
    // isn't a folder. Null for others.
    const NewsFile *fileAt(const QModelIndex &index) const;
    QModelIndex indexOfKey(const QString &key) const;

    QModelIndex index(int row, int column, const QModelIndex &parent = {}) const override;
    QModelIndex parent(const QModelIndex &child) const override;
    int rowCount(const QModelIndex &parent = {}) const override;
    int columnCount(const QModelIndex &parent = {}) const override;
    bool hasChildren(const QModelIndex &parent = {}) const override;
    // True while an entry's files aren't loaded: a proxy asks this before it
    // believes hasChildren(). The view gets them (setFiles), not fetchMore().
    bool canFetchMore(const QModelIndex &parent) const override;
    QVariant data(const QModelIndex &index, int role = Qt::DisplayRole) const override;
    QVariant headerData(int section, Qt::Orientation orientation, int role) const override;

private:
    QString entryName(const NewsEntry &e) const;
    QString friendText(const NewsEntry &e) const;
    QVariant entryData(const NewsEntry &e, int column, int role) const;
    QVariant fileData(const NewsFile &f, int column, int role) const;

    QPointer<FriendsService> m_friends;
    std::function<QIcon(const QString &)> m_fileIcon;
    std::function<QIcon()> m_folderIcon;
    std::function<Mark(const BrowseFile &)> m_marks;
    QList<NewsEntry> m_entries;
    QHash<QString, QList<NewsFile>> m_files; // by entry key
};
