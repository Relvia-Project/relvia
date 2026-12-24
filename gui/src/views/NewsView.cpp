// SPDX-License-Identifier: GPL-3.0-or-later
#include "views/NewsView.h"

#include "client/TransfersService.h"
#include "models/NewsModel.h"
#include "models/SteadySortProxy.h"
#include "views/DownloadActions.h"
#include "views/LeftEdgeResize.h"
#include "views/UiHelpers.h"

#include <QAction>
#include <QApplication>
#include <QClipboard>
#include <QHeaderView>
#include <QLabel>
#include <QMenu>
#include <QMessageBox>
#include <QScrollBar>
#include <QTreeView>
#include <QVBoxLayout>

#include <algorithm>

using namespace Qt::StringLiterals;

namespace {

DownloadActions::File toFile(const NewsEntry &e, const NewsFile &f)
{
    return {e.friendId, f.file.hash, f.file.size, f.file.name, f.file.have};
}

// Whether an entry looks the same (names and online states come from the
// friend list).
bool sameEntry(const NewsEntry &a, const NewsEntry &b)
{
    return a.key() == b.key() && a.shareName == b.shareName && a.seenAt == b.seenAt && a.files == b.files
           && a.bytes == b.bytes && a.filtered == b.filtered && a.have == b.have
           && a.file.has_value() == b.file.has_value()
           && (!a.file || (a.file->file.hash == b.file->file.hash && a.file->file.name == b.file->file.name
                           && a.file->file.have.path == b.file->file.have.path));
}

} // namespace

NewsView::NewsView(FriendsService *friends, FileListService *lists, DownloadActions *downloads, QWidget *parent)
    : QWidget(parent)
    , m_lists(lists)
    , m_downloads(downloads)
    , m_model(new NewsModel(friends, this))
    , m_proxy(new SteadySortProxy(this))
    , m_view(new QTreeView(this))
{
    m_model->setIconProviders([](const QString &name) { return Ui::fileIcon(name); },
                              [] { return Ui::folderIcon(); });
    m_model->setMarkProvider([this](const BrowseFile &f) {
        const DownloadActions::Status st = m_downloads->status(f.hash, f.size, f.have);
        NewsModel::Mark m;
        m.kind = st.state == DownloadActions::State::Have          ? NewsModel::Mark::Have
                 : st.state == DownloadActions::State::Downloading ? NewsModel::Mark::Downloading
                                                                   : NewsModel::Mark::None;
        m.text = st.text;
        return m;
    });
    connect(m_downloads->transfers(), &TransfersService::downloadsReset, m_model, &NewsModel::refreshMarks);
    connect(m_downloads->transfers(), &TransfersService::downloadChanged, m_model, &NewsModel::refreshMarks);

    // Without a sort column the proxy keeps the daemon's order: latest first.
    m_proxy->setSourceModel(m_model);
    m_proxy->setSortRole(NewsModel::SortRole);
    m_view->setModel(m_proxy);
    m_view->setObjectName(u"news"_s);
    m_view->setAccessibleName(tr("What's new"));
    m_view->setUniformRowHeights(true);
    m_view->setAllColumnsShowFocus(true);
    m_view->setSortingEnabled(true);
    m_view->setSelectionMode(QAbstractItemView::ExtendedSelection);
    m_view->setContextMenuPolicy(Qt::CustomContextMenu);
    QHeaderView *hdr = m_view->header();
    hdr->setSortIndicatorClearable(true);
    hdr->setSortIndicator(-1, Qt::AscendingOrder);
    hdr->setStretchLastSection(false);
    hdr->setSectionResizeMode(NewsModel::NameColumn, QHeaderView::Stretch);
    hdr->resizeSection(NewsModel::SizeColumn, 85);
    hdr->resizeSection(NewsModel::FriendColumn, 150);
    hdr->resizeSection(NewsModel::AddedColumn, 130);
    hdr->resizeSection(NewsModel::FolderColumn, 220);
    LeftEdgeResize::install(hdr);
    // Double-click downloads a file, and expands a folder (see activate).
    m_view->setExpandsOnDoubleClick(false);
    connect(m_view, &QTreeView::activated, this, &NewsView::activate);
    connect(m_view, &QTreeView::expanded, this, &NewsView::loadFiles);
    connect(m_view, &QTreeView::customContextMenuRequested, this, &NewsView::showMenu);
    auto *copyName = new QAction(this);
    copyName->setShortcut(QKeySequence::Copy);
    copyName->setShortcutContext(Qt::WidgetWithChildrenShortcut);
    m_view->addAction(copyName);
    connect(copyName, &QAction::triggered, this, [this] { copy(false); });

    auto *heading = new QLabel(tr("What's new from your friends"), this);
    Ui::makeHeading(heading, 1.2);
    auto *layout = new QVBoxLayout(this);
    layout->setContentsMargins(0, 0, 0, 0);
    layout->addWidget(heading);
    layout->addWidget(m_view, 1);
}

void NewsView::setEntries(const QList<NewsEntry> &entries, const SearchParams &params)
{
    const bool refresh = params == m_params;
    m_params = params;
    if (refresh && std::ranges::equal(entries, m_model->entries(), sameEntry))
        return;
    QStringList expanded;
    QStringList selected;
    int scroll = 0;
    if (refresh) {
        for (int row = 0; row < m_proxy->rowCount(); ++row) {
            const QModelIndex i = m_proxy->index(row, 0);
            if (m_view->isExpanded(i))
                expanded << i.data(NewsModel::KeyRole).toString();
        }
        for (const QModelIndex &i : m_view->selectionModel()->selectedRows())
            if (!i.parent().isValid())
                selected << i.data(NewsModel::KeyRole).toString();
        scroll = m_view->verticalScrollBar()->value();
    }
    m_model->setEntries(entries);
    QItemSelection sel;
    for (const QString &key : std::as_const(selected)) {
        const QModelIndex i = m_proxy->mapFromSource(m_model->indexOfKey(key));
        if (i.isValid())
            sel.select(i, i.siblingAtColumn(NewsModel::ColumnCount - 1));
    }
    m_view->selectionModel()->select(sel, QItemSelectionModel::ClearAndSelect);
    for (const QString &key : std::as_const(expanded))
        m_view->expand(m_proxy->mapFromSource(m_model->indexOfKey(key)));
    if (refresh)
        m_view->verticalScrollBar()->setValue(scroll);
    else
        m_view->scrollToTop();
}

void NewsView::loadFiles(const QModelIndex &index)
{
    const NewsEntry *e = m_model->entryAt(m_proxy->mapToSource(index));
    if (!e || m_model->hasFiles(e->key()))
        return;
    m_lists->newsFiles(*e, m_params, this,
                       [this, key = e->key(), params = m_params](const QList<NewsFile> &files) {
                           if (params != m_params)
                               return;
                           m_model->setFiles(key, files);
                           // A view can't expand a row that has none yet.
                           m_view->expand(m_proxy->mapFromSource(m_model->indexOfKey(key)));
                       });
}

void NewsView::activate(const QModelIndex &index)
{
    const QModelIndex source = m_proxy->mapToSource(index);
    const NewsEntry *e = m_model->entryAt(source);
    if (!e)
        return;
    if (const NewsFile *f = m_model->fileAt(source)) {
        m_downloads->activateFile(toFile(*e, *f), this);
        return;
    }
    const QModelIndex row = index.siblingAtColumn(0);
    m_view->setExpanded(row, !m_view->isExpanded(row));
}

void NewsView::showMenu(const QPoint &pos)
{
    const QModelIndex index = m_view->indexAt(pos);
    if (!index.isValid())
        return;
    const bool file = m_model->fileAt(m_proxy->mapToSource(index));
    QMenu menu(this);
    QAction *download = menu.addAction(Ui::themeIcon(QIcon::ThemeIcon::GoDown), tr("&Download"), this,
                                       [this] { downloadSelected(false); });
    if (file)
        menu.setDefaultAction(download);
    menu.addAction(tr("Download &To…"), this, [this] { downloadSelected(true); });
    menu.addSeparator();
    menu.addAction(Ui::themeIcon(QIcon::ThemeIcon::FolderOpen), tr("Show in &Browse"), this,
                   &NewsView::showSelectedInBrowse);
    menu.addSeparator();
    menu.addAction(Ui::themeIcon(QIcon::ThemeIcon::EditCopy), tr("&Copy Name"), this, [this] { copy(false); });
    if (file)
        menu.addAction(tr("Copy &Hash"), this, [this] { copy(true); });
    menu.exec(m_view->viewport()->mapToGlobal(pos));
}

void NewsView::showSelectedInBrowse()
{
    const QModelIndex source = m_proxy->mapToSource(m_view->currentIndex());
    const NewsEntry *e = m_model->entryAt(source);
    if (!e)
        return;
    QString path = e->path;
    const NewsFile *f = m_model->fileAt(source);
    if (f && !f->path.isEmpty())
        path = path.isEmpty() ? f->path : path + u'/' + f->path;
    Q_EMIT showInBrowse(e->friendId, e->shareId, path, f ? f->file.name : QString());
}

void NewsView::downloadSelected(bool chooseFolder)
{
    QList<DownloadActions::File> files;
    QList<NewsEntry> folders; // to add as a whole
    QList<NewsEntry> partial; // whose new files to add
    const QModelIndexList rows = m_view->selectionModel()->selectedRows();
    for (const QModelIndex &i : rows) {
        if (i.parent().isValid() && rows.contains(i.parent()))
            continue; // its entry is selected as well
        const QModelIndex source = m_proxy->mapToSource(i);
        const NewsEntry *e = m_model->entryAt(source);
        if (!e)
            continue;
        if (const NewsFile *f = m_model->fileAt(source))
            files.append(toFile(*e, *f));
        else if (e->whole && !e->filtered)
            folders.append(*e);
        else
            partial.append(*e);
    }
    if (files.isEmpty() && folders.isEmpty() && partial.isEmpty())
        return;
    QString dir;
    if (chooseFolder) {
        dir = m_downloads->chooseFolder(this);
        if (dir.isEmpty())
            return;
    }
    for (const NewsEntry &e : std::as_const(folders))
        m_downloads->downloadFolder(e.friendId, e.shareId, e.path, this, dir);
    if (!files.isEmpty())
        m_downloads->downloadFiles(files, this, dir);
    for (const NewsEntry &e : std::as_const(partial)) {
        m_lists->newsFiles(
            e, m_params, this,
            [this, e, dir](const QList<NewsFile> &list) {
                QList<DownloadActions::File> all;
                for (const NewsFile &f : list)
                    all.append(toFile(e, f));
                m_downloads->downloadFiles(all, this, dir);
            },
            [this](const RpcError &error) {
                QMessageBox::warning(this, tr("Download"), Ui::sentence(error.message));
            });
    }
}

void NewsView::copy(bool hashes)
{
    QStringList out;
    for (const QModelIndex &i : m_view->selectionModel()->selectedRows()) {
        const QModelIndex source = m_proxy->mapToSource(i);
        if (const NewsFile *f = m_model->fileAt(source))
            out << (hashes ? f->file.hash : f->file.name);
        else if (const NewsEntry *e = m_model->entryAt(source); e && !hashes)
            out << e->folderName();
    }
    out.removeDuplicates();
    if (!out.isEmpty())
        QApplication::clipboard()->setText(out.join(u'\n'));
}
