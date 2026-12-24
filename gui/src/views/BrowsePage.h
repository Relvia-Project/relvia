// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include "client/FileLists.h"
#include "client/RpcError.h"

#include <QWidget>

#include <functional>

class DownloadActions;
class FilterHeader;
class FileListService;
class FriendsService;
struct Friend;
class SharesService;
class SteadySortProxy;
class QCheckBox;
class QComboBox;
class QLabel;
class QStackedWidget;
class QStandardItem;
class QStandardItemModel;
class QTimer;
class QToolButton;
class QTreeView;

// The Browse page: a friend's shared folders as a tree, and the contents of
// the selected folder. Works from the last list received, so it shows
// offline friends' files too. "My Shares" browses our own list instead, all
// of it or as one friend gets it, to check what we share.
class BrowsePage : public QWidget
{
    Q_OBJECT

public:
    BrowsePage(FriendsService *friends, FileListService *lists, SharesService *shares,
               DownloadActions *downloads, QWidget *parent = nullptr);

    // The Friend list's entry for our own shares.
    static const QString OwnId;

    // Shows a friend's shares.
    void showFriend(const QString &friendId);
    // Opens a folder and selects an entry in it.
    void showLocation(const QString &friendId, qint64 shareId, const QString &path,
                      const QString &select = {});
    // Shows My Shares with Only copies ticked.
    void showOnlyCopies();

protected:
    void changeEvent(QEvent *event) override;

private:
    struct Place
    {
        qint64 shareId = 0;
        QString path;
        bool operator==(const Place &) const = default;
    };

    void rebuildFriends();
    // Fills the Show list; true if the friend it was set to is gone.
    bool rebuildViewers(const QList<const Friend *> &sorted);
    void updateFriendNames();
    void onFriendChosen();
    void onViewerChosen();
    void setFriend(const QString &friendId);
    bool isOwn() const { return m_friendId == OwnId; }
    // Showing just the files with only one copy.
    bool isOnly() const;
    void onOnlyToggled();
    // Reloads soon, and once more after the daemon may have kept what it
    // knew about only copies (they depend on everyone's lists).
    void scheduleRefresh();
    // Gets a listing of the friend's shares, or of ours.
    void fetch(const Place &place, std::function<void(const BrowseListing &)> onResult,
               std::function<void(const RpcError &)> onError = {});
    void loadRoots();
    void navigate(const Place &place, const QString &select = {});
    void load(const Place &place, const QString &select);
    void setRows(const QList<QList<QStandardItem *>> &rows, bool refresh);
    void showListing(const BrowseListing &listing, const QString &select);
    void showMessage(const QString &title, const QString &text = {});
    void updateStatus();
    // My Shares and only copies: the totals in the status, from a top-level
    // listing.
    void updateTotals(const BrowseListing &top);
    void updateBreadcrumb();
    void goUp();
    void openIndex(const QModelIndex &proxyIndex);
    // The daemon path of a file in My Shares (empty otherwise).
    QString ownFilePath(const QModelIndex &proxyIndex) const;
    void onListChanged(const QString &friendId);
    // Reloads the open folder; the tree reloads as it's expanded.
    void refresh();

    // Folder tree.
    QStandardItem *treeItem(const Place &place, bool create);
    void fillTreeChildren(QStandardItem *item, const QList<BrowseFolder> &folders);
    void onTreeExpanded(const QModelIndex &index);
    void onTreeSelected();
    void selectInTree(const Place &place);
    static Place placeOf(const QStandardItem *item);
    // The folders selected in the tree, leaving out any inside another one.
    QList<Place> selectedTreePlaces() const;
    void showTreeMenu(const QPoint &pos);
    // Download (or Download To…, dir chosen first) whole folders.
    void downloadFolders(const QList<Place> &places, bool chooseFolder);

    // Download (or Download To…, dir chosen first) the selected entries.
    void downloadSelected(bool chooseFolder);
    // Marks files we have or are downloading.
    void updateFileStates();

    // Shows "No matches" over the list when the filter hides everything.
    void updateNoMatches();

    void copyNames();
    void copyHashes();

    FriendsService *m_friends;
    FileListService *m_lists;
    SharesService *m_shares;
    DownloadActions *m_downloads;

    QComboBox *m_friendCombo;
    QLabel *m_viewerLabel;
    QComboBox *m_viewerCombo; // My Shares: all, or as a friend sees them
    QCheckBox *m_only;
    QTimer *m_softRefresh;
    QTimer *m_lateRefresh;
    QLabel *m_status;
    QToolButton *m_up;
    QLabel *m_breadcrumb;
    QTreeView *m_tree;
    QStandardItemModel *m_treeModel;
    QStackedWidget *m_contentStack;
    QTreeView *m_view;
    FilterHeader *m_header;
    QLabel *m_noMatches;
    QStandardItemModel *m_model;
    SteadySortProxy *m_proxy;
    QWidget *m_messagePage;
    QLabel *m_messageTitle;
    QLabel *m_messageText;

    QString m_friendId; // or OwnId
    QString m_viewer;   // My Shares as this friend sees them (empty: all)
    int m_generation = 0; // changes with what's browsed; ignores stale replies
    qint64 m_totalFiles = -1; // see updateTotals; -1 until the top is listed
    qint64 m_totalBytes = 0;
    qint64 m_ownRevision = -1;
    Place m_place;
    BrowseListing m_listing;
    bool m_haveListing = false;
    int m_request = 0; // ignores stale replies
    int m_answered = 0; // the last request with a reply
    bool m_syncingTree = false;
};
