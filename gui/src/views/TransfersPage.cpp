// SPDX-License-Identifier: GPL-3.0-or-later
#include "views/TransfersPage.h"

#include "client/DaemonClient.h"
#include "client/SharesService.h"
#include "client/TransfersService.h"
#include "models/SteadySortProxy.h"
#include "models/TransfersModel.h"
#include "views/DownloadDetailPane.h"
#include "views/FileActions.h"
#include "views/LeftEdgeResize.h"
#include "views/UiHelpers.h"

#include <QApplication>
#include <QCheckBox>
#include <QDir>
#include <QDrag>
#include <QFileInfo>
#include <QHBoxLayout>
#include <QHeaderView>
#include <QLabel>
#include <QMenu>
#include <QMessageBox>
#include <QMimeData>
#include <QPainter>
#include <QPainterPath>
#include <QPushButton>
#include <QScrollArea>
#include <QSet>
#include <QSplitter>
#include <QStackedWidget>
#include <QStyledItemDelegate>
#include <QTabBar>
#include <QTabWidget>
#include <QTimer>
#include <QTreeView>
#include <QUrl>
#include <QVBoxLayout>

#include <algorithm>
#include <functional>

using namespace Qt::StringLiterals;

namespace {

// Draws the Progress column as a bar with the percentage on it. Painted
// here rather than by the style: some styles (Windows 11) draw progress
// bars as a thin line with the text beside it, which a cell clips.
class ProgressDelegate : public QStyledItemDelegate
{
public:
    using QStyledItemDelegate::QStyledItemDelegate;

    void paint(QPainter *painter, const QStyleOptionViewItem &option,
               const QModelIndex &index) const override
    {
        QStyleOptionViewItem item = option;
        initStyleOption(&item, index);
        item.text.clear();
        const QWidget *w = option.widget;
        QStyle *style = w ? w->style() : QApplication::style();
        style->drawControl(QStyle::CE_ItemViewItem, &item, painter, w); // selection background

        const double progress = std::clamp(index.data(DownloadsModel::ProgressRole).toDouble(), 0.0, 1.0);
        const QString text = index.data(Qt::DisplayRole).toString();
        const QPalette &pal = option.palette;
        const QRectF bar = QRectF(option.rect).adjusted(3, 4, -3, -4);
        const qreal radius = std::min<qreal>(4, bar.height() / 2);
        QRectF done = bar;
        done.setWidth(bar.width() * progress);
        if (option.direction == Qt::RightToLeft)
            done.moveRight(bar.right());

        painter->save();
        painter->setRenderHint(QPainter::Antialiasing);
        // A bar of its own (base colour, thin border) so it reads the same
        // on any row, selected or not.
        QColor border = pal.color(QPalette::Text);
        border.setAlphaF(0.25);
        painter->setPen(QPen(border, 1));
        painter->setBrush(pal.color(QPalette::Base));
        painter->drawRoundedRect(bar.adjusted(0.5, 0.5, -0.5, -0.5), radius, radius);
        QPainterPath track;
        track.addRoundedRect(bar, radius, radius);
        QPainterPath filled;
        filled.addRect(done);
        filled = filled.intersected(track);
        painter->setPen(Qt::NoPen);
        painter->setBrush(pal.color(QPalette::Highlight));
        painter->drawPath(filled);

        // The text: the highlight's text colour over the filled part, the
        // usual one over the rest.
        painter->setFont(option.font);
        painter->setClipPath(track.subtracted(filled));
        painter->setPen(pal.color(QPalette::Text));
        painter->drawText(bar, Qt::AlignCenter, text);
        painter->setClipPath(filled);
        painter->setPen(pal.color(QPalette::HighlightedText));
        painter->drawText(bar, Qt::AlignCenter, text);
        painter->restore();
    }
};

// A tree view whose drags carry the URLs it's given.
class DownloadsView : public QTreeView
{
public:
    using QTreeView::QTreeView;
    std::function<QList<QUrl>()> dragUrls;

protected:
    void startDrag(Qt::DropActions) override
    {
        const QList<QUrl> urls = dragUrls ? dragUrls() : QList<QUrl>();
        if (urls.isEmpty())
            return;
        auto *mime = new QMimeData;
        mime->setUrls(urls);
        auto *drag = new QDrag(this);
        drag->setMimeData(mime);
        drag->exec(Qt::CopyAction);
    }
};

// The label beside the tabs. QTabWidget puts a corner widget at the bottom
// of the tab bar, on its line: as tall as the bar, the text is level with
// the tabs' own.
class CornerLabel : public QLabel
{
public:
    explicit CornerLabel(QTabWidget *tabs)
        : QLabel(tabs)
        , m_bar(tabs->tabBar())
    {
    }
    QSize sizeHint() const override
    {
        const QSize size = QLabel::sizeHint();
        return {size.width(), std::max(size.height(), m_bar->sizeHint().height())};
    }

private:
    QTabBar *m_bar;
};

QString joinDaemonPath(const QString &dir, const QString &name)
{
    if (dir.isEmpty())
        return name;
    const QChar sep = dir.contains(u'\\') ? u'\\' : u'/';
    return dir.endsWith(sep) ? dir + name : dir + sep + name;
}

QTreeView *makeView(QTreeView *view, const QString &name)
{
    view->setUniformRowHeights(true);
    view->setAllColumnsShowFocus(true);
    view->setSelectionMode(QAbstractItemView::ExtendedSelection);
    view->setContextMenuPolicy(Qt::CustomContextMenu);
    view->setAccessibleName(name);
    view->header()->setStretchLastSection(false);
    return view;
}

// What a list shows while it's empty: the text in a frame like the list's,
// so the area keeps its edges. A scroll area gets the frame the style
// gives item views.
QWidget *emptyPage(const QString &text, QWidget *parent)
{
    auto *frame = new QScrollArea(parent);
    frame->setWidgetResizable(true);
    frame->setHorizontalScrollBarPolicy(Qt::ScrollBarAlwaysOff);
    auto *page = new QWidget(frame);
    page->setBackgroundRole(QPalette::Base);
    page->setAutoFillBackground(true);
    frame->setWidget(page);
    auto *layout = new QVBoxLayout(page);
    auto *label = new QLabel(text, page);
    label->setWordWrap(true);
    label->setAlignment(Qt::AlignCenter);
    Ui::makeSecondary(label);
    layout->addStretch();
    layout->addWidget(label);
    layout->addStretch();
    return frame;
}

} // namespace

TransfersPage::TransfersPage(DaemonClient *client, TransfersService *transfers,
                             FriendsService *friends, SharesService *shares, FileActions *files,
                             QWidget *parent)
    : QWidget(parent)
    , m_client(client)
    , m_transfers(transfers)
    , m_shares(shares)
    , m_files(files)
    , m_downloadsModel(new DownloadsModel(transfers, friends, this))
    , m_uploadsModel(new UploadsModel(transfers, friends, this))
    , m_uploadsProxy(new SteadySortProxy(this))
    , m_tabs(new QTabWidget(this))
    , m_summary(new CornerLabel(m_tabs))
    , m_downloadsStack(new QStackedWidget(this))
    , m_downloadsSplit(new QSplitter(Qt::Vertical, this))
    , m_detail(new DownloadDetailPane(transfers, friends, this))
    , m_uploadsStack(new QStackedWidget(this))
    , m_open(new QPushButton(tr("&Open"), this))
    , m_show(new QPushButton(tr("Show in &Folder"), this))
    , m_setupMapping(new QPushButton(tr("Set Up Path &Mapping…"), this))
    , m_resume(new QPushButton(tr("&Resume"), this))
    , m_pause(new QPushButton(tr("&Pause"), this))
    , m_move(new QPushButton(tr("&Move"), this))
    , m_cancel(new QPushButton(tr("&Cancel…"), this))
    , m_clear(new QPushButton(tr("C&lear Finished"), this))
{
    Ui::makeSecondary(m_summary);

    // --- Downloads ----------------------------------------------------------
    m_downloadsModel->setFileIconProvider(&Ui::fileIcon);
    m_downloadsModel->setFolderIcon(Ui::folderIcon());
    auto *downloads = new DownloadsView(this);
    m_downloads = makeView(downloads, tr("Downloads"));
    m_downloads->setModel(m_downloadsModel);
    // A new name for the saved column widths since the name took the spare
    // width from the last column, which the widths saved before would bring back.
    m_downloads->setObjectName(u"downloadsList"_s);
    m_downloadsSplit->setObjectName(u"downloadsSplit"_s);
    m_downloads->setItemDelegateForColumn(DownloadsModel::ProgressColumn, new ProgressDelegate(this));
    m_downloads->setDragEnabled(true);
    m_downloads->setDragDropMode(QAbstractItemView::DragOnly);
    downloads->dragUrls = [this] {
        QList<QUrl> urls;
        for (const Download *d : selection().downloads) {
            if (!d->isCompleted())
                continue;
            if (const auto local = m_files->localPath(d->path); local && QFileInfo::exists(*local))
                urls.append(QUrl::fromLocalFile(*local));
        }
        return urls;
    };
    QHeaderView *h = m_downloads->header();
    h->setSectionResizeMode(DownloadsModel::NameColumn, QHeaderView::Stretch);
    h->resizeSection(DownloadsModel::SizeColumn, 80);
    h->resizeSection(DownloadsModel::ProgressColumn, 110);
    h->resizeSection(DownloadsModel::StatusColumn, 125);
    h->resizeSection(DownloadsModel::SpeedColumn, 85);
    h->resizeSection(DownloadsModel::EtaColumn, 75);
    h->resizeSection(DownloadsModel::FromColumn, 100);
    h->resizeSection(DownloadsModel::FolderColumn, 200);
    LeftEdgeResize::install(h);
    m_downloadsStack->addWidget(m_downloads);
    m_downloadsStack->addWidget(emptyPage(
        tr("Nothing is downloading. Find files in Search or Browse, then choose Download."), this));

    // --- Uploads ------------------------------------------------------------
    m_uploadsModel->setFileIconProvider(&Ui::fileIcon);
    m_uploadsProxy->setSourceModel(m_uploadsModel);
    m_uploadsProxy->setSortRole(UploadsModel::SortRole);
    m_uploadsProxy->setLiveColumns({UploadsModel::SpeedColumn});
    m_uploads = makeView(new QTreeView(this), tr("Uploads"));
    m_uploads->setModel(m_uploadsProxy);
    // A new name for the saved column widths since the name took the spare
    // width from the last column, which the widths saved before would bring back.
    m_uploads->setObjectName(u"uploadsList"_s);
    m_uploads->setRootIsDecorated(false);
    m_uploads->setSortingEnabled(true);
    // Not by speed, which moves the rows all the time.
    m_uploads->sortByColumn(UploadsModel::NameColumn, Qt::AscendingOrder);
    m_uploads->header()->setSectionResizeMode(UploadsModel::NameColumn, QHeaderView::Stretch);
    m_uploads->header()->resizeSection(UploadsModel::SizeColumn, 80);
    m_uploads->header()->resizeSection(UploadsModel::SentColumn, 80);
    m_uploads->header()->resizeSection(UploadsModel::SpeedColumn, 100);
    m_uploads->header()->resizeSection(UploadsModel::ToColumn, 110);
    m_uploads->header()->resizeSection(UploadsModel::ShareColumn, 150);
    LeftEdgeResize::install(m_uploads->header());
    m_uploadsStack->addWidget(m_uploads);
    m_uploadsStack->addWidget(emptyPage(
        tr("Nobody is downloading from you right now. Files your friends download from your "
           "shares appear here."),
        this));

    m_downloadsSplit->addWidget(m_downloadsStack);
    m_downloadsSplit->addWidget(m_detail);
    m_downloadsSplit->setStretchFactor(0, 3);
    m_downloadsSplit->setStretchFactor(1, 1);
    m_downloadsSplit->setChildrenCollapsible(true);
    m_tabs->addTab(m_downloadsSplit, tr("Downloads"));
    m_tabs->addTab(m_uploadsStack, tr("Uploads"));
    m_tabs->setDocumentMode(true);
    // The counts, beside the Downloads and Uploads tabs.
    m_summary->setContentsMargins(0, 0, 4, 0);
    m_tabs->setCornerWidget(m_summary, Qt::TopRightCorner);

    // --- Buttons ------------------------------------------------------------
    m_move->setToolTip(tr("Change where the selected downloads are in the queue"));
    auto *moveMenu = new QMenu(m_move);
    moveMenu->addAction(tr("To the &Top"), this, [this] { moveSelected(u"top"_s); });
    moveMenu->addAction(tr("&Up"), this, [this] { moveSelected(u"up"_s); });
    moveMenu->addAction(tr("&Down"), this, [this] { moveSelected(u"down"_s); });
    moveMenu->addAction(tr("To the &Bottom"), this, [this] { moveSelected(u"bottom"_s); });
    m_move->setMenu(moveMenu);
    m_setupMapping->setToolTip(tr("Tell Relvia where the daemon's download folder is mounted on "
                                  "this computer"));
    m_clear->setToolTip(tr("Remove completed and failed downloads from the list. The files "
                           "stay where they are."));
    connect(m_open, &QPushButton::clicked, this, &TransfersPage::openSelected);
    connect(m_show, &QPushButton::clicked, this, &TransfersPage::showSelected);
    connect(m_setupMapping, &QPushButton::clicked, this, [this] {
        QString path = selectedPath();
        if (path.isEmpty())
            path = m_transfers->settings().dir;
        Q_EMIT m_files->pathMappingRequested(path);
    });
    connect(m_resume, &QPushButton::clicked, this, &TransfersPage::resumeSelected);
    connect(m_pause, &QPushButton::clicked, this, &TransfersPage::pauseSelected);
    connect(m_cancel, &QPushButton::clicked, this, &TransfersPage::cancelSelected);
    connect(m_clear, &QPushButton::clicked, this, &TransfersPage::clearFinished);
    auto *buttons = new QHBoxLayout;
    buttons->addWidget(m_open);
    buttons->addWidget(m_show);
    buttons->addWidget(m_setupMapping);
    buttons->addStretch();
    buttons->addWidget(m_resume);
    buttons->addWidget(m_pause);
    buttons->addWidget(m_move);
    buttons->addWidget(m_cancel);
    buttons->addWidget(m_clear);

    auto *layout = new QVBoxLayout(this);
    layout->addWidget(m_tabs, 1);
    layout->addLayout(buttons);

    // --- Wiring -------------------------------------------------------------
    connect(m_downloadsModel, &QAbstractItemModel::modelAboutToBeReset, this,
            &TransfersPage::saveViewState);
    connect(m_downloadsModel, &QAbstractItemModel::modelReset, this, [this] {
        restoreViewState();
        updateCounts();
        updateActions();
    });
    // Rows change with every event and progress tick, often many at once:
    // look at the selection once they're all in.
    m_actionsLater = new QTimer(this);
    m_actionsLater->setSingleShot(true);
    m_actionsLater->setInterval(0);
    connect(m_actionsLater, &QTimer::timeout, this, &TransfersPage::updateActions);
    connect(m_downloadsModel, &QAbstractItemModel::dataChanged, m_actionsLater,
            qOverload<>(&QTimer::start));
    connect(m_downloads->selectionModel(), &QItemSelectionModel::selectionChanged, this,
            &TransfersPage::updateActions);
    connect(m_downloads->selectionModel(), &QItemSelectionModel::currentChanged, this,
            &TransfersPage::updateActions);
    connect(m_downloads, &QTreeView::activated, this, &TransfersPage::activated);
    connect(m_downloads, &QTreeView::customContextMenuRequested, this,
            &TransfersPage::downloadContextMenu);
    connect(m_uploads, &QTreeView::customContextMenuRequested, this,
            &TransfersPage::uploadContextMenu);
    connect(m_uploadsModel, &QAbstractItemModel::modelReset, this, &TransfersPage::updateCounts);
    connect(m_transfers, &TransfersService::ratesChanged, this, &TransfersPage::updateCounts);
    connect(m_transfers, &TransfersService::downloadChanged, this, &TransfersPage::updateCounts);
    connect(m_transfers, &TransfersService::settingsChanged, this, &TransfersPage::updateActions);
    connect(m_tabs, &QTabWidget::currentChanged, this, &TransfersPage::updateActions);
    connect(m_client, &DaemonClient::pathMappingsChanged, this, &TransfersPage::updateActions);
    connect(m_client, &DaemonClient::stateChanged, this, &TransfersPage::updateActions);
    updateCounts();
    updateActions();
}

void TransfersPage::showDownload(qint64 id)
{
    m_tabs->setCurrentIndex(0);
    const QModelIndex i = m_downloadsModel->indexOfDownload(id);
    if (!i.isValid())
        return;
    if (i.parent().isValid())
        m_downloads->expand(i.parent());
    m_downloads->setCurrentIndex(i);
    m_downloads->scrollTo(i);
}

void TransfersPage::showGroup(qint64 id)
{
    m_tabs->setCurrentIndex(0);
    const QModelIndex i = m_downloadsModel->indexOfGroup(id);
    if (!i.isValid())
        return;
    m_downloads->setCurrentIndex(i);
    m_downloads->scrollTo(i);
}

TransfersPage::Selection TransfersPage::selection() const
{
    Selection s;
    const QModelIndexList rows = m_downloads->selectionModel()->selectedRows();
    QSet<qint64> seen; // a folder download may have thousands of files
    auto addDownload = [&](const Download *d) {
        if (!seen.contains(d->id)) {
            seen.insert(d->id);
            s.downloads.append(d);
        }
    };
    for (const QModelIndex &i : rows) {
        if (const DownloadGroup *g = m_downloadsModel->groupAt(i)) {
            s.groups.append(g->id);
            for (const Download *d : m_downloadsModel->downloadsAt(i))
                addDownload(d);
        }
    }
    for (const QModelIndex &i : rows) {
        const Download *d = m_downloadsModel->downloadAt(i);
        if (!d || (d->groupId != 0 && s.groups.contains(d->groupId)))
            continue;
        s.ids.append(d->id);
        addDownload(d);
    }
    return s;
}

QString TransfersPage::selectedPath(bool *isFolder) const
{
    if (isFolder)
        *isFolder = false;
    const QModelIndex current = m_downloads->currentIndex();
    if (!current.isValid() || !m_downloads->selectionModel()->isRowSelected(current.row(), current.parent()))
        return {};
    if (const Download *d = m_downloadsModel->downloadAt(current))
        return d->isCompleted() ? d->path : QString();
    if (m_downloadsModel->groupAt(current)) {
        const QList<const Download *> members = m_downloadsModel->downloadsAt(current);
        const bool anyDone = std::any_of(members.begin(), members.end(),
                                         [](const Download *d) { return d->isCompleted(); });
        if (!anyDone)
            return {};
        if (isFolder)
            *isFolder = true;
        return downloadGroupRoot(members);
    }
    return {};
}

void TransfersPage::updateActions()
{
    const bool connected = m_client->state() == DaemonClient::State::Connected;
    const bool onDownloads = m_tabs->currentIndex() == 0;
    const Selection s = selection();
    bool canPause = false, canResume = false, unfinished = false;
    for (const Download *d : s.downloads) {
        if (!d->isFinished())
            unfinished = true;
        if (d->isActive() || d->isQueued())
            canPause = true;
        if (d->isPaused() || d->isFailed())
            canResume = true;
    }
    const bool anyFinished = m_transfers->finishedCount() > 0;
    m_resume->setEnabled(connected && canResume);
    m_pause->setEnabled(connected && canPause);
    m_move->setEnabled(connected && unfinished);
    m_cancel->setEnabled(connected && !s.downloads.isEmpty());
    m_cancel->setText(unfinished || s.downloads.isEmpty() ? tr("&Cancel…") : tr("&Remove"));
    m_cancel->setToolTip(unfinished ? tr("Stop the selected downloads and remove them")
                                    : tr("Remove the selected downloads from the list. The files "
                                         "stay where they are."));
    m_clear->setEnabled(connected && anyFinished);

    // The detail pane follows the current download (none for a folder
    // download's row or several selected).
    const QModelIndex current = m_downloads->currentIndex();
    const Download *cur = current.isValid() && s.downloads.size() == 1
                              ? m_downloadsModel->downloadAt(current)
                              : nullptr;
    m_detail->setDownload(cur && connected ? cur->id : 0);

    bool folder = false;
    const QString path = selectedPath(&folder);
    const bool mapped = m_files->isMapped(path);
    m_open->setEnabled(connected && mapped);
    m_show->setEnabled(connected && mapped);
    if (path.isEmpty()) {
        m_open->setToolTip(tr("Open the selected completed download"));
        m_show->setToolTip(tr("Show the selected completed download in your file manager"));
    } else if (!mapped) {
        m_open->setToolTip(m_files->unmappedReason(path));
        m_show->setToolTip(m_files->unmappedReason(path));
    } else {
        const QString local = QDir::toNativeSeparators(*m_files->localPath(path));
        m_open->setToolTip(tr("Open %1").arg(local));
        m_show->setToolTip(tr("Show %1 in your file manager").arg(local));
    }
    // Offer to set up a mapping when the selection (or, with nothing
    // selected, the download folder) isn't covered by one.
    const QString hintPath = path.isEmpty() ? m_transfers->settings().dir : path;
    m_setupMapping->setVisible(connected && m_files->canSetUpMapping(hintPath));

    for (QWidget *w : std::initializer_list<QWidget *>{m_open, m_show, m_resume, m_pause, m_move,
                                                       m_cancel, m_clear})
        w->setVisible(onDownloads);
    if (!onDownloads)
        m_setupMapping->setVisible(false);
}

void TransfersPage::updateCounts()
{
    const int running = m_transfers->runningCount();
    const int uploading = int(std::count_if(m_transfers->uploads().begin(), m_transfers->uploads().end(),
                                            [](const Upload &u) { return u.active; }));
    m_tabs->setTabText(0, running > 0 ? tr("Downloads (%1)").arg(running) : tr("Downloads"));
    m_tabs->setTabText(1, uploading > 0 ? tr("Uploads (%1)").arg(uploading) : tr("Uploads"));
    m_downloadsStack->setCurrentIndex(m_downloadsModel->rowCount() > 0 ? 0 : 1);
    m_uploadsStack->setCurrentIndex(m_uploadsModel->rowCount() > 0 ? 0 : 1);

    QStringList parts;
    if (m_transfers->downloadRate() > 0)
        parts.append(tr("Downloading at %1").arg(TransferFormat::rate(m_transfers->downloadRate())));
    if (m_transfers->uploadRate() > 0)
        parts.append(tr("Uploading at %1").arg(TransferFormat::rate(m_transfers->uploadRate())));
    m_summary->setText(parts.join(u" · "_s));
}

void TransfersPage::saveViewState()
{
    m_savedExpanded.clear();
    for (int r = 0; r < m_downloadsModel->rowCount(); ++r) {
        const QModelIndex i = m_downloadsModel->index(r, 0);
        if (const DownloadGroup *g = m_downloadsModel->groupAt(i); g && m_downloads->isExpanded(i))
            m_savedExpanded.append(g->id);
    }
    const Selection s = selection();
    m_savedIds = s.ids;
    m_savedGroups = s.groups;
    const QModelIndex current = m_downloads->currentIndex();
    const Download *d = m_downloadsModel->downloadAt(current);
    const DownloadGroup *g = m_downloadsModel->groupAt(current);
    m_savedCurrentId = d ? d->id : 0;
    m_savedCurrentGroup = g ? g->id : 0;
}

void TransfersPage::restoreViewState()
{
    for (qint64 id : std::as_const(m_savedExpanded)) {
        const QModelIndex i = m_downloadsModel->indexOfGroup(id);
        if (i.isValid())
            m_downloads->expand(i);
    }
    QItemSelection sel;
    auto add = [&](const QModelIndex &i) {
        if (i.isValid())
            sel.select(i, i.siblingAtColumn(DownloadsModel::ColumnCount - 1));
    };
    for (qint64 id : std::as_const(m_savedGroups))
        add(m_downloadsModel->indexOfGroup(id));
    for (qint64 id : std::as_const(m_savedIds))
        add(m_downloadsModel->indexOfDownload(id));
    const QModelIndex current = m_savedCurrentId ? m_downloadsModel->indexOfDownload(m_savedCurrentId)
                                                 : m_downloadsModel->indexOfGroup(m_savedCurrentGroup);
    if (current.isValid())
        m_downloads->selectionModel()->setCurrentIndex(current, QItemSelectionModel::NoUpdate);
    m_downloads->selectionModel()->select(sel, QItemSelectionModel::ClearAndSelect);
}

void TransfersPage::activated(const QModelIndex &index)
{
    const Download *d = m_downloadsModel->downloadAt(index);
    if (d && d->isCompleted()) {
        if (m_files->isMapped(d->path))
            m_files->open(d->path, this);
        else if (m_files->canSetUpMapping(d->path))
            report(tr("Open"), m_files->unmappedReason(d->path)
                                   + tr(". Set up a path mapping to open downloads here."));
    } else if (d && (d->isPaused() || d->isFailed())) {
        resumeSelected();
    }
}

void TransfersPage::openSelected()
{
    const QString path = selectedPath();
    if (!path.isEmpty())
        m_files->open(path, this);
}

void TransfersPage::showSelected()
{
    bool folder = false;
    const QString path = selectedPath(&folder);
    if (path.isEmpty())
        return;
    if (folder)
        m_files->open(path, this); // the folder itself
    else
        m_files->showInFolder(path, this);
}

void TransfersPage::report(const QString &title, const QString &message)
{
    QMessageBox::warning(this, title, Ui::sentence(message));
}

void TransfersPage::pauseSelected()
{
    const Selection s = selection();
    QList<qint64> ids;
    for (const Download *d : s.downloads) {
        if (d->isActive() || d->isQueued())
            ids.append(d->id);
    }
    if (ids.isEmpty())
        return;
    m_transfers->pause(ids, {}, this, [this](const RpcError *e) {
        if (e)
            report(tr("Pause"), e->message);
    });
}

void TransfersPage::resumeSelected()
{
    const Selection s = selection();
    QList<qint64> ids;
    for (const Download *d : s.downloads) {
        if (d->isPaused() || d->isFailed())
            ids.append(d->id);
    }
    if (ids.isEmpty())
        return;
    m_transfers->resume(ids, {}, this, [this](const RpcError *e) {
        if (e)
            report(tr("Resume"), e->message);
    });
}

void TransfersPage::cancelSelected()
{
    const Selection s = selection();
    if (s.downloads.isEmpty())
        return;
    const qsizetype unfinished = std::count_if(s.downloads.begin(), s.downloads.end(),
                                               [](const Download *d) { return !d->isFinished(); });
    bool keep = false;
    if (unfinished > 0) {
        QMessageBox box(QMessageBox::Question, tr("Cancel Downloads"),
                        unfinished == 1 && s.downloads.size() == 1
                            ? tr("Cancel downloading %1?").arg(s.downloads.first()->name)
                            : unfinished == 1 ? tr("Cancel 1 unfinished download?")
                                              : tr("Cancel %n unfinished downloads?", nullptr, int(unfinished)),
                        QMessageBox::NoButton, this);
        box.setInformativeText(tr("What has been downloaded so far is deleted. Completed files "
                                  "stay where they are."));
        auto *keepBox = new QCheckBox(tr("&Keep the partly downloaded data, so downloading the "
                                         "same file again carries on"),
                                      &box);
        box.setCheckBox(keepBox);
        QPushButton *yes = box.addButton(tr("Cancel &Downloads"), QMessageBox::DestructiveRole);
        box.addButton(tr("&Keep Downloading"), QMessageBox::RejectRole);
        box.setDefaultButton(yes);
        box.exec();
        if (box.clickedButton() != yes)
            return;
        keep = keepBox->isChecked();
    }
    m_transfers->cancel(s.ids, s.groups, keep, this, [this](const RpcError *e) {
        if (e)
            report(tr("Cancel Downloads"), e->message);
    });
}

void TransfersPage::moveSelected(const QString &to)
{
    const Selection s = selection();
    if (s.downloads.isEmpty())
        return;
    m_transfers->move(s.ids, s.groups, to, this, [this](const RpcError *e) {
        if (e)
            report(tr("Move"), e->message);
    });
}

void TransfersPage::clearFinished()
{
    m_transfers->clearFinished(this, [this](const RpcError *e) {
        if (e)
            report(tr("Clear Finished"), e->message);
    });
}

void TransfersPage::downloadContextMenu(const QPoint &pos)
{
    const QModelIndex at = m_downloads->indexAt(pos);
    if (!at.isValid())
        return;
    updateActions();
    QMenu menu(this);
    menu.setToolTipsVisible(true);
    bool folder = false;
    const QString path = selectedPath(&folder);
    if (!path.isEmpty()) {
        QAction *open = menu.addAction(m_open->text(), this, &TransfersPage::openSelected);
        open->setEnabled(m_open->isEnabled());
        open->setToolTip(m_open->toolTip());
        QAction *show = menu.addAction(m_show->text(), this, &TransfersPage::showSelected);
        show->setEnabled(m_show->isEnabled());
        show->setToolTip(m_show->toolTip());
        if (m_files->canSetUpMapping(path)) {
            menu.addAction(m_setupMapping->text(), this,
                           [this, path] { Q_EMIT m_files->pathMappingRequested(path); });
        }
        menu.addAction(tr("Copy &Daemon Path"), this, [this, path] { m_files->copyDaemonPath(path); });
        menu.addSeparator();
    } else if (const Download *d = m_downloadsModel->downloadAt(at)) {
        menu.addAction(tr("Copy &Daemon Path"), this, [this, dir = d->dir] {
            m_files->copyDaemonPath(dir);
        })->setToolTip(tr("The folder it's being saved to"));
        menu.addSeparator();
    }
    if (m_resume->isEnabled())
        menu.addAction(m_resume->text(), this, &TransfersPage::resumeSelected);
    if (m_pause->isEnabled())
        menu.addAction(m_pause->text(), this, &TransfersPage::pauseSelected);
    if (m_move->isEnabled()) {
        QMenu *move = menu.addMenu(m_move->text());
        move->addActions(m_move->menu()->actions());
        // Checked when every unfinished download selected is in order.
        bool allInOrder = true;
        for (const Download *d : selection().downloads) {
            if (!d->isFinished() && !d->sequential)
                allInOrder = false;
        }
        QAction *order = menu.addAction(tr("Download in &Order"), this, [this, allInOrder] {
            const Selection s = selection();
            m_transfers->setSequential(s.ids, s.groups, !allInOrder, this, [this](const RpcError *e) {
                if (e)
                    report(tr("Download in Order"), e->message);
            });
        });
        order->setCheckable(true);
        order->setChecked(allInOrder);
        order->setToolTip(tr("Fetch the file from start to end, so videos and music can be "
                             "played while they download. Usually a little slower."));
    }
    menu.addSeparator();
    QAction *cancel = menu.addAction(m_cancel->text(), this, &TransfersPage::cancelSelected);
    cancel->setEnabled(m_cancel->isEnabled());
    menu.exec(m_downloads->viewport()->mapToGlobal(pos));
}

QString TransfersPage::uploadPath(const QModelIndex &index) const
{
    const Upload *u = m_uploadsModel->uploadAt(m_uploadsProxy->mapToSource(index));
    if (!u)
        return {};
    for (const Share &s : m_shares->shares()) {
        if (s.id == u->shareId) {
            QString rel = u->path;
            if (s.path.contains(u'\\'))
                rel.replace(u'/', u'\\');
            return joinDaemonPath(s.path, rel);
        }
    }
    return {};
}

void TransfersPage::uploadContextMenu(const QPoint &pos)
{
    const QModelIndex at = m_uploads->indexAt(pos);
    const QString path = uploadPath(at);
    if (path.isEmpty())
        return;
    QMenu menu(this);
    menu.setToolTipsVisible(true);
    const bool mapped = m_files->isMapped(path);
    QAction *open = menu.addAction(tr("&Open"), this, [this, path] { m_files->open(path, this); });
    QAction *show = menu.addAction(tr("Show in &Folder"), this,
                                   [this, path] { m_files->showInFolder(path, this); });
    for (QAction *a : {open, show}) {
        a->setEnabled(mapped);
        if (!mapped)
            a->setToolTip(m_files->unmappedReason(path));
    }
    if (m_files->canSetUpMapping(path))
        menu.addAction(tr("Set Up Path &Mapping…"), this,
                       [this, path] { Q_EMIT m_files->pathMappingRequested(path); });
    menu.addAction(tr("Copy &Daemon Path"), this, [this, path] { m_files->copyDaemonPath(path); });
    menu.exec(m_uploads->viewport()->mapToGlobal(pos));
}
