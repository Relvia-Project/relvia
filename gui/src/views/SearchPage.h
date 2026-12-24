// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include "client/FileLists.h"

#include <QWidget>

class DownloadActions;
class FileListService;
class FriendsService;
class NewsView;
class QCheckBox;
class QComboBox;
class QLabel;
class QLineEdit;
class QStackedWidget;
class QTimer;
class QTreeView;
class SearchModel;
class SteadySortProxy;

// The Search page: searches every friend's file list as you type, for
// folders and files, with identical files grouped into one result. While there's nothing to search
// for, it lists what friends added lately; the filters apply to both.
class SearchPage : public QWidget
{
    Q_OBJECT

public:
    SearchPage(FriendsService *friends, FileListService *lists, DownloadActions *downloads,
               QWidget *parent = nullptr);

    // Puts the cursor in the search field.
    void focusSearch();
    void setQuery(const QString &text);

Q_SIGNALS:
    void showInBrowse(const QString &friendId, qint64 shareId, const QString &path,
                      const QString &name);

protected:
    void showEvent(QShowEvent *event) override;

private:
    SearchParams currentParams() const;
    void scheduleSearch(int delayMs);
    void runSearch();
    void runNews(const SearchParams &params, int request);
    void showNews(const QList<NewsEntry> &entries, const SearchParams &params);
    void showHint();
    void showResults(const SearchResults &results, const SearchParams &params);
    void fillResults(const SearchResults &results, bool refresh);
    void showMessage(const QString &title, const QString &text = {});
    void rebuildFriendFilter();
    void onListChanged();
    void showSelectedInBrowse();
    void downloadSelected(bool chooseFolder);
    void activate(const QModelIndex &index);
    void copyNames();
    void copyHashes();

    FriendsService *m_friends;
    FileListService *m_lists;
    DownloadActions *m_downloads;
    SearchModel *m_model;
    SteadySortProxy *m_proxy;

    QLineEdit *m_query;
    QComboBox *m_kind;
    QComboBox *m_size;
    QComboBox *m_friendFilter;
    QCheckBox *m_onlineOnly;
    QStackedWidget *m_stack;
    QTreeView *m_view;
    NewsView *m_news;
    QWidget *m_messagePage;
    QLabel *m_messageTitle;
    QLabel *m_messageText;
    QLabel *m_status;
    QTimer *m_debounce;

    SearchParams m_shown; // what the results on screen are for
    int m_request = 0;
    bool m_newsStale = false; // changed while the page was hidden
    int m_newsLimit;
};
