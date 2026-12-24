// SPDX-License-Identifier: GPL-3.0-or-later
#include "views/SearchPage.h"

#include "client/FriendsService.h"
#include "client/TransfersService.h"
#include "models/SearchModel.h"
#include "models/SteadySortProxy.h"
#include "views/AppSettings.h"
#include "views/DownloadActions.h"
#include "views/LeftEdgeResize.h"
#include "views/NewsView.h"
#include "views/UiHelpers.h"

#include <QAction>
#include <QApplication>
#include <QCheckBox>
#include <QClipboard>
#include <QComboBox>
#include <QHBoxLayout>
#include <QHeaderView>
#include <QLabel>
#include <QLineEdit>
#include <QLocale>
#include <QMenu>
#include <QScrollBar>
#include <QStackedWidget>
#include <QTimer>
#include <QTreeView>
#include <QVBoxLayout>

#include <algorithm>

using namespace Qt::StringLiterals;

namespace {

constexpr int TypingDelayMs = 250;
constexpr int RefreshDelayMs = 1500; // after a friend's list changes

struct SizeRange
{
    qint64 min, max;
};

constexpr qint64 MiB = 1024 * 1024;
constexpr qint64 GiB = 1024 * MiB;
constexpr SizeRange sizeRanges[] = {
    {0, 0}, {0, 10 * MiB}, {10 * MiB, 100 * MiB}, {100 * MiB, GiB}, {GiB, 10 * GiB}, {10 * GiB, 0},
};

QString sizeLabel(const SizeRange &r)
{
    auto fmt = [](qint64 b) { return QLocale().formattedDataSize(b, 0, QLocale::DataSizeIecFormat); };
    if (r.min == 0 && r.max == 0)
        return SearchPage::tr("Any size");
    if (r.min == 0)
        return SearchPage::tr("Under %1").arg(fmt(r.max));
    if (r.max == 0)
        return SearchPage::tr("Over %1").arg(fmt(r.min));
    return SearchPage::tr("%1 – %2").arg(fmt(r.min), fmt(r.max));
}

} // namespace

SearchPage::SearchPage(FriendsService *friends, FileListService *lists, DownloadActions *downloads,
                       QWidget *parent)
    : QWidget(parent)
    , m_friends(friends)
    , m_lists(lists)
    , m_downloads(downloads)
    , m_model(new SearchModel(friends, this))
    , m_proxy(new SteadySortProxy(this))
    , m_query(new QLineEdit(this))
    , m_kind(new QComboBox(this))
    , m_size(new QComboBox(this))
    , m_friendFilter(new QComboBox(this))
    , m_onlineOnly(new QCheckBox(tr("&Online only"), this))
    , m_stack(new QStackedWidget(this))
    , m_view(new QTreeView(this))
    , m_news(new NewsView(friends, lists, downloads, this))
    , m_messagePage(new QWidget(this))
    , m_messageTitle(new QLabel(this))
    , m_messageText(new QLabel(this))
    , m_status(new QLabel(this))
    , m_debounce(new QTimer(this))
    , m_newsLimit(AppSettings::instance()->newsLimit())
{
    m_query->setPlaceholderText(tr("Search your friends' files"));
    m_query->setClearButtonEnabled(true);
    m_query->addAction(Ui::themeIcon(QIcon::ThemeIcon::SystemSearch), QLineEdit::LeadingPosition);
    m_query->setAccessibleName(tr("Search"));
    connect(m_query, &QLineEdit::textChanged, this, [this] { scheduleSearch(TypingDelayMs); });
    connect(m_query, &QLineEdit::returnPressed, this, [this] { scheduleSearch(0); });

    m_kind->addItem(tr("All types"));
    for (const QString &k : FileKinds::all())
        m_kind->addItem(FileKinds::label(k), k);
    m_kind->setAccessibleName(tr("File type"));
    for (const SizeRange &r : sizeRanges)
        m_size->addItem(sizeLabel(r));
    m_size->setAccessibleName(tr("Size"));
    m_friendFilter->setAccessibleName(tr("Friend"));
    m_friendFilter->setSizeAdjustPolicy(QComboBox::AdjustToContents);
    m_onlineOnly->setToolTip(tr("Only show files a friend who is online now has"));
    for (QComboBox *c : {m_kind, m_size, m_friendFilter})
        connect(c, &QComboBox::currentIndexChanged, this, [this] { scheduleSearch(0); });
    connect(m_onlineOnly, &QCheckBox::toggled, this, [this] { scheduleSearch(0); });

    auto *filters = new QHBoxLayout;
    filters->addWidget(m_query, 1);
    filters->addWidget(m_kind);
    filters->addWidget(m_size);
    filters->addWidget(m_friendFilter);
    filters->addWidget(m_onlineOnly);

    // Results. Without a sort column the proxy keeps the daemon's order,
    // which is by relevance; clicking a header a third time returns to it.
    m_model->setFileIconProvider([](const QString &name) { return Ui::fileIcon(name); });
    m_model->setFolderIcon(Ui::folderIcon());
    m_proxy->setSourceModel(m_model);
    m_proxy->setSortRole(SearchModel::SortRole);
    m_proxy->setSortCaseSensitivity(Qt::CaseInsensitive);
    m_view->setModel(m_proxy);
    m_view->setObjectName(u"searchResults"_s);
    m_view->setUniformRowHeights(true);
    m_view->setAllColumnsShowFocus(true);
    m_view->setSortingEnabled(true);
    m_view->header()->setSortIndicatorClearable(true);
    m_view->header()->setSortIndicator(-1, Qt::AscendingOrder);
    m_view->setSelectionMode(QAbstractItemView::ExtendedSelection);
    m_view->setContextMenuPolicy(Qt::CustomContextMenu);
    m_view->setAccessibleName(tr("Search results"));
    QHeaderView *hdr = m_view->header();
    hdr->setStretchLastSection(false);
    hdr->setSectionResizeMode(SearchModel::NameColumn, QHeaderView::Stretch);
    hdr->resizeSection(SearchModel::SizeColumn, 85);
    hdr->resizeSection(SearchModel::TypeColumn, 85);
    hdr->resizeSection(SearchModel::SourcesColumn, 150);
    hdr->resizeSection(SearchModel::FolderColumn, 220);
    LeftEdgeResize::install(hdr);
    // Double-click downloads a file and opens a folder in Browse; the arrow
    // expands a result's copies.
    m_view->setExpandsOnDoubleClick(false);
    connect(m_view, &QTreeView::activated, this, &SearchPage::activate);
    m_model->setMarkProvider([this](const SearchResult &r) {
        const DownloadActions::Status st = m_downloads->status(r.hash, r.size, r.have);
        SearchModel::Mark m;
        m.kind = st.state == DownloadActions::State::Have          ? SearchModel::Mark::Have
                 : st.state == DownloadActions::State::Downloading ? SearchModel::Mark::Downloading
                                                                   : SearchModel::Mark::None;
        m.text = st.text;
        return m;
    });
    connect(m_downloads->transfers(), &TransfersService::downloadsReset, m_model, &SearchModel::refreshMarks);
    connect(m_downloads->transfers(), &TransfersService::downloadChanged, m_model, &SearchModel::refreshMarks);

    auto *showAction = new QAction(Ui::themeIcon(QIcon::ThemeIcon::FolderOpen), tr("Show in &Browse"), this);
    connect(showAction, &QAction::triggered, this, &SearchPage::showSelectedInBrowse);
    auto *copyName = new QAction(Ui::themeIcon(QIcon::ThemeIcon::EditCopy), tr("&Copy Name"), this);
    copyName->setShortcut(QKeySequence::Copy);
    copyName->setShortcutContext(Qt::WidgetWithChildrenShortcut);
    m_view->addAction(copyName);
    connect(copyName, &QAction::triggered, this, &SearchPage::copyNames);
    auto *copyHash = new QAction(tr("Copy &Hash"), this);
    connect(copyHash, &QAction::triggered, this, &SearchPage::copyHashes);
    connect(m_view, &QTreeView::customContextMenuRequested, this,
            [this, showAction, copyName, copyHash](const QPoint &pos) {
                const QModelIndex index = m_view->indexAt(pos);
                if (!index.isValid())
                    return;
                const SearchResult *r = m_model->resultAt(m_proxy->mapToSource(index));
                const bool folder = r && r->folder;
                QMenu menu(this);
                QAction *download = menu.addAction(Ui::themeIcon(QIcon::ThemeIcon::GoDown),
                                                   tr("&Download"), this,
                                                   [this] { downloadSelected(false); });
                menu.setDefaultAction(folder ? showAction : download);
                menu.addAction(tr("Download &To…"), this, [this] { downloadSelected(true); });
                menu.addSeparator();
                menu.addAction(showAction);
                menu.addSeparator();
                menu.addAction(copyName);
                if (!folder)
                    menu.addAction(copyHash);
                menu.exec(m_view->viewport()->mapToGlobal(pos));
            });

    Ui::makeHeading(m_messageTitle, 1.2);
    Ui::makeSecondary(m_messageText);
    m_messageText->setAlignment(Qt::AlignCenter);
    m_messageText->setWordWrap(true);
    auto *messageLayout = new QVBoxLayout(m_messagePage);
    messageLayout->addStretch(1);
    messageLayout->addWidget(m_messageTitle, 0, Qt::AlignHCenter);
    messageLayout->addWidget(m_messageText, 0, Qt::AlignHCenter);
    messageLayout->addStretch(2);
    m_stack->addWidget(m_messagePage);
    m_stack->addWidget(m_view);
    m_stack->addWidget(m_news);
    connect(m_news, &NewsView::showInBrowse, this, &SearchPage::showInBrowse);

    Ui::makeSecondary(m_status);

    auto *layout = new QVBoxLayout(this);
    layout->addLayout(filters);
    layout->addWidget(m_stack, 1);
    layout->addWidget(m_status);

    m_debounce->setSingleShot(true);
    connect(m_debounce, &QTimer::timeout, this, &SearchPage::runSearch);
    connect(m_lists, &FileListService::listChanged, this, &SearchPage::onListChanged);
    connect(m_lists, &FileListService::connectedChanged, this, [this](bool connected) {
        if (connected || m_query->text().simplified().isEmpty())
            scheduleSearch(0);
    });
    // A finished download is one we have now.
    connect(m_downloads->transfers(), &TransfersService::downloadCompleted, this, [this] {
        if (m_shown.text.isEmpty())
            onListChanged();
    });
    connect(AppSettings::instance(), &AppSettings::changed, this, [this] {
        const int limit = AppSettings::instance()->newsLimit();
        if (limit == m_newsLimit)
            return;
        m_newsLimit = limit;
        if (m_shown.text.isEmpty())
            scheduleSearch(0);
    });
    auto friendsChanged = [this] {
        rebuildFriendFilter();
        if (m_query->text().simplified().isEmpty())
            runSearch(); // the hint depends on having friends
    };
    connect(m_friends, &FriendsService::friendsReset, this, friendsChanged);
    connect(m_friends, &FriendsService::loadedChanged, this, friendsChanged);
    connect(m_friends, &FriendsService::friendUpdated, this, [this] {
        rebuildFriendFilter();
        m_view->viewport()->update(); // names and online state
    });
    rebuildFriendFilter();
    runSearch();
}

void SearchPage::focusSearch()
{
    m_query->setFocus(Qt::ShortcutFocusReason);
    m_query->selectAll();
}

void SearchPage::setQuery(const QString &text)
{
    m_query->setText(text);
    scheduleSearch(0);
}

void SearchPage::rebuildFriendFilter()
{
    const QString current = m_friendFilter->currentData().toString();
    QList<const Friend *> list;
    for (const Friend &f : m_friends->friends())
        list.append(&f);
    std::ranges::sort(list, [](const Friend *a, const Friend *b) {
        return QString::localeAwareCompare(a->displayName(), b->displayName()) < 0;
    });
    // Rebuild only when the list or a name changed, so an open popup stays.
    QStringList want{tr("All friends")};
    for (const Friend *f : list)
        want << f->fullName();
    QStringList have;
    for (int i = 0; i < m_friendFilter->count(); ++i)
        have << m_friendFilter->itemText(i);
    if (want == have)
        return;
    const QSignalBlocker block(m_friendFilter);
    m_friendFilter->clear();
    m_friendFilter->addItem(tr("All friends"));
    for (const Friend *f : list)
        m_friendFilter->addItem(f->fullName(), f->id);
    const int row = m_friendFilter->findData(current);
    m_friendFilter->setCurrentIndex(row < 0 ? 0 : row);
    if (!current.isEmpty() && row < 0)
        scheduleSearch(0); // the chosen friend is gone
}

SearchParams SearchPage::currentParams() const
{
    SearchParams p;
    p.text = m_query->text().simplified();
    if (const QString kind = m_kind->currentData().toString(); !kind.isEmpty())
        p.kinds = {kind};
    const SizeRange r = sizeRanges[std::clamp(m_size->currentIndex(), 0, int(std::size(sizeRanges)) - 1)];
    p.minSize = r.min;
    p.maxSize = r.max;
    if (const QString id = m_friendFilter->currentData().toString(); !id.isEmpty())
        p.friends = {id};
    p.onlineOnly = m_onlineOnly->isChecked();
    return p;
}

void SearchPage::scheduleSearch(int delayMs)
{
    m_debounce->start(delayMs);
}

void SearchPage::runSearch()
{
    m_debounce->stop();
    const SearchParams params = currentParams();
    const int request = ++m_request;
    if (params.text.isEmpty()) {
        m_shown = params;
        m_model->clear();
        runNews(params, request);
        return;
    }
    if (!m_lists->isConnected())
        return;
    m_lists->search(
        params, this,
        [this, request, params](const SearchResults &r) {
            if (request == m_request)
                showResults(r, params);
        },
        [this, request](const RpcError &e) {
            if (request != m_request)
                return;
            m_model->clear();
            m_status->clear();
            showMessage(tr("Search failed"), Ui::sentence(e.message));
        });
}

void SearchPage::runNews(const SearchParams &params, int request)
{
    m_newsStale = false;
    if (!m_lists->hasNews() || (m_friends->isLoaded() && m_friends->friends().isEmpty())) {
        showHint();
        return;
    }
    if (m_stack->currentWidget() != m_news)
        showHint(); // until it's here
    SearchParams news = params;
    news.limit = m_newsLimit;
    m_lists->news(
        news, this,
        [this, request, news](const QList<NewsEntry> &entries) {
            if (request == m_request)
                showNews(entries, news);
        },
        [this, request](const RpcError &e) {
            if (request != m_request)
                return;
            m_status->clear();
            showMessage(tr("Couldn't load what's new"), Ui::sentence(e.message));
        });
}

void SearchPage::showNews(const QList<NewsEntry> &entries, const SearchParams &params)
{
    m_news->setEntries(entries, params);
    if (entries.isEmpty()) {
        const bool filtered = !params.kinds.isEmpty() || params.minSize > 0 || params.maxSize > 0
                              || !params.friends.isEmpty() || params.onlineOnly;
        if (filtered) {
            m_status->clear();
            showMessage(tr("Nothing new with these filters"),
                        tr("Try fewer filters, or type part of a name to search everything."));
        } else {
            showHint();
        }
        return;
    }
    m_stack->setCurrentWidget(m_news);
    m_status->setText(entries.size() >= params.limit
                          ? tr("The latest %1 additions").arg(QLocale().toString(entries.size()))
                      : entries.size() == 1 ? tr("1 addition")
                                            : tr("%1 additions").arg(QLocale().toString(entries.size())));
}

// What the page is for, while there's nothing to list.
void SearchPage::showHint()
{
    m_status->clear();
    if (m_friends->isLoaded() && m_friends->friends().isEmpty()) {
        showMessage(tr("Search your friends' files"),
                    tr("Add friends on the Friends page, and their shared files show up here."));
        return;
    }
    QString text = tr("Type part of a name. Small typos are fine, folders are found too, and "
                      "files several friends have are shown once.");
    if (m_lists->hasNews())
        text += u"\n\n"_s + tr("Files your friends add from now on are listed here while you aren't searching.");
    else if (m_lists->isConnected())
        text += u"\n\n"_s + tr("With a newer version of the Relvia daemon, what your friends added lately is "
                                "listed here too.");
    showMessage(tr("Search your friends' files"), text);
}

void SearchPage::showEvent(QShowEvent *event)
{
    QWidget::showEvent(event);
    if (m_newsStale)
        scheduleSearch(0);
}

void SearchPage::showResults(const SearchResults &results, const SearchParams &params)
{
    // A refresh of the same search (a friend's list changed) updates the rows
    // where they are. With new results, the list is filled again and only
    // keeps the selection and scroll position.
    const bool refresh = params == m_shown;
    if (!refresh || !m_model->updateResults(results))
        fillResults(results, refresh);
    m_shown = params;

    const QLocale loc;
    if (results.results.isEmpty()) {
        m_status->clear();
        const bool filtered = !params.kinds.isEmpty() || params.minSize > 0 || params.maxSize > 0
                              || !params.friends.isEmpty() || params.onlineOnly;
        QString text = filtered ? tr("Try fewer filters, or check the spelling.")
                                : tr("Check the spelling, or try fewer words.");
        const bool anyList = std::ranges::any_of(m_friends->friends(), [](const Friend &f) {
            return f.listState != "none"_L1 && !f.listState.isEmpty();
        });
        if (!anyList)
            text = tr("None of your friends' file lists have arrived yet.");
        showMessage(tr("Nothing matches “%1”").arg(params.text), text);
        return;
    }
    m_stack->setCurrentWidget(m_view);
    QString status = results.total == 1 ? tr("1 result") : tr("%1 results").arg(loc.toString(results.total));
    if (results.total > results.results.size())
        status += tr(", showing the best %1").arg(loc.toString(results.results.size()));
    status += results.elapsedMs < 1 ? tr(" · under 1 ms")
                                     : tr(" · %1 ms").arg(loc.toString(qRound(results.elapsedMs)));
    m_status->setText(status);
}

void SearchPage::fillResults(const SearchResults &results, bool refresh)
{
    QStringList selected;
    QString current;
    int scroll = 0;
    if (refresh) {
        for (const QModelIndex &i : m_view->selectionModel()->selectedRows())
            if (i.data(SearchModel::IsResultRole).toBool())
                selected << i.data(SearchModel::KeyRole).toString();
        current = m_view->currentIndex().data(SearchModel::KeyRole).toString();
        scroll = m_view->verticalScrollBar()->value();
    }
    QStringList expanded;
    for (int row = 0; refresh && row < m_proxy->rowCount(); ++row) {
        const QModelIndex i = m_proxy->index(row, 0);
        if (m_view->isExpanded(i))
            expanded << i.data(SearchModel::KeyRole).toString();
    }

    m_model->setResults(results);

    for (const QString &key : std::as_const(expanded))
        m_view->expand(m_proxy->mapFromSource(m_model->indexOfKey(key)));
    QItemSelection sel;
    for (const QString &key : std::as_const(selected)) {
        const QModelIndex i = m_proxy->mapFromSource(m_model->indexOfKey(key));
        if (i.isValid())
            sel.select(i, i.siblingAtColumn(SearchModel::ColumnCount - 1));
    }
    if (!current.isEmpty())
        if (const QModelIndex i = m_proxy->mapFromSource(m_model->indexOfKey(current)); i.isValid())
            m_view->selectionModel()->setCurrentIndex(i, QItemSelectionModel::NoUpdate);
    m_view->selectionModel()->select(sel, QItemSelectionModel::ClearAndSelect);
    if (refresh)
        m_view->verticalScrollBar()->setValue(scroll);
    else
        m_view->scrollToTop();
}

void SearchPage::showMessage(const QString &title, const QString &text)
{
    m_messageTitle->setText(title);
    m_messageText->setText(text);
    m_messageText->setVisible(!text.isEmpty());
    Ui::fixWrappedLabelWidth(m_messageText, 380);
    m_stack->setCurrentWidget(m_messagePage);
}

void SearchPage::onListChanged()
{
    // Lists change in bursts while friends connect; refresh once it settles.
    if (m_shown.text.isEmpty() && !isVisible())
        m_newsStale = true; // nobody is looking
    else if (!m_debounce->isActive())
        scheduleSearch(RefreshDelayMs);
}

void SearchPage::showSelectedInBrowse()
{
    const QModelIndex index = m_proxy->mapToSource(m_view->currentIndex());
    const SearchResult *r = m_model->resultAt(index);
    if (r && r->folder)
        Q_EMIT showInBrowse(r->folder->friendId, r->folder->shareId, r->folder->path, {});
    else if (const SearchLocation *l = m_model->locationAt(index))
        Q_EMIT showInBrowse(l->friendId, l->shareId, l->path, l->name);
}

namespace {
// The copy to download a result from: the row's own copy, or for a result
// row the best-matching copy whose friend is online.
const SearchLocation *sourceFor(const SearchModel *model, const QModelIndex &index)
{
    const SearchResult *r = model->resultAt(index);
    if (!r)
        return nullptr;
    if (!index.data(SearchModel::IsResultRole).toBool())
        return model->locationAt(index);
    for (const SearchLocation &l : r->locations) {
        if (l.online)
            return &l;
    }
    return r->locations.isEmpty() ? nullptr : &r->locations.first();
}
} // namespace

void SearchPage::activate(const QModelIndex &index)
{
    const QModelIndex source = m_proxy->mapToSource(index);
    const SearchResult *r = m_model->resultAt(source);
    const SearchLocation *l = sourceFor(m_model, source);
    if (r && r->folder)
        Q_EMIT showInBrowse(r->folder->friendId, r->folder->shareId, r->folder->path, {});
    else if (r && l)
        m_downloads->activateFile({l->friendId, r->hash, r->size, l->name, r->have}, this);
}

void SearchPage::downloadSelected(bool chooseFolder)
{
    const QModelIndexList rows = m_view->selectionModel()->selectedRows();
    QList<SearchFolder> selected;
    for (const QModelIndex &i : rows) {
        if (const SearchResult *r = m_model->resultAt(m_proxy->mapToSource(i)); r && r->folder)
            selected.append(*r->folder);
    }
    // What's in a selected folder comes with it.
    const auto isIn = [](const SearchFolder &f, const SearchFolder &in) {
        return f.path != in.path && in.contains(f.friendId, f.shareId, f.path);
    };
    QList<SearchFolder> folders;
    for (const SearchFolder &f : std::as_const(selected)) {
        if (std::ranges::none_of(selected, [&](const SearchFolder &in) { return isIn(f, in); }))
            folders.append(f);
    }
    const auto comesAlong = [&folders](const SearchResult &r) {
        return std::ranges::any_of(r.locations, [&](const SearchLocation &l) {
            return std::ranges::any_of(folders, [&](const SearchFolder &f) {
                return f.contains(l.friendId, l.shareId, l.path);
            });
        });
    };
    QList<DownloadActions::File> files;
    QStringList seen;
    for (const QModelIndex &i : rows) {
        const QModelIndex source = m_proxy->mapToSource(i);
        const SearchResult *r = m_model->resultAt(source);
        const SearchLocation *l = sourceFor(m_model, source);
        if (!r || !l || r->folder || seen.contains(r->hash) || comesAlong(*r))
            continue;
        seen.append(r->hash);
        files.append({l->friendId, r->hash, r->size, l->name, r->have});
    }
    if (files.isEmpty() && folders.isEmpty())
        return;
    QString dir;
    if (chooseFolder) {
        dir = m_downloads->chooseFolder(this);
        if (dir.isEmpty())
            return;
    }
    for (const SearchFolder &f : std::as_const(folders))
        m_downloads->downloadFolder(f.friendId, f.shareId, f.path, this, dir);
    if (!files.isEmpty())
        m_downloads->downloadFiles(files, this, dir);
}

void SearchPage::copyNames()
{
    QStringList names;
    for (const QModelIndex &i : m_view->selectionModel()->selectedRows())
        if (const SearchLocation *l = m_model->locationAt(m_proxy->mapToSource(i)))
            names << l->name;
    names.removeDuplicates();
    if (!names.isEmpty())
        QApplication::clipboard()->setText(names.join(u'\n'));
}

void SearchPage::copyHashes()
{
    QStringList hashes;
    for (const QModelIndex &i : m_view->selectionModel()->selectedRows())
        if (const SearchResult *r = m_model->resultAt(m_proxy->mapToSource(i)); r && !r->folder)
            hashes << r->hash;
    hashes.removeDuplicates();
    if (!hashes.isEmpty())
        QApplication::clipboard()->setText(hashes.join(u'\n'));
}
