// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include "client/FileLists.h"

#include <QWidget>

class DownloadActions;
class FriendsService;
class NewsModel;
class QTreeView;
class SteadySortProxy;

// What friends added lately, on the Search page while there's no search:
// new folders and files, with Download, Download To… and Show in Browse. An
// entry's files are fetched when it's expanded.
class NewsView : public QWidget
{
    Q_OBJECT

public:
    NewsView(FriendsService *friends, FileListService *lists, DownloadActions *downloads,
             QWidget *parent = nullptr);

    // Shows entries, which were asked for with params. The same question
    // again keeps the selection, what's expanded and the scroll position.
    void setEntries(const QList<NewsEntry> &entries, const SearchParams &params);
    void clear() { setEntries({}, {}); }

Q_SIGNALS:
    void showInBrowse(const QString &friendId, qint64 shareId, const QString &path,
                      const QString &name);

private:
    void loadFiles(const QModelIndex &index);
    void activate(const QModelIndex &index);
    void showMenu(const QPoint &pos);
    void showSelectedInBrowse();
    void downloadSelected(bool chooseFolder);
    void copy(bool hashes);

    FileListService *m_lists;
    DownloadActions *m_downloads;
    NewsModel *m_model;
    SteadySortProxy *m_proxy;
    QTreeView *m_view;
    SearchParams m_params;
};
