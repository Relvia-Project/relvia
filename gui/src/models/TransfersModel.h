// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include "client/Transfers.h"

#include <QAbstractItemModel>
#include <QAbstractTableModel>
#include <QHash>
#include <QIcon>
#include <QPointer>

#include <functional>

class FriendsService;
class TransfersService;

// Downloads as a two-level tree: a row per file download and per folder
// download, with a child row for each file of a folder download. Rows are
// in queue order.
class DownloadsModel : public QAbstractItemModel
{
    Q_OBJECT

public:
    enum Column {
        NameColumn,
        SizeColumn,
        ProgressColumn,
        StatusColumn,
        SpeedColumn,
        EtaColumn,
        FromColumn,
        FolderColumn,
        ColumnCount
    };
    enum Role {
        SortRole = Qt::UserRole,
        ProgressRole, // double 0..1
        StateRole,    // the (summarised) state: queued, active, paused, completed, failed
    };

    explicit DownloadsModel(TransfersService *transfers, FriendsService *friends = nullptr,
                            QObject *parent = nullptr);

    void setFileIconProvider(std::function<QIcon(const QString &name)> provider);
    void setFolderIcon(const QIcon &icon) { m_folderIcon = icon; }

    // The download a row stands for (null for a folder download's row).
    const Download *downloadAt(const QModelIndex &index) const;
    // The folder download a row stands for (null unless it's a folder row).
    const DownloadGroup *groupAt(const QModelIndex &index) const;
    // Every download a row covers: itself, or a folder download's files.
    QList<const Download *> downloadsAt(const QModelIndex &index) const;
    QModelIndex indexOfDownload(qint64 id) const;
    QModelIndex indexOfGroup(qint64 id) const;

    QString friendName(const QString &id) const;
    static QString statusText(const Download &d);
    // Summary of a folder download's files.
    struct Totals
    {
        qint64 size = 0;
        qint64 done = 0;
        double rate = 0;
        int files = 0;
        int completed = 0;
        int failed = 0;
        int active = 0;
        int queued = 0;
        int paused = 0;
        QString state() const;
        Totals &operator+=(const Totals &o);
        Totals &operator-=(const Totals &o);
        bool operator==(const Totals &) const = default;
    };
    // A folder download's status: "Downloading (3/12)", or in full
    // "Downloading (3 of 12 files)".
    static QString statusText(const Totals &totals, bool full);
    // One download's share of its folder download's totals.
    static Totals totalsOf(const Download &d);
    static Totals totals(const QList<const Download *> &downloads);
    // A folder download row's totals (null for other rows).
    const Totals *groupTotals(const QModelIndex &index) const;

    QModelIndex index(int row, int column, const QModelIndex &parent = {}) const override;
    QModelIndex parent(const QModelIndex &child) const override;
    int rowCount(const QModelIndex &parent = {}) const override;
    int columnCount(const QModelIndex &parent = {}) const override;
    QVariant data(const QModelIndex &index, int role = Qt::DisplayRole) const override;
    QVariant headerData(int section, Qt::Orientation orientation, int role) const override;
    // Completed downloads can be dragged out (the view supplies the URLs).
    Qt::ItemFlags flags(const QModelIndex &index) const override;

private:
    struct Top
    {
        qint64 groupId = 0;    // a folder download, or
        int row = -1;          // a single download (row in the service's list)
        QList<int> members;    // a folder download's rows in the service's list
        qint64 position = 0;
        // A folder download's totals, kept up to date in rowsChanged, and
        // the friends its files come from (in order of first appearance).
        Totals totals;
        QStringList friendIds;
    };

    void rebuild();
    void rowsChanged(const QList<int> &rows);
    QVariant downloadData(const Download &d, int column, int role) const;
    QVariant groupData(const Top &t, int column, int role) const;

    QPointer<TransfersService> m_transfers;
    QPointer<FriendsService> m_friends;
    std::function<QIcon(const QString &)> m_icons;
    QIcon m_folderIcon;
    QList<Top> m_top;
    QHash<int, QPair<int, int>> m_where; // service row -> (top row, child row or -1)
    QHash<qint64, int> m_groupTop;       // group id -> top row
    // Each folder download file's share of its totals as last counted
    // (service row -> totals), to take out when it changes.
    QHash<int, Totals> m_counted;
};

// Uploads: files friends are downloading from us right now.
class UploadsModel : public QAbstractTableModel
{
    Q_OBJECT

public:
    enum Column { NameColumn, SizeColumn, SentColumn, SpeedColumn, ToColumn, ShareColumn, ColumnCount };
    enum Role { SortRole = Qt::UserRole };

    explicit UploadsModel(TransfersService *transfers, FriendsService *friends = nullptr,
                          QObject *parent = nullptr);

    void setFileIconProvider(std::function<QIcon(const QString &name)> provider);
    const Upload *uploadAt(const QModelIndex &index) const;

    int rowCount(const QModelIndex &parent = {}) const override;
    int columnCount(const QModelIndex &parent = {}) const override;
    QVariant data(const QModelIndex &index, int role = Qt::DisplayRole) const override;
    QVariant headerData(int section, Qt::Orientation orientation, int role) const override;

private:
    void update();

    QPointer<TransfersService> m_transfers;
    QPointer<FriendsService> m_friends;
    std::function<QIcon(const QString &)> m_icons;
    QList<Upload> m_uploads;
};
