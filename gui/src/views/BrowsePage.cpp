// SPDX-License-Identifier: GPL-3.0-or-later
#include "views/BrowsePage.h"

#include "client/FriendsService.h"
#include "client/SharesService.h"
#include "client/TransfersService.h"
#include "views/AppSettings.h"
#include "views/DownloadActions.h"
#include "views/FileActions.h"
#include "views/FilterHeader.h"
#include "models/StatusIcon.h"
#include "models/SteadySortProxy.h"
#include "views/LeftEdgeResize.h"
#include "views/UiHelpers.h"

#include <QAction>
#include <QApplication>
#include <QCheckBox>
#include <QClipboard>
#include <QComboBox>
#include <QEvent>
#include <QHBoxLayout>
#include <QHeaderView>
#include <QLabel>
#include <QLocale>
#include <QMenu>
#include <QSettings>
#include <QScopedValueRollback>
#include <QSplitter>
#include <QStackedWidget>
#include <QStandardItemModel>
#include <QTimer>
#include <QToolButton>
#include <QTreeView>
#include <QVBoxLayout>

#include <algorithm>
#include <map>
#include <tuple>

using namespace Qt::StringLiterals;

namespace {

constexpr int NotFoundCode = -32011;

// Folder tree roles.
enum TreeRole {
    TreeSortRole = Qt::UserRole + 1,
    ShareRole,
    PathRole,
    LoadedRole, // children reflect the folder's listing
    DummyRole,  // placeholder child so an unloaded folder shows an arrow
};

// Content list roles.
enum ContentRole {
    ContentSortRole = Qt::UserRole + 1,
    IsFolderRole,
    NameRole,
    HashRole,
    FolderShareRole,
    FileIndexRole, // index into m_listing.files
};

enum ContentColumn { NameColumn, SizeColumn, TypeColumn, ModifiedColumn, ContentColumnCount };

QString joinPath(const QString &dir, const QString &name)
{
    return dir.isEmpty() ? name : dir + u'/' + name;
}

QString sizeText(qint64 bytes)
{
    return QLocale().formattedDataSize(bytes, 1, QLocale::DataSizeIecFormat);
}

QString filesText(qint64 n)
{
    return n == 1 ? BrowsePage::tr("1 file") : BrowsePage::tr("%1 files").arg(QLocale().toString(n));
}

// Folders sort before files by name; a leading 0/1 keeps them apart.
QString nameKey(bool folder, const QString &name)
{
    return (folder ? u"0"_s : u"1"_s) + name.toCaseFolded();
}

QStandardItem *dummyItem()
{
    auto *dummy = new QStandardItem;
    dummy->setData(true, DummyRole);
    dummy->setFlags(Qt::NoItemFlags);
    return dummy;
}

bool isDummy(const QStandardItem *item)
{
    return item && item->data(DummyRole).toBool();
}

} // namespace

const QString BrowsePage::OwnId = u":own"_s;

BrowsePage::BrowsePage(FriendsService *friends, FileListService *lists, SharesService *shares,
                       DownloadActions *downloads, QWidget *parent)
    : QWidget(parent)
    , m_friends(friends)
    , m_lists(lists)
    , m_shares(shares)
    , m_downloads(downloads)
    , m_friendCombo(new QComboBox(this))
    , m_viewerLabel(new QLabel(tr("S&how:"), this))
    , m_viewerCombo(new QComboBox(this))
    , m_only(new QCheckBox(tr("Only &copies"), this))
    , m_softRefresh(new QTimer(this))
    , m_lateRefresh(new QTimer(this))
    , m_status(new QLabel(this))
    , m_up(new QToolButton(this))
    , m_breadcrumb(new QLabel(this))
    , m_tree(new QTreeView(this))
    , m_treeModel(new QStandardItemModel(this))
    , m_contentStack(new QStackedWidget(this))
    , m_view(new QTreeView(this))
    , m_header(new FilterHeader(NameColumn, m_view))
    , m_noMatches(new QLabel(m_view->viewport()))
    , m_model(new QStandardItemModel(0, ContentColumnCount, this))
    , m_proxy(new SteadySortProxy(this))
    , m_messagePage(new QWidget(this))
    , m_messageTitle(new QLabel(this))
    , m_messageText(new QLabel(this))
{
    m_friendCombo->setMinimumContentsLength(18);
    m_friendCombo->setSizeAdjustPolicy(QComboBox::AdjustToMinimumContentsLengthWithIcon);
    m_friendCombo->setAccessibleName(tr("Friend"));
    m_friendCombo->setIconSize(QSize(10, 10));
    connect(m_friendCombo, &QComboBox::activated, this, &BrowsePage::onFriendChosen);
    auto *friendLabel = new QLabel(tr("&Friend:"), this);
    friendLabel->setBuddy(m_friendCombo);
    m_viewerCombo->setSizeAdjustPolicy(QComboBox::AdjustToContents);
    m_viewerCombo->setAccessibleName(tr("Show"));
    m_viewerCombo->setToolTip(tr("Everything you share, or only what one friend gets in your file list"));
    m_viewerLabel->setBuddy(m_viewerCombo);
    m_viewerLabel->hide();
    m_viewerCombo->hide();
    m_viewer = QSettings().value(AppSettings::instance()->layoutKey(u"browseViewer"_s)).toString();
    connect(m_viewerCombo, &QComboBox::activated, this, &BrowsePage::onViewerChosen);
    m_only->setToolTip(tr("Show just the files with only one copy, as far as Relvia can see.\n"
                          "In My Shares: files no friend shares a copy of with you.\n"
                          "For a friend: files that neither you nor another friend shares."));
    m_only->hide();
    connect(m_only, &QCheckBox::toggled, this, &BrowsePage::onOnlyToggled);
    Ui::makeSecondary(m_status);
    m_status->setTextInteractionFlags(Qt::TextSelectableByMouse);

    auto *top = new QHBoxLayout;
    top->addWidget(friendLabel);
    top->addWidget(m_friendCombo);
    top->addSpacing(8);
    top->addWidget(m_viewerLabel);
    top->addWidget(m_viewerCombo);
    top->addSpacing(8);
    top->addWidget(m_only);
    top->addSpacing(8);
    top->addWidget(m_status, 1);

    // Path bar.
    m_up->setIcon(Ui::themeIcon(QIcon::ThemeIcon::GoUp));
    m_up->setToolTip(tr("Up one folder (Alt+Up)"));
    m_up->setShortcut(QKeySequence(Qt::ALT | Qt::Key_Up));
    m_up->setAutoRaise(true);
    // A smaller arrow in a button of the usual size.
    const QSize upSize = m_up->sizeHint();
    m_up->setIconSize(m_up->iconSize() * 3 / 4);
    m_up->setFixedSize(upSize);
    connect(m_up, &QToolButton::clicked, this, &BrowsePage::goUp);
    m_breadcrumb->setTextFormat(Qt::RichText);
    m_breadcrumb->setTextInteractionFlags(Qt::LinksAccessibleByMouse | Qt::LinksAccessibleByKeyboard);
    m_breadcrumb->setAccessibleName(tr("Current folder"));
    connect(m_breadcrumb, &QLabel::linkActivated, this, [this](const QString &link) {
        // "share:<id>/<path>"; the path is everything after the first '/'.
        const QString rest = link.mid(6);
        const qsizetype slash = rest.indexOf(u'/');
        navigate({rest.left(slash).toLongLong(), slash < 0 ? QString() : rest.mid(slash + 1)});
    });
    auto *pathBar = new QHBoxLayout;
    pathBar->setSpacing(4);
    pathBar->addWidget(m_up);
    pathBar->addWidget(m_breadcrumb, 1);

    // Folder tree.
    m_treeModel->setSortRole(TreeSortRole);
    m_tree->setModel(m_treeModel);
    m_tree->setHeaderHidden(true);
    m_tree->setUniformRowHeights(true);
    m_tree->setEditTriggers(QAbstractItemView::NoEditTriggers);
    m_tree->setAccessibleName(tr("Folders"));
    m_tree->setSelectionMode(QAbstractItemView::ExtendedSelection);
    m_tree->setContextMenuPolicy(Qt::CustomContextMenu);
    connect(m_tree, &QTreeView::customContextMenuRequested, this, &BrowsePage::showTreeMenu);
    connect(m_tree, &QTreeView::expanded, this, &BrowsePage::onTreeExpanded);
    connect(m_tree->selectionModel(), &QItemSelectionModel::currentChanged, this,
            &BrowsePage::onTreeSelected);

    // Folder contents.
    m_model->setHorizontalHeaderLabels({tr("Name"), tr("Size"), tr("Type"), tr("Modified")});
    m_model->setSortRole(ContentSortRole);
    m_proxy->setSourceModel(m_model);
    m_proxy->setSortRole(ContentSortRole);
    m_proxy->setFilterKeyColumn(NameColumn);
    m_proxy->setFilterRole(NameRole);
    m_proxy->setFilterCaseSensitivity(Qt::CaseInsensitive);
    m_view->setHeader(m_header);
    m_view->setModel(m_proxy);
    m_view->setRootIsDecorated(false);
    m_view->setUniformRowHeights(true);
    m_view->setAllColumnsShowFocus(true);
    m_view->setSortingEnabled(true);
    m_view->sortByColumn(NameColumn, Qt::AscendingOrder);
    m_view->setSelectionMode(QAbstractItemView::ExtendedSelection);
    m_view->setEditTriggers(QAbstractItemView::NoEditTriggers);
    m_view->setContextMenuPolicy(Qt::CustomContextMenu);
    m_view->setAccessibleName(tr("Folder contents"));
    QHeaderView *hdr = m_view->header();
    hdr->setStretchLastSection(false);
    hdr->setSectionResizeMode(NameColumn, QHeaderView::Stretch);
    hdr->resizeSection(SizeColumn, 90);
    hdr->resizeSection(TypeColumn, 100);
    hdr->resizeSection(ModifiedColumn, 140);
    LeftEdgeResize::install(hdr);
    connect(m_view, &QTreeView::activated, this, &BrowsePage::openIndex);

    // Filter by name, from the button in the Name header or Ctrl+Shift+F
    // (Ctrl+F is Find Files).
    connect(m_header, &FilterHeader::filterChanged, this, [this](const QString &text) {
        m_proxy->setFilterFixedString(text);
        m_proxy->resort(); // rows that show again go to their place
        updateNoMatches();
    });
    auto *find = new QAction(tr("&Filter by Name…"), this);
    find->setShortcut(QKeySequence(Qt::CTRL | Qt::SHIFT | Qt::Key_F));
    find->setShortcutContext(Qt::WindowShortcut); // anywhere while this page shows
    m_header->setShortcut(find->shortcut());
    addAction(find);
    connect(find, &QAction::triggered, this, [this] {
        if (m_contentStack->currentWidget() == m_view)
            m_header->openFilter();
    });
    Ui::makeSecondary(m_noMatches);
    m_noMatches->setAlignment(Qt::AlignCenter);
    m_noMatches->setWordWrap(true);
    m_noMatches->setTextFormat(Qt::RichText);
    m_noMatches->setTextInteractionFlags(Qt::LinksAccessibleByMouse | Qt::LinksAccessibleByKeyboard);
    connect(m_noMatches, &QLabel::linkActivated, this, [this] { m_header->setFilterText({}); });
    auto *noMatchesLayout = new QVBoxLayout(m_view->viewport());
    noMatchesLayout->addSpacing(24);
    noMatchesLayout->addWidget(m_noMatches);
    noMatchesLayout->addStretch(1);
    m_noMatches->hide();

    auto *copyName = new QAction(Ui::themeIcon(QIcon::ThemeIcon::EditCopy), tr("&Copy Name"), this);
    copyName->setShortcut(QKeySequence::Copy);
    copyName->setShortcutContext(Qt::WidgetWithChildrenShortcut);
    m_view->addAction(copyName);
    connect(copyName, &QAction::triggered, this, &BrowsePage::copyNames);
    auto *copyHash = new QAction(tr("Copy &Hash"), this);
    connect(copyHash, &QAction::triggered, this, &BrowsePage::copyHashes);
    connect(m_view, &QTreeView::customContextMenuRequested, this,
            [this, copyName, copyHash](const QPoint &pos) {
                const QModelIndex index = m_view->indexAt(pos);
                if (!index.isValid())
                    return;
                QMenu menu(this);
                const bool folder = index.siblingAtColumn(NameColumn).data(IsFolderRole).toBool();
                if (folder) {
                    QAction *open = menu.addAction(tr("&Open"), this, [this, index] { openIndex(index); });
                    menu.setDefaultAction(open);
                }
                if (isOwn() && !folder) {
                    // Our own file: open it here, through a path mapping if
                    // the daemon is on another computer.
                    FileActions *files = m_downloads->files();
                    const QString path = ownFilePath(index);
                    if (!path.isEmpty()) {
                        menu.setToolTipsVisible(true);
                        const bool mapped = files->isMapped(path);
                        QAction *open = menu.addAction(tr("&Open"), this,
                                                       [this, files, path] { files->open(path, this); });
                        QAction *show = menu.addAction(tr("Show in &Folder"), this, [this, files, path] {
                            files->showInFolder(path, this);
                        });
                        for (QAction *a : {open, show}) {
                            a->setEnabled(mapped);
                            if (!mapped)
                                a->setToolTip(files->unmappedReason(path));
                        }
                        if (mapped)
                            menu.setDefaultAction(open);
                        if (files->canSetUpMapping(path))
                            menu.addAction(tr("Set Up Path &Mapping…"), this,
                                           [files, path] { Q_EMIT files->pathMappingRequested(path); });
                        menu.addAction(tr("Copy &Daemon Path"), this,
                                       [files, path] { files->copyDaemonPath(path); });
                    }
                }
                if (!isOwn()) { // nothing to download from ourselves
                    const QModelIndexList picked = m_view->selectionModel()->selectedRows(NameColumn);
                    const qsizetype count = picked.size();
                    // A folder then means just what's shown of it.
                    const bool onlyPart = isOnly() && std::ranges::any_of(picked, [](const QModelIndex &i) {
                        return i.data(IsFolderRole).toBool();
                    });
                    QAction *download = menu.addAction(
                        Ui::themeIcon(QIcon::ThemeIcon::GoDown),
                        onlyPart ? tr("&Download Only Copies")
                                 : folder && count == 1 ? tr("&Download Folder") : tr("&Download"),
                        this,
                        [this] { downloadSelected(false); });
                    if (!folder)
                        menu.setDefaultAction(download);
                    menu.addAction(tr("Download &To…"), this, [this] { downloadSelected(true); });
                }
                if (!menu.isEmpty())
                    menu.addSeparator();
                menu.addAction(copyName);
                copyHash->setEnabled(std::ranges::any_of(
                    m_view->selectionModel()->selectedRows(NameColumn),
                    [](const QModelIndex &i) { return !i.data(IsFolderRole).toBool(); }));
                menu.addAction(copyHash);
                menu.exec(m_view->viewport()->mapToGlobal(pos));
            });

    // Message page (no friends, nothing shared, errors).
    Ui::makeHeading(m_messageTitle, 1.2);
    Ui::makeSecondary(m_messageText);
    m_messageText->setAlignment(Qt::AlignCenter);
    m_messageText->setWordWrap(true);
    auto *messageLayout = new QVBoxLayout(m_messagePage);
    messageLayout->addStretch(1);
    messageLayout->addWidget(m_messageTitle, 0, Qt::AlignHCenter);
    messageLayout->addWidget(m_messageText, 0, Qt::AlignHCenter);
    messageLayout->addStretch(2);
    m_contentStack->addWidget(m_view);
    m_contentStack->addWidget(m_messagePage);

    auto *splitter = new QSplitter(Qt::Horizontal, this);
    splitter->setObjectName(u"browseSplit"_s);
    m_tree->setObjectName(u"browseFolders"_s);
    m_view->setObjectName(u"browseFiles"_s);
    splitter->addWidget(m_tree);
    splitter->addWidget(m_contentStack);
    splitter->setStretchFactor(1, 1);
    splitter->setSizes({220, 600});
    splitter->setCollapsible(1, false);

    auto *layout = new QVBoxLayout(this);
    layout->addLayout(top);
    layout->addLayout(pathBar);
    layout->addWidget(splitter, 1);

    connect(m_friends, &FriendsService::friendsReset, this, &BrowsePage::rebuildFriends);
    connect(m_friends, &FriendsService::loadedChanged, this, &BrowsePage::rebuildFriends);
    connect(m_friends, &FriendsService::friendUpdated, this, [this](int index) {
        updateFriendNames();
        if (index >= 0 && index < m_friends->friends().size()
            && m_friends->friends().at(index).id == m_friendId)
            updateStatus();
    });
    connect(m_lists, &FileListService::listChanged, this, &BrowsePage::onListChanged);
    TransfersService *transfers = m_downloads->transfers();
    connect(transfers, &TransfersService::downloadsReset, this, &BrowsePage::updateFileStates);
    connect(transfers, &TransfersService::downloadChanged, this, &BrowsePage::updateFileStates);
    connect(m_lists, &FileListService::connectedChanged, this, [this](bool connected) {
        if (!connected)
            return;
        // Reload after a reconnect, perhaps to another daemon (which may
        // or may not have shares.browse).
        m_haveListing = false;
        rebuildFriends();
    });

    // My Shares follows the index and the shares' settings, at most about
    // once a second while indexing. So do only copies, a friend's too: a
    // file we have isn't one.
    m_softRefresh->setSingleShot(true);
    m_softRefresh->setInterval(1000);
    connect(m_softRefresh, &QTimer::timeout, this, [this] {
        if (isOwn() || isOnly())
            refresh();
    });
    m_lateRefresh->setSingleShot(true);
    m_lateRefresh->setInterval(61000);
    connect(m_lateRefresh, &QTimer::timeout, this, [this] {
        if (isOnly())
            refresh();
    });
    connect(m_shares, &SharesService::sharesReset, this, [this] {
        if (isOwn() || isOnly())
            scheduleRefresh();
    });
    connect(m_shares, &SharesService::indexStatusChanged, this, [this] {
        if (!isOwn() && !isOnly())
            return;
        updateStatus();
        const qint64 revision = m_shares->indexStatus().revision;
        if (revision != m_ownRevision) {
            m_ownRevision = revision;
            scheduleRefresh();
        }
    });
    rebuildFriends();
}

// --- Friends ----------------------------------------------------------------

void BrowsePage::rebuildFriends()
{
    QList<const Friend *> list;
    for (const Friend &f : m_friends->friends())
        list.append(&f);
    std::ranges::sort(list, [](const Friend *a, const Friend *b) {
        return QString::localeAwareCompare(a->displayName(), b->displayName()) < 0;
    });
    const bool own = m_lists->canBrowseOwn();
    m_only->setVisible(m_lists->hasOnlyCopies());
    const QSignalBlocker block(m_friendCombo);
    m_friendCombo->clear();
    if (own) {
        m_friendCombo->addItem(tr("My Shares"), OwnId);
        m_friendCombo->setItemData(0, tr("Your own shares, as friends get them"), Qt::ToolTipRole);
        if (!list.isEmpty())
            m_friendCombo->insertSeparator(1);
    }
    for (const Friend *f : list)
        m_friendCombo->addItem(f->fullName(), f->id);
    m_friendCombo->setEnabled(m_friendCombo->count() > 0);
    const bool viewerGone = rebuildViewers(list);

    QString want = m_friendId;
    if (want.isEmpty() || m_friendCombo->findData(want) < 0)
        want = QSettings().value(AppSettings::instance()->layoutKey(u"browseFriend"_s)).toString();
    int row = m_friendCombo->findData(want);
    if (row < 0 && m_friendCombo->count() > 0)
        row = own && !list.isEmpty() ? 2 : 0; // a friend first, if there are any
    m_friendCombo->setCurrentIndex(row);
    updateFriendNames();
    const QString id = row >= 0 ? m_friendCombo->itemData(row).toString() : QString();
    if (id != m_friendId || !m_haveListing || (viewerGone && id == OwnId))
        setFriend(id);
    else
        updateStatus();
}

bool BrowsePage::rebuildViewers(const QList<const Friend *> &sorted)
{
    const QSignalBlocker block(m_viewerCombo);
    m_viewerCombo->clear();
    m_viewerCombo->addItem(tr("All my shares"), QString());
    for (const Friend *f : sorted)
        m_viewerCombo->addItem(tr("What %1 sees").arg(f->displayName()), f->id);
    int row = m_viewerCombo->findData(m_viewer);
    // Not while the friends are still loading: they may be there yet.
    const bool gone = row < 0 && m_friends->isLoaded();
    if (gone)
        m_viewer.clear();
    m_viewerCombo->setCurrentIndex(std::max(row, 0));
    return gone;
}

void BrowsePage::changeEvent(QEvent *event)
{
    QWidget::changeEvent(event);
    if (event->type() == QEvent::PaletteChange) {
        // These items hold colours made from the palette.
        updateFriendNames();
        updateFileStates();
    }
}

void BrowsePage::updateFriendNames()
{
    for (int i = 0; i < m_friendCombo->count(); ++i) {
        const Friend *f = m_friends->findFriend(m_friendCombo->itemData(i).toString());
        if (!f)
            continue;
        m_friendCombo->setItemText(i, f->fullName());
        m_friendCombo->setItemIcon(
            i, StatusIcon::dot(f->isOnline() ? StatusIcon::online() : StatusIcon::offline()));
    }
    for (int i = 1; i < m_viewerCombo->count(); ++i)
        if (const Friend *f = m_friends->findFriend(m_viewerCombo->itemData(i).toString()))
            m_viewerCombo->setItemText(i, tr("What %1 sees").arg(f->displayName()));
}

void BrowsePage::onFriendChosen()
{
    const QString id = m_friendCombo->currentData().toString();
    QSettings().setValue(AppSettings::instance()->layoutKey(u"browseFriend"_s), id);
    if (id != m_friendId)
        setFriend(id);
}

void BrowsePage::onViewerChosen()
{
    const QString id = m_viewerCombo->currentData().toString();
    QSettings().setValue(AppSettings::instance()->layoutKey(u"browseViewer"_s), id);
    if (id == m_viewer)
        return;
    m_viewer = id;
    if (isOwn())
        setFriend(OwnId);
}

void BrowsePage::showFriend(const QString &friendId)
{
    showLocation(friendId, 0, {});
}

void BrowsePage::showLocation(const QString &friendId, qint64 shareId, const QString &path,
                              const QString &select)
{
    const int row = m_friendCombo->findData(friendId);
    if (row < 0)
        return;
    m_friendCombo->setCurrentIndex(row);
    QSettings().setValue(AppSettings::instance()->layoutKey(u"browseFriend"_s), friendId);
    // What's asked for may have other copies.
    const bool wasOnly = isOnly();
    if (wasOnly) {
        const QSignalBlocker block(m_only);
        m_only->setChecked(false);
    }
    if (friendId != m_friendId || wasOnly)
        setFriend(friendId);
    navigate({shareId, path}, select);
}

void BrowsePage::showOnlyCopies()
{
    const int row = m_friendCombo->findData(OwnId);
    if (row < 0 || !m_lists->hasOnlyCopies())
        return;
    {
        const QSignalBlocker block(m_only);
        m_only->setChecked(true);
    }
    m_friendCombo->setCurrentIndex(row);
    m_viewerCombo->setCurrentIndex(0);
    m_viewer.clear();
    setFriend(OwnId);
}

bool BrowsePage::isOnly() const
{
    return m_only->isChecked() && m_lists->hasOnlyCopies();
}

void BrowsePage::onOnlyToggled()
{
    if (m_friendId.isEmpty())
        return;
    // Other folders, but the same place and name filter.
    ++m_generation;
    m_totalFiles = -1;
    m_treeModel->clear();
    m_haveListing = false;
    updateStatus();
    if (m_place.shareId != 0)
        loadRoots();
    load(m_place, {});
}

void BrowsePage::scheduleRefresh()
{
    if (!m_softRefresh->isActive())
        m_softRefresh->start();
    if (isOnly() && !m_lateRefresh->isActive())
        m_lateRefresh->start();
}

void BrowsePage::setFriend(const QString &friendId)
{
    m_friendId = friendId;
    ++m_generation;
    m_totalFiles = -1;
    m_softRefresh->stop();
    m_lateRefresh->stop();
    m_viewerLabel->setVisible(isOwn());
    m_viewerCombo->setVisible(isOwn());
    m_treeModel->clear();
    m_model->removeRows(0, m_model->rowCount());
    m_haveListing = false;
    m_place = {};
    updateStatus();
    if (friendId.isEmpty()) {
        ++m_request;
        updateBreadcrumb();
        if (m_friends->isLoaded())
            showMessage(tr("No friends yet"),
                        tr("Add friends on the Friends page to browse the files they share with you."));
        return;
    }
    loadRoots();
    navigate({});
}

void BrowsePage::fetch(const Place &place, std::function<void(const BrowseListing &)> onResult,
                       std::function<void(const RpcError &)> onError)
{
    if (isOwn())
        m_lists->browseOwn(m_viewer, place.shareId, place.path, this, std::move(onResult),
                           std::move(onError), isOnly());
    else
        m_lists->browse(m_friendId, place.shareId, place.path, this, std::move(onResult),
                        std::move(onError), isOnly());
}

void BrowsePage::loadRoots()
{
    const int generation = m_generation;
    fetch({}, [this, generation](const BrowseListing &l) {
        if (generation != m_generation)
            return;
        fillTreeChildren(m_treeModel->invisibleRootItem(), l.folders);
        selectInTree(m_place);
        updateTotals(l);
    });
}

void BrowsePage::updateTotals(const BrowseListing &top)
{
    if ((!isOwn() && !isOnly()) || top.shareId != 0)
        return;
    m_totalFiles = m_totalBytes = 0;
    for (const BrowseFolder &f : top.folders) {
        m_totalFiles += f.files;
        m_totalBytes += f.bytes;
    }
    updateStatus();
}

void BrowsePage::updateStatus()
{
    if (isOwn()) {
        QStringList parts;
        const Friend *viewer = m_friends->findFriend(m_viewer);
        if (isOnly())
            parts << (viewer ? tr("What %1 gets, and no friend shares a copy of with you").arg(viewer->displayName())
                             : tr("Files no friend shares a copy of with you"));
        else
            parts << (viewer ? tr("What %1 gets in your file list").arg(viewer->displayName())
                             : tr("Everything you share, whoever can see it"));
        if (m_totalFiles >= 0)
            parts << tr("%1, %2").arg(filesText(m_totalFiles), sizeText(m_totalBytes));
        if (!m_shares->indexStatus().isIdle())
            parts << (m_shares->indexStatus().isPaused() ? tr("indexing paused") : tr("indexing…"));
        m_status->setText(parts.join(u"  ·  "_s));
        return;
    }
    const Friend *f = m_friends->findFriend(m_friendId);
    if (!f) {
        m_status->clear();
        return;
    }
    QStringList parts;
    parts << (f->isOnline() ? tr("Online") : tr("Offline"));
    if (f->listState == "error"_L1) {
        parts << tr("Couldn't receive their file list: %1").arg(Ui::sentence(f->listError));
    } else if (f->listState == "syncing"_L1 && f->sharedFiles == 0) {
        parts << tr("Receiving their file list…");
    } else if (f->listState == "none"_L1 || f->listState.isEmpty()) {
        parts << (f->isOnline() ? tr("Receiving their file list…")
                                : tr("Their file list arrives the next time they're online"));
    } else {
        if (isOnly()) {
            parts << tr("Files neither you nor another friend shares");
            if (m_totalFiles >= 0)
                parts << tr("%1, %2").arg(filesText(m_totalFiles), sizeText(m_totalBytes));
        } else {
            parts << tr("%1, %2").arg(filesText(f->sharedFiles), sizeText(f->sharedBytes));
        }
        if (f->listState == "syncing"_L1)
            parts << tr("updating…");
        else if (!f->isOnline() && f->listSyncedAt.isValid())
            parts << tr("list from %1")
                         .arg(QLocale().toString(f->listSyncedAt.toLocalTime(), QLocale::ShortFormat));
    }
    m_status->setText(parts.join(u"  ·  "_s));
}

// --- Navigation -------------------------------------------------------------

void BrowsePage::navigate(const Place &place, const QString &select)
{
    m_header->setFilterText({}); // a filter is for one folder
    if (m_friendId.isEmpty())
        return;
    m_place = place;
    updateBreadcrumb();
    selectInTree(place);
    load(place, select);
}

void BrowsePage::load(const Place &place, const QString &select)
{
    const int request = ++m_request;
    if (isOnly() && !(m_haveListing && place == Place{m_listing.shareId, m_listing.path})) {
        // Finding them can take the daemon a while.
        QTimer::singleShot(500, this, [this, request] {
            if (request == m_request && m_answered != request)
                showMessage(tr("Calculating…"),
                            tr("Looking for files with only one copy. With many files, this can take a while."));
        });
    }
    fetch(
        place,
        [this, request, select](const BrowseListing &l) {
            if (request != m_request)
                return;
            m_answered = request;
            showListing(l, select);
        },
        [this, request, place](const RpcError &e) {
            if (request != m_request)
                return;
            m_answered = request;
            if (e.code == NotFoundCode && place.shareId != 0) {
                // Gone since: show the nearest folder that still exists.
                const qsizetype slash = place.path.lastIndexOf(u'/');
                const Place parent = place.path.isEmpty()
                                         ? Place{}
                                         : Place{place.shareId, slash < 0 ? QString() : place.path.left(slash)};
                const QScopedValueRollback guard(m_syncingTree, true);
                if (QStandardItem *item = treeItem(place, false))
                    (item->parent() ? item->parent() : m_treeModel->invisibleRootItem())->removeRow(item->row());
                navigate(parent);
                return;
            }
            showMessage(tr("Couldn't open the folder"), Ui::sentence(e.message));
        });
}

// Shows rows as the folder's contents. When the folder shown is only
// refreshed and has nothing new, they're updated in place: sizes change all
// the time while a share is indexed, and mustn't move rows sorted by them.
void BrowsePage::setRows(const QList<QList<QStandardItem *>> &rows, bool refresh)
{
    using Key = std::tuple<bool, qint64, QString>;
    const auto keyOf = [](const QStandardItem *name) {
        return Key(name->data(IsFolderRole).toBool(), name->data(FolderShareRole).toLongLong(),
                   name->data(NameRole).toString());
    };
    std::map<Key, QList<QStandardItem *>> next;
    for (const QList<QStandardItem *> &row : rows)
        next.emplace(keyOf(row.first()), row);
    int kept = 0;
    for (int i = 0; refresh && i < m_model->rowCount(); ++i)
        kept += int(next.count(keyOf(m_model->item(i, NameColumn))));
    if (refresh && kept == rows.size() && next.size() == size_t(rows.size())) {
        for (int i = m_model->rowCount() - 1; i >= 0; --i) {
            const auto it = next.find(keyOf(m_model->item(i, NameColumn)));
            if (it == next.end()) {
                m_model->removeRow(i);
                continue;
            }
            // Not setItem(): it announces a new layout, which sorts the rows.
            for (int c = 0; c < it->second.size(); ++c) {
                for (int role : {int(Qt::DisplayRole), int(Qt::DecorationRole), int(Qt::ToolTipRole),
                                 int(Qt::ForegroundRole), int(ContentSortRole), int(HashRole), int(FileIndexRole)})
                    m_model->item(i, c)->setData(it->second.at(c)->data(role), role);
            }
        }
        for (const QList<QStandardItem *> &row : rows)
            qDeleteAll(row);
        return;
    }
    m_model->removeRows(0, m_model->rowCount());
    // Each row goes to its place as it's added, rather than sorting all of
    // them for each.
    m_proxy->setDynamicSortFilter(true);
    for (const QList<QStandardItem *> &row : rows)
        m_model->appendRow(row);
    m_proxy->setDynamicSortFilter(false);
}

void BrowsePage::showListing(const BrowseListing &l, const QString &select)
{
    const bool refresh = m_haveListing && l.friendId == m_listing.friendId && l.shareId == m_listing.shareId
                         && l.path == m_listing.path;
    m_listing = l;
    m_haveListing = true;
    updateBreadcrumb();

    // Remember the selection and scroll position across a refresh.
    QStringList selected;
    for (const QModelIndex &i : m_view->selectionModel()->selectedRows(NameColumn))
        selected << i.data(NameRole).toString();
    const QString current = m_view->currentIndex().siblingAtColumn(NameColumn).data(NameRole).toString();
    if (!select.isEmpty())
        selected = {select};

    QList<QList<QStandardItem *>> rows;
    for (const BrowseFolder &f : l.folders) {
        auto *name = new QStandardItem(Ui::folderIcon(), f.name);
        name->setData(nameKey(true, f.name), ContentSortRole);
        name->setData(true, IsFolderRole);
        name->setData(f.name, NameRole);
        name->setData(f.shareId, FolderShareRole);
        name->setToolTip(filesText(f.files));
        auto *size = new QStandardItem(sizeText(f.bytes));
        size->setData(f.bytes, ContentSortRole);
        size->setTextAlignment(Qt::AlignRight | Qt::AlignVCenter);
        size->setToolTip(filesText(f.files));
        auto *type = new QStandardItem(l.shareId == 0 ? tr("Shared folder") : tr("Folder"));
        type->setData(u"0"_s, ContentSortRole);
        auto *modified = new QStandardItem;
        modified->setData(QString(), ContentSortRole);
        rows.append({name, size, type, modified});
    }
    for (const BrowseFile &f : l.files) {
        auto *name = new QStandardItem(Ui::fileIcon(f.name), f.name);
        name->setData(nameKey(false, f.name), ContentSortRole);
        name->setData(false, IsFolderRole);
        name->setData(f.name, NameRole);
        name->setData(f.hash, HashRole);
        name->setData(int(&f - l.files.constData()), FileIndexRole);
        auto *size = new QStandardItem(sizeText(f.size));
        size->setData(f.size, ContentSortRole);
        size->setTextAlignment(Qt::AlignRight | Qt::AlignVCenter);
        size->setToolTip(tr("%1 bytes").arg(QLocale().toString(f.size)));
        auto *type = new QStandardItem(FileKinds::label(f.kind));
        type->setData(u"1"_s + FileKinds::label(f.kind), ContentSortRole);
        const QDateTime local = f.modTime.toLocalTime();
        auto *modified = new QStandardItem(QLocale().toString(local, QLocale::ShortFormat));
        modified->setData(local, ContentSortRole);
        rows.append({name, size, type, modified});
    }
    setRows(rows, refresh);
    updateFileStates();
    updateNoMatches();

    QItemSelection sel;
    QModelIndex currentIndex;
    for (int row = 0; row < m_model->rowCount(); ++row) {
        const QString name = m_model->item(row, NameColumn)->data(NameRole).toString();
        const QModelIndex idx = m_proxy->mapFromSource(m_model->index(row, NameColumn));
        if (selected.contains(name))
            sel.select(idx, idx.siblingAtColumn(ContentColumnCount - 1));
        if (name == (select.isEmpty() ? current : select))
            currentIndex = idx;
    }
    if (currentIndex.isValid())
        m_view->selectionModel()->setCurrentIndex(currentIndex, QItemSelectionModel::NoUpdate);
    m_view->selectionModel()->select(sel, QItemSelectionModel::ClearAndSelect);
    if (!select.isEmpty() && currentIndex.isValid()) {
        m_view->scrollTo(currentIndex, QAbstractItemView::PositionAtCenter);
        m_view->setFocus();
    }

    updateTotals(l);

    // Keep the tree in step with what this listing says.
    QStandardItem *item = l.shareId == 0 ? m_treeModel->invisibleRootItem()
                                         : treeItem({l.shareId, l.path}, true);
    fillTreeChildren(item, l.folders);
    selectInTree(m_place);

    if (m_model->rowCount() > 0) {
        m_contentStack->setCurrentWidget(m_view);
        return;
    }
    if (isOwn()) {
        const Friend *viewer = m_friends->findFriend(m_viewer);
        if (!m_shares->indexStatus().isIdle() && !m_shares->indexStatus().isPaused())
            showMessage(tr("Nothing here yet"), tr("Relvia is still indexing your shares."));
        else if (isOnly() && (l.shareId != 0 || !m_shares->shares().isEmpty()))
            showMessage(tr("No files with only one copy"),
                        tr("As far as Relvia can see, a friend shares a copy of every file here."));
        else if (l.shareId != 0)
            showMessage(tr("This folder is empty"));
        else if (viewer)
            showMessage(tr("Nothing shared"),
                        tr("You don't share any folders with %1.").arg(viewer->displayName()));
        else
            showMessage(tr("Nothing shared"),
                        tr("You don't share any folders yet. Share one on the My Shares page."));
        return;
    }
    const Friend *f = m_friends->findFriend(m_friendId);
    const QString name = f ? f->displayName() : QString();
    if (isOnly() && (l.shareId != 0 || (f && f->sharedFiles > 0))) {
        showMessage(tr("No files with only one copy"),
                    tr("As far as Relvia can see, you or another friend have a copy of every file here."));
    } else if (l.shareId != 0) {
        showMessage(tr("This folder is empty"));
    } else if (!f || f->listState == "none"_L1 || f->listState.isEmpty()
               || (f->listState == "syncing"_L1 && f->sharedFiles == 0)) {
        showMessage(tr("No file list yet"),
                    f && f->isOnline() ? tr("Receiving %1's file list…").arg(name)
                                       : tr("%1's file list arrives the next time you're both online.").arg(name));
    } else if (f->listState == "error"_L1) {
        showMessage(tr("No file list"), tr("Couldn't receive %1's file list: %2")
                                            .arg(name, Ui::sentence(f->listError)));
    } else {
        showMessage(tr("Nothing shared"), tr("%1 doesn't share any folders with you.").arg(name));
    }
}

void BrowsePage::showMessage(const QString &title, const QString &text)
{
    m_messageTitle->setText(title);
    m_messageText->setText(text);
    m_messageText->setVisible(!text.isEmpty());
    Ui::fixWrappedLabelWidth(m_messageText, 380);
    m_contentStack->setCurrentWidget(m_messagePage);
}

void BrowsePage::updateBreadcrumb()
{
    m_up->setEnabled(!m_friendId.isEmpty() && m_place.shareId != 0);
    QString friendName;
    if (isOwn()) {
        friendName = tr("My Shares");
    } else if (const Friend *f = m_friends->findFriend(m_friendId)) {
        friendName = f->displayName();
    } else {
        m_breadcrumb->clear();
        return;
    }
    auto link = [](qint64 share, const QString &path, const QString &text) {
        return u"<a href=\"share:%1/%2\">%3</a>"_s.arg(share).arg(path.toHtmlEscaped(), text.toHtmlEscaped());
    };
    QStringList crumbs;
    const bool atTop = m_place.shareId == 0;
    crumbs << (atTop ? u"<b>%1</b>"_s.arg(friendName.toHtmlEscaped()) : link(0, {}, friendName));
    if (!atTop) {
        QString shareName = m_listing.shareId == m_place.shareId ? m_listing.shareName : QString();
        if (shareName.isEmpty())
            if (QStandardItem *item = treeItem({m_place.shareId, {}}, false))
                shareName = item->text();
        const QStringList parts = m_place.path.isEmpty() ? QStringList() : m_place.path.split(u'/');
        crumbs << (parts.isEmpty() ? u"<b>%1</b>"_s.arg(shareName.toHtmlEscaped())
                                   : link(m_place.shareId, {}, shareName));
        QString path;
        for (qsizetype i = 0; i < parts.size(); ++i) {
            path = joinPath(path, parts[i]);
            crumbs << (i + 1 == parts.size() ? u"<b>%1</b>"_s.arg(parts[i].toHtmlEscaped())
                                             : link(m_place.shareId, path, parts[i]));
        }
    }
    m_breadcrumb->setText(crumbs.join(u"  ›  "_s));
}

void BrowsePage::goUp()
{
    if (m_place.shareId == 0)
        return;
    if (m_place.path.isEmpty()) {
        navigate({}, m_listing.shareName);
        return;
    }
    const QString from = m_place.path.section(u'/', -1);
    const qsizetype slash = m_place.path.lastIndexOf(u'/');
    navigate({m_place.shareId, slash < 0 ? QString() : m_place.path.left(slash)}, from);
}

QString BrowsePage::ownFilePath(const QModelIndex &proxyIndex) const
{
    if (!isOwn() || m_listing.shareId == 0)
        return {};
    const QModelIndex name = proxyIndex.siblingAtColumn(NameColumn);
    if (name.data(IsFolderRole).toBool())
        return {};
    LocalCopy copy;
    copy.shareId = m_listing.shareId;
    copy.path = joinPath(m_listing.path, name.data(NameRole).toString());
    return m_downloads->sharePath(copy);
}

void BrowsePage::openIndex(const QModelIndex &proxyIndex)
{
    const QModelIndex name = proxyIndex.siblingAtColumn(NameColumn);
    if (!name.data(IsFolderRole).toBool()) {
        if (isOwn()) {
            FileActions *files = m_downloads->files();
            const QString path = ownFilePath(proxyIndex);
            if (path.isEmpty())
                return;
            if (files->isMapped(path))
                files->open(path, this);
            else
                Q_EMIT files->message(files->unmappedReason(path));
            return;
        }
        const int i = name.data(FileIndexRole).toInt();
        if (i >= 0 && i < m_listing.files.size()) {
            const BrowseFile &f = m_listing.files.at(i);
            m_downloads->activateFile({m_friendId, f.hash, f.size, f.name, f.have}, this);
        }
        return;
    }
    if (m_place.shareId == 0)
        navigate({name.data(FolderShareRole).toLongLong(), {}});
    else
        navigate({m_place.shareId, joinPath(m_place.path, name.data(NameRole).toString())});
}

void BrowsePage::updateFileStates()
{
    if (isOwn())
        return; // our own files: nothing to download
    for (int row = 0; row < m_model->rowCount(); ++row) {
        QStandardItem *name = m_model->item(row, NameColumn);
        if (name->data(IsFolderRole).toBool())
            continue;
        const int i = name->data(FileIndexRole).toInt();
        if (i < 0 || i >= m_listing.files.size())
            continue;
        const BrowseFile &f = m_listing.files.at(i);
        const DownloadActions::Status st = m_downloads->status(f.hash, f.size, f.have);
        QBrush brush; // default: the view's text colour
        if (st.state == DownloadActions::State::Have)
            brush = StatusIcon::alreadyHave();
        else if (st.state == DownloadActions::State::Downloading)
            brush = StatusIcon::downloading();
        for (int c = 0; c < ContentColumnCount; ++c) {
            if (QStandardItem *item = m_model->item(row, c))
                item->setData(brush.style() == Qt::NoBrush ? QVariant() : QVariant(brush),
                              Qt::ForegroundRole);
        }
        name->setToolTip(st.text);
    }
}

void BrowsePage::downloadSelected(bool chooseFolder)
{
    if (m_friendId.isEmpty() || isOwn())
        return;
    const QModelIndexList rows = m_view->selectionModel()->selectedRows(NameColumn);
    if (rows.isEmpty())
        return;
    QString dir;
    if (chooseFolder) {
        dir = m_downloads->chooseFolder(this);
        if (dir.isEmpty())
            return;
    }
    QList<DownloadActions::File> files;
    for (const QModelIndex &i : rows) {
        if (i.data(IsFolderRole).toBool()) {
            if (m_place.shareId == 0)
                m_downloads->downloadFolder(m_friendId, i.data(FolderShareRole).toLongLong(), {}, this, dir,
                                            isOnly());
            else
                m_downloads->downloadFolder(m_friendId, m_place.shareId,
                                            joinPath(m_place.path, i.data(NameRole).toString()), this, dir,
                                            isOnly());
            continue;
        }
        const int n = i.data(FileIndexRole).toInt();
        if (n >= 0 && n < m_listing.files.size()) {
            const BrowseFile &f = m_listing.files.at(n);
            files.append({m_friendId, f.hash, f.size, f.name, f.have});
        }
    }
    m_downloads->downloadFiles(files, this, dir);
}

void BrowsePage::onListChanged(const QString &friendId)
{
    // Only copies depend on everyone's lists.
    if (isOnly() && !m_friendId.isEmpty() && (isOwn() || (!friendId.isEmpty() && friendId != m_friendId))) {
        scheduleRefresh();
        return;
    }
    if (m_friendId.isEmpty() || isOwn() || (!friendId.isEmpty() && friendId != m_friendId))
        return;
    updateStatus();
    refresh();
    if (isOnly() && !m_lateRefresh->isActive())
        m_lateRefresh->start();
}

void BrowsePage::refresh()
{
    // Expanded folders reload when next expanded; the open one reloads now.
    std::function<void(QStandardItem *)> markStale = [&](QStandardItem *item) {
        for (int i = 0; i < item->rowCount(); ++i) {
            QStandardItem *child = item->child(i);
            if (isDummy(child))
                continue;
            child->setData(false, LoadedRole);
            markStale(child);
        }
    };
    markStale(m_treeModel->invisibleRootItem());
    if (m_place.shareId != 0)
        loadRoots(); // so removed shares disappear
    load(m_place, {});
}

// --- Folder tree ------------------------------------------------------------

BrowsePage::Place BrowsePage::placeOf(const QStandardItem *item)
{
    return {item->data(ShareRole).toLongLong(), item->data(PathRole).toString()};
}

QStandardItem *BrowsePage::treeItem(const Place &place, bool create)
{
    if (place.shareId == 0)
        return nullptr;
    QStandardItem *root = m_treeModel->invisibleRootItem();
    QStandardItem *item = nullptr;
    for (int i = 0; i < root->rowCount(); ++i) {
        if (root->child(i)->data(ShareRole).toLongLong() == place.shareId) {
            item = root->child(i);
            break;
        }
    }
    if (!item) {
        if (!create)
            return nullptr;
        const QString name = m_listing.shareId == place.shareId ? m_listing.shareName : QString();
        item = new QStandardItem(Ui::folderIcon(), name);
        item->setData(name.toCaseFolded(), TreeSortRole);
        item->setData(place.shareId, ShareRole);
        item->setData(QString(), PathRole);
        item->setData(false, LoadedRole);
        root->appendRow(item);
        root->sortChildren(0);
    }
    if (place.path.isEmpty())
        return item;
    QString path;
    for (const QString &part : place.path.split(u'/')) {
        path = joinPath(path, part);
        QStandardItem *next = nullptr;
        for (int i = 0; i < item->rowCount(); ++i) {
            QStandardItem *child = item->child(i);
            if (!isDummy(child) && child->text() == part) {
                next = child;
                break;
            }
        }
        if (!next) {
            if (!create)
                return nullptr;
            for (int i = item->rowCount() - 1; i >= 0; --i)
                if (isDummy(item->child(i)))
                    item->removeRow(i);
            next = new QStandardItem(Ui::folderIcon(), part);
            next->setData(part.toCaseFolded(), TreeSortRole);
            next->setData(place.shareId, ShareRole);
            next->setData(path, PathRole);
            next->setData(false, LoadedRole);
            item->appendRow(next);
            item->sortChildren(0);
        }
        item = next;
    }
    return item;
}

void BrowsePage::fillTreeChildren(QStandardItem *item, const QList<BrowseFolder> &folders)
{
    if (!item)
        return;
    const QScopedValueRollback guard(m_syncingTree, true);
    const bool top = item == m_treeModel->invisibleRootItem();
    const Place parent = top ? Place{} : placeOf(item);
    auto keyOf = [top](const QStandardItem *child) {
        return top ? QString::number(child->data(ShareRole).toLongLong()) : child->text();
    };
    auto keyOfFolder = [top](const BrowseFolder &f) { return top ? QString::number(f.shareId) : f.name; };

    QHash<QString, const BrowseFolder *> wanted;
    for (const BrowseFolder &f : folders)
        wanted.insert(keyOfFolder(f), &f);
    for (int i = item->rowCount() - 1; i >= 0; --i) {
        QStandardItem *child = item->child(i);
        if (isDummy(child) || !wanted.contains(keyOf(child)))
            item->removeRow(i);
    }
    QHash<QString, QStandardItem *> have;
    for (int i = 0; i < item->rowCount(); ++i)
        have.insert(keyOf(item->child(i)), item->child(i));
    for (const BrowseFolder &f : folders) {
        QStandardItem *child = have.value(keyOfFolder(f));
        if (!child) {
            child = new QStandardItem(Ui::folderIcon(), f.name);
            child->setData(top ? f.shareId : parent.shareId, ShareRole);
            child->setData(top ? QString() : joinPath(parent.path, f.name), PathRole);
            child->setData(false, LoadedRole);
            item->appendRow(child);
        }
        child->setText(f.name);
        child->setData(f.name.toCaseFolded(), TreeSortRole);
        child->setToolTip(tr("%1, %2").arg(filesText(f.files), sizeText(f.bytes)));
        if (!f.hasFolders) {
            if (child->rowCount() > 0)
                child->removeRows(0, child->rowCount());
            child->setData(true, LoadedRole);
        } else if (child->rowCount() == 0) {
            child->appendRow(dummyItem());
        }
    }
    item->sortChildren(0);
    if (!top)
        item->setData(true, LoadedRole);
}

void BrowsePage::onTreeExpanded(const QModelIndex &index)
{
    QStandardItem *item = m_treeModel->itemFromIndex(index);
    if (!item || item->data(LoadedRole).toBool())
        return;
    const Place place = placeOf(item);
    const int generation = m_generation;
    fetch(
        place,
        [this, generation, place](const BrowseListing &l) {
            if (generation == m_generation)
                fillTreeChildren(treeItem(place, false), l.folders);
        },
        [this, generation, place](const RpcError &) {
            if (generation != m_generation)
                return;
            if (QStandardItem *it = treeItem(place, false)) {
                for (int i = it->rowCount() - 1; i >= 0; --i)
                    if (isDummy(it->child(i)))
                        it->removeRow(i);
            }
        });
}

void BrowsePage::onTreeSelected()
{
    if (m_syncingTree)
        return;
    QStandardItem *item = m_treeModel->itemFromIndex(m_tree->currentIndex());
    if (!item || isDummy(item))
        return;
    const Place place = placeOf(item);
    if (place != m_place)
        navigate(place);
}

void BrowsePage::selectInTree(const Place &place)
{
    const QScopedValueRollback guard(m_syncingTree, true);
    QStandardItem *item = treeItem(place, false);
    if (item) {
        for (QStandardItem *p = item->parent(); p; p = p->parent())
            m_tree->expand(p->index());
        // Already current: keep the rest of a Ctrl+click selection.
        if (m_tree->currentIndex() != item->index())
            m_tree->setCurrentIndex(item->index());
        m_tree->scrollTo(item->index());
    } else {
        m_tree->setCurrentIndex({});
        m_tree->clearSelection();
    }
}

QList<BrowsePage::Place> BrowsePage::selectedTreePlaces() const
{
    QList<Place> all;
    for (const QModelIndex &i : m_tree->selectionModel()->selectedRows()) {
        const QStandardItem *item = m_treeModel->itemFromIndex(i);
        if (item && !isDummy(item))
            all.append(placeOf(item));
    }
    auto inside = [](const Place &p, const Place &outer) {
        return p.shareId == outer.shareId && p != outer
            && (outer.path.isEmpty() || p.path.startsWith(outer.path + u'/'));
    };
    QList<Place> places;
    for (const Place &p : all)
        if (std::ranges::none_of(all, [&](const Place &outer) { return inside(p, outer); }))
            places.append(p);
    return places;
}

void BrowsePage::showTreeMenu(const QPoint &pos)
{
    const QStandardItem *item = m_treeModel->itemFromIndex(m_tree->indexAt(pos));
    if (!item || isDummy(item))
        return;
    const QList<Place> places = selectedTreePlaces();
    if (places.isEmpty())
        return;
    QMenu menu(this);
    QAction *open = menu.addAction(tr("&Open"), this, [this, place = placeOf(item)] { navigate(place); });
    menu.setDefaultAction(open);
    if (!isOwn()) { // nothing to download from ourselves
        menu.addAction(Ui::themeIcon(QIcon::ThemeIcon::GoDown),
                       isOnly() ? tr("&Download Only Copies")
                                : places.size() == 1 ? tr("&Download Folder") : tr("&Download"),
                       this,
                       [this, places] { downloadFolders(places, false); });
        menu.addAction(tr("Download &To…"), this, [this, places] { downloadFolders(places, true); });
    }
    menu.addSeparator();
    menu.addAction(Ui::themeIcon(QIcon::ThemeIcon::EditCopy), tr("&Copy Name"), this, [this] {
        QStringList names;
        for (const QModelIndex &i : m_tree->selectionModel()->selectedRows())
            if (const QStandardItem *it = m_treeModel->itemFromIndex(i); it && !isDummy(it))
                names << it->text();
        if (!names.isEmpty())
            QApplication::clipboard()->setText(names.join(u'\n'));
    });
    menu.exec(m_tree->viewport()->mapToGlobal(pos));
}

void BrowsePage::downloadFolders(const QList<Place> &places, bool chooseFolder)
{
    if (m_friendId.isEmpty() || isOwn() || places.isEmpty())
        return;
    QString dir;
    if (chooseFolder) {
        dir = m_downloads->chooseFolder(this);
        if (dir.isEmpty())
            return;
    }
    for (const Place &p : places)
        m_downloads->downloadFolder(m_friendId, p.shareId, p.path, this, dir, isOnly());
}

void BrowsePage::updateNoMatches()
{
    const QString filter = m_header->filterText();
    const bool none = !filter.isEmpty() && m_model->rowCount() > 0 && m_proxy->rowCount() == 0;
    if (none)
        m_noMatches->setText(tr("No matches for “%1”").arg(filter).toHtmlEscaped()
                             + u"<br><br><a href=\"clear\">%1</a>"_s.arg(tr("Clear Filter")));
    m_noMatches->setVisible(none);
}

// --- Copy -------------------------------------------------------------------

void BrowsePage::copyNames()
{
    QStringList names;
    for (const QModelIndex &i : m_view->selectionModel()->selectedRows(NameColumn))
        names << i.data(NameRole).toString();
    if (!names.isEmpty())
        QApplication::clipboard()->setText(names.join(u'\n'));
}

void BrowsePage::copyHashes()
{
    QStringList hashes;
    for (const QModelIndex &i : m_view->selectionModel()->selectedRows(NameColumn))
        if (!i.data(IsFolderRole).toBool())
            hashes << i.data(HashRole).toString();
    if (!hashes.isEmpty())
        QApplication::clipboard()->setText(hashes.join(u'\n'));
}
