// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include "client/FileLists.h"

#include <QWidget>

class DownloadActions;
class FileListService;
class FriendsService;
class QComboBox;
class QLabel;
class QSortFilterProxyModel;
class QStackedWidget;
class QStandardItem;
class QStandardItemModel;
class QToolButton;
class QTreeView;

// The Browse page: a friend's shared folders as a tree, and the contents of
// the selected folder. Works from the last list received, so it shows
// offline friends' files too.
class BrowsePage : public QWidget
{
    Q_OBJECT

public:
    BrowsePage(FriendsService *friends, FileListService *lists, DownloadActions *downloads,
               QWidget *parent = nullptr);

    // Shows a friend's shares.
    void showFriend(const QString &friendId);
    // Opens a folder and selects an entry in it.
    void showLocation(const QString &friendId, qint64 shareId, const QString &path,
                      const QString &select = {});

private:
    struct Place
    {
        qint64 shareId = 0;
        QString path;
        bool operator==(const Place &) const = default;
    };

    void rebuildFriends();
    void updateFriendNames();
    void onFriendChosen();
    void setFriend(const QString &friendId);
    void loadRoots();
    void navigate(const Place &place, const QString &select = {});
    void load(const Place &place, const QString &select);
    void showListing(const BrowseListing &listing, const QString &select);
    void showMessage(const QString &title, const QString &text = {});
    void updateStatus();
    void updateBreadcrumb();
    void goUp();
    void openIndex(const QModelIndex &proxyIndex);
    void onListChanged(const QString &friendId);

    // Folder tree.
    QStandardItem *treeItem(const Place &place, bool create);
    void fillTreeChildren(QStandardItem *item, const QList<BrowseFolder> &folders);
    void onTreeExpanded(const QModelIndex &index);
    void onTreeSelected();
    void selectInTree(const Place &place);
    static Place placeOf(const QStandardItem *item);

    // Download (or Download To…, dir chosen first) the selected entries.
    void downloadSelected(bool chooseFolder);
    // Marks files we have or are downloading.
    void updateFileStates();

    void copyNames();
    void copyHashes();

    FriendsService *m_friends;
    FileListService *m_lists;
    DownloadActions *m_downloads;

    QComboBox *m_friendCombo;
    QLabel *m_status;
    QToolButton *m_up;
    QLabel *m_breadcrumb;
    QTreeView *m_tree;
    QStandardItemModel *m_treeModel;
    QStackedWidget *m_contentStack;
    QTreeView *m_view;
    QStandardItemModel *m_model;
    QSortFilterProxyModel *m_proxy;
    QWidget *m_messagePage;
    QLabel *m_messageTitle;
    QLabel *m_messageText;

    QString m_friendId;
    Place m_place;
    BrowseListing m_listing;
    bool m_haveListing = false;
    int m_request = 0; // ignores stale replies
    bool m_syncingTree = false;
};
