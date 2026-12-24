// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include "client/FileLists.h"

#include <QAbstractItemModel>
#include <QIcon>
#include <QPointer>

#include <functional>
#include <optional>

class FriendsService;

// Search results as a two-level tree: one row per file (content), with a
// child row for each copy (friend, folder and name), or per folder.
class SearchModel : public QAbstractItemModel
{
    Q_OBJECT

public:
    enum Column { NameColumn, SizeColumn, TypeColumn, SourcesColumn, FolderColumn, ColumnCount };
    enum Role {
        SortRole = Qt::UserRole,
        KeyRole, // SearchResult::key() of the row's result
        IsResultRole, // true for a result row, false for a copy
    };

    explicit SearchModel(FriendsService *friends = nullptr, QObject *parent = nullptr);

    // Icons for file names (the model has no access to widgets' styles).
    void setFileIconProvider(std::function<QIcon(const QString &name)> provider);
    void setFolderIcon(const QIcon &icon) { m_folderIcon = icon; }

    // How a result stands for us (have it, downloading it), with a tooltip.
    // Without a provider, results' `have` is used.
    struct Mark
    {
        enum Kind { None, Have, Downloading } kind = None;
        QString text;
    };
    void setMarkProvider(std::function<Mark(const SearchResult &)> provider);
    // Marks changed (e.g. a download started): repaint.
    void refreshMarks();
    Mark markOf(const SearchResult &r) const;
    // markOf() for result row `row`, asked once per row until marks or
    // results change: every painted cell needs it for its colour.
    const Mark &cachedMark(qsizetype row) const;

    void setResults(const SearchResults &results);
    // The same search again: updates the rows in place, so they keep their
    // order. Does nothing and returns false if there are new results.
    bool updateResults(const SearchResults &results);
    void clear();
    const SearchResults &results() const { return m_results; }

    // The result a row belongs to, and the copy it stands for (for a result
    // row, its best-matching copy).
    const SearchResult *resultAt(const QModelIndex &index) const;
    const SearchLocation *locationAt(const QModelIndex &index) const;
    QModelIndex indexOfKey(const QString &key) const;

    QModelIndex index(int row, int column, const QModelIndex &parent = {}) const override;
    QModelIndex parent(const QModelIndex &child) const override;
    int rowCount(const QModelIndex &parent = {}) const override;
    int columnCount(const QModelIndex &parent = {}) const override;
    QVariant data(const QModelIndex &index, int role = Qt::DisplayRole) const override;
    QVariant headerData(int section, Qt::Orientation orientation, int role) const override;

    QString friendName(const QString &id) const;
    // "3 friends, 2 online" / "Alice" / "Alice (offline)".
    QString sourcesText(const SearchResult &r) const;

private:
    QVariant resultData(const SearchResult &r, int column, int role) const;
    QVariant locationData(const SearchLocation &l, int column, int role) const;

    QPointer<FriendsService> m_friends;
    std::function<QIcon(const QString &)> m_icons;
    QIcon m_folderIcon;
    std::function<Mark(const SearchResult &)> m_marks;
    int rowOfKey(quintptr key) const { return m_rowOfKey.value(key, -1); }
    void setKeys();

    SearchResults m_results;
    // What identifies each result in its copies' indexes. Unlike the row, it
    // stays the same when other results are removed.
    QList<quintptr> m_keys;
    QHash<quintptr, int> m_rowOfKey;
    mutable QList<std::optional<Mark>> m_markCache; // by result row
};
