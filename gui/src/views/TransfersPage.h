// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include <QWidget>

class DaemonClient;
class DownloadDetailPane;
class DownloadsModel;
class FileActions;
class FriendsService;
class SharesService;
class TransfersService;
class UploadsModel;
class QLabel;
class QMenu;
class QModelIndex;
class QPushButton;
class QSortFilterProxyModel;
class QSplitter;
class QStackedWidget;
class QTimer;
class QTabWidget;
class QToolButton;
class QTreeView;
struct Download;

// Downloads (in queue order, folder downloads as expandable rows) and
// uploads, with the actions on them.
class TransfersPage : public QWidget
{
    Q_OBJECT

public:
    TransfersPage(DaemonClient *client, TransfersService *transfers, FriendsService *friends,
                  SharesService *shares, FileActions *files, QWidget *parent = nullptr);

    void showDownload(qint64 id);
    void showGroup(qint64 id);

private:
    struct Selection
    {
        QList<qint64> ids;    // single downloads (and files picked inside folders)
        QList<qint64> groups; // whole folder downloads
        QList<const Download *> downloads; // everything they cover
    };
    Selection selection() const;
    // The daemon path Open / Show in Folder act on for the current row:
    // a completed file, or a folder download's folder.
    QString selectedPath(bool *isFolder = nullptr) const;
    void updateActions();
    void updateCounts();
    void saveViewState();
    void restoreViewState();
    void downloadContextMenu(const QPoint &pos);
    void uploadContextMenu(const QPoint &pos);
    void activated(const QModelIndex &index);
    void openSelected();
    void showSelected();
    void pauseSelected();
    void resumeSelected();
    void cancelSelected();
    void moveSelected(const QString &to);
    void clearFinished();
    QString uploadPath(const QModelIndex &index) const;
    void report(const QString &title, const QString &message);

    DaemonClient *m_client;
    TransfersService *m_transfers;
    SharesService *m_shares;
    FileActions *m_files;
    DownloadsModel *m_downloadsModel;
    UploadsModel *m_uploadsModel;
    QSortFilterProxyModel *m_uploadsProxy;
    QLabel *m_summary;
    QTabWidget *m_tabs;
    QStackedWidget *m_downloadsStack;
    QTreeView *m_downloads;
    QSplitter *m_downloadsSplit;
    DownloadDetailPane *m_detail;
    QStackedWidget *m_uploadsStack;
    QTreeView *m_uploads;
    QPushButton *m_open;
    QPushButton *m_show;
    QPushButton *m_setupMapping;
    QPushButton *m_resume;
    QPushButton *m_pause;
    QToolButton *m_move;
    QPushButton *m_cancel;
    QPushButton *m_clear;
    QTimer *m_actionsLater = nullptr; // updateActions once rows stop changing

    QList<qint64> m_savedExpanded;
    QList<qint64> m_savedIds;
    QList<qint64> m_savedGroups;
    qint64 m_savedCurrentId = 0;
    qint64 m_savedCurrentGroup = 0;
};
