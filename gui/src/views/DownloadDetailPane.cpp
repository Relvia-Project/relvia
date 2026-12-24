// SPDX-License-Identifier: GPL-3.0-or-later
#include "views/DownloadDetailPane.h"

#include "client/FriendsService.h"
#include "client/TransfersService.h"
#include "models/StatusIcon.h"
#include "views/LeftEdgeResize.h"
#include "views/UiHelpers.h"

#include <QEvent>
#include <QHash>
#include <QHBoxLayout>
#include <QHeaderView>
#include <QLabel>
#include <QLocale>
#include <QPainter>
#include <QPixmap>
#include <QTimer>
#include <QTreeWidget>
#include <QVBoxLayout>

#include <algorithm>
#include <cmath>

using namespace Qt::StringLiterals;

namespace {

constexpr int refreshMs = 1000;
constexpr int maxCells = 1024;

enum SourceColumn { FriendCol, StateCol, HasCol, SpeedCol, RequestsCol, ReceivedCol, DamagedCol, ColCount };

QIcon swatch(const QColor &c)
{
    QPixmap pm(12, 12);
    pm.fill(Qt::transparent);
    QPainter p(&pm);
    p.setRenderHint(QPainter::Antialiasing);
    p.setPen(c.darker(130));
    p.setBrush(c);
    p.drawRoundedRect(QRectF(0.5, 0.5, 11, 11), 2, 2);
    return QIcon(pm);
}

QString formatSize(qint64 bytes)
{
    return QLocale().formattedDataSize(bytes, 1, QLocale::DataSizeIecFormat);
}

} // namespace

// --- ChunkMap ----------------------------------------------------------------

ChunkMap::ChunkMap(QWidget *parent)
    : QWidget(parent)
{
    setSizePolicy(QSizePolicy::Expanding, QSizePolicy::Fixed);
    setAccessibleName(tr("Chunk map"));
}

QSize ChunkMap::sizeHint() const
{
    return {400, fontMetrics().height() + 6};
}

QSize ChunkMap::minimumSizeHint() const
{
    return {60, fontMetrics().height() + 6};
}

void ChunkMap::setMap(const QByteArray &cells, const QStringList &peers)
{
    m_cells = cells;
    m_peers = peers;
    update();
}

void ChunkMap::clear()
{
    setMap({}, {});
}

void ChunkMap::paintEvent(QPaintEvent *)
{
    QPainter p(this);
    // At fractional scales the widget's edges fall between the screen's
    // pixels, where a line drawn along them can get lost: use the whole
    // pixels inside them.
    const QTransform toDevice = p.deviceTransform();
    const QTransform toLogical = toDevice.inverted();
    const QRectF device = toDevice.mapRect(QRectF(rect()));
    const QRectF outer(QPointF(std::ceil(device.left()), std::ceil(device.top())),
                       QPointF(std::floor(device.right()), std::floor(device.bottom())));
    const qreal line = std::max(1.0, std::floor(devicePixelRatioF()));
    const QRectF insideFrame = outer.adjusted(line, line, -line, -line);
    const QRectF inner = toLogical.mapRect(insideFrame);
    const QPalette &pal = palette();
    // Side by side, not on top of each other: some styles' Base is translucent.
    p.fillRect(inner, pal.color(QPalette::Base));
    for (const QRectF &side : {QRectF(outer.topLeft(), insideFrame.topRight() + QPointF(line, 0)),
                               QRectF(insideFrame.bottomLeft() - QPointF(line, 0), outer.bottomRight()),
                               QRectF(QPointF(outer.left(), insideFrame.top()), insideFrame.bottomLeft()),
                               QRectF(insideFrame.topRight(), QPointF(outer.right(), insideFrame.bottom()))})
        p.fillRect(toLogical.mapRect(side), pal.color(QPalette::Mid));
    const int n = int(m_cells.size());
    if (n > 0) {
        // Mid is too close to Base in some themes; blend from the text colour.
        const QColor text = pal.color(QPalette::Text), base = pal.color(QPalette::Base);
        const QColor done = QColor::fromRgbF(base.redF() + (text.redF() - base.redF()) * 0.45f,
                                             base.greenF() + (text.greenF() - base.greenF()) * 0.45f,
                                             base.blueF() + (text.blueF() - base.blueF()) * 0.45f);
        QColor requested = pal.color(QPalette::Highlight);
        requested.setAlpha(110);
        QList<QColor> peerColors;
        for (const QString &id : m_peers)
            peerColors.append(StatusIcon::friendColor(id));
        for (int i = 0; i < n; ++i) {
            const quint8 c = quint8(m_cells.at(i));
            QColor color;
            if (c == DownloadDetail::Missing)
                continue;
            if (c == DownloadDetail::Requested) {
                color = requested;
            } else if (c == DownloadDetail::Partly) {
                color = done;
                color.setAlpha(120);
            } else if (c == DownloadDetail::Done) {
                color = done;
            } else {
                const int k = c - DownloadDetail::From;
                color = k < peerColors.size() ? peerColors.at(k) : done;
            }
            // Adjacent cells share edges, so there are no hairline gaps.
            const qreal x0 = inner.left() + inner.width() * i / n;
            const qreal x1 = inner.left() + inner.width() * (i + 1) / n;
            p.fillRect(QRectF(x0, inner.top(), x1 - x0, inner.height()), color);
        }
    }
}

// --- DownloadDetailPane -----------------------------------------------------

DownloadDetailPane::DownloadDetailPane(TransfersService *transfers, FriendsService *friends,
                                       QWidget *parent)
    : QWidget(parent)
    , m_transfers(transfers)
    , m_friends(friends)
    , m_title(new QLabel(this))
    , m_summary(new QLabel(this))
    , m_map(new ChunkMap(this))
    , m_sources(new QTreeWidget(this))
    , m_timer(new QTimer(this))
{
    QFont bold = m_title->font();
    bold.setBold(true);
    m_title->setFont(bold);
    m_title->setTextInteractionFlags(Qt::TextSelectableByMouse);
    Ui::makeSecondary(m_summary);
    m_map->setToolTip(tr("Each part of the file, coloured by the friend it came from. Highlighted "
                         "parts are on their way; empty ones are still missing."));

    m_sources->setColumnCount(ColCount);
    m_sources->setHeaderLabels({tr("Friend"), tr("State"), tr("Has"), tr("Speed"), tr("Requests"),
                                tr("Received"), tr("Damaged")});
    m_sources->headerItem()->setToolTip(HasCol, tr("How much of the file the friend has"));
    m_sources->headerItem()->setToolTip(RequestsCol,
                                        tr("Pieces requested from the friend now, of how many "
                                           "it may have outstanding at its speed"));
    m_sources->headerItem()->setToolTip(DamagedCol,
                                        tr("Pieces that arrived damaged. A friend who sends "
                                           "three is no longer used for this file."));
    m_sources->setRootIsDecorated(false);
    m_sources->setUniformRowHeights(true);
    m_sources->setAllColumnsShowFocus(true);
    m_sources->setSelectionMode(QAbstractItemView::NoSelection);
    m_sources->setFocusPolicy(Qt::NoFocus);
    m_sources->setAccessibleName(tr("Sources"));
    QHeaderView *h = m_sources->header();
    h->setStretchLastSection(false);
    h->resizeSection(FriendCol, 180);
    h->setSectionResizeMode(StateCol, QHeaderView::Stretch);
    for (int c : {HasCol, SpeedCol, RequestsCol, ReceivedCol, DamagedCol})
        h->resizeSection(c, 80);
    LeftEdgeResize::install(h);

    auto *titleRow = new QHBoxLayout;
    titleRow->addWidget(m_title);
    titleRow->addStretch();
    titleRow->addWidget(m_summary);
    auto *layout = new QVBoxLayout(this);
    layout->setContentsMargins(0, 4, 0, 0);
    layout->addLayout(titleRow);
    layout->addWidget(m_map);
    layout->addWidget(m_sources, 1);

    m_timer->setInterval(refreshMs);
    connect(m_timer, &QTimer::timeout, this, &DownloadDetailPane::refresh);
    showNothing(tr("Select a download to see which friends it's coming from."));
}

void DownloadDetailPane::setDownload(qint64 id)
{
    if (id == m_id)
        return;
    m_id = id;
    if (id == 0) {
        showNothing(tr("Select a download to see which friends it's coming from."));
        return;
    }
    m_map->clear();
    m_sources->clear();
    refresh();
}

void DownloadDetailPane::showEvent(QShowEvent *event)
{
    QWidget::showEvent(event);
    m_timer->start();
    refresh();
}

void DownloadDetailPane::hideEvent(QHideEvent *event)
{
    QWidget::hideEvent(event);
    m_timer->stop();
}

void DownloadDetailPane::changeEvent(QEvent *event)
{
    QWidget::changeEvent(event);
    if (event->type() == QEvent::PaletteChange) {
        // The rows hold colours of the palette: fill them in again, also for a
        // download that isn't running.
        m_shownId = 0;
        refresh();
    }
}

QString DownloadDetailPane::friendName(const QString &id) const
{
    if (m_friends) {
        if (const Friend *f = m_friends->findFriend(id))
            return f->displayName();
    }
    return id.left(8);
}

void DownloadDetailPane::refresh()
{
    if (m_id == 0 || m_pending || !isVisible())
        return;
    const Download *d = m_transfers->download(m_id);
    if (!d) {
        showNothing(QString());
        return;
    }
    // Running downloads change all the time; others only when their state
    // or progress does.
    if (!d->isActive() && m_shownId == m_id && m_shownState == d->state && m_shownDone == d->doneBytes)
        return;
    // The map is as wide as the pane (and has no width yet while hidden).
    const int cells = qBound(1, width() / 2, maxCells);
    m_pending = true;
    const qint64 id = m_id;
    m_transfers->detail(id, cells, this, [this, id](const DownloadDetail *det, const RpcError *e) {
        m_pending = false;
        if (id != m_id)
            return refresh();
        if (e) {
            showNothing(Ui::sentence(e->message));
            return;
        }
        showDetail(*det);
    });
}

void DownloadDetailPane::showNothing(const QString &message)
{
    m_shownId = 0;
    m_title->setText(message);
    m_summary->clear();
    m_map->clear();
    m_map->hide(); // an empty strip says nothing
    m_sources->clear();
}

void DownloadDetailPane::showDetail(const DownloadDetail &det)
{
    const Download &d = det.download;
    m_shownId = d.id;
    m_shownState = d.state;
    m_shownDone = d.doneBytes;
    m_title->setText(d.name);
    m_map->setMap(det.map, det.peers);
    m_map->show();

    QString summary;
    if (d.isActive()) {
        summary = (d.sources == 1 ? tr("%1 of %2 pieces, from 1 friend")
                                   : tr("%1 of %2 pieces, from %n friends", nullptr, d.sources))
                      .arg(QLocale().toString(d.chunksDone), QLocale().toString(d.chunks));
    } else if (d.isCompleted()) {
        summary = tr("Completed");
    } else {
        summary = tr("%1 of %2 pieces; not downloading now")
                      .arg(QLocale().toString(d.chunksDone), QLocale().toString(d.chunks));
    }
    m_summary->setText(summary);

    // Update rows in place, so the view doesn't flicker or lose its scroll.
    // A friend keeps their row: the daemon lists those who sent most first,
    // which changes all the time.
    QHash<QString, QTreeWidgetItem *> rows;
    for (int i = m_sources->topLevelItemCount() - 1; i >= 0; --i) {
        const QString id = m_sources->topLevelItem(i)->data(FriendCol, Qt::UserRole).toString();
        if (std::any_of(det.sources.begin(), det.sources.end(),
                        [&id](const DownloadSource &s) { return s.friendId == id; }))
            rows.insert(id, m_sources->topLevelItem(i));
        else
            delete m_sources->takeTopLevelItem(i);
    }
    for (const DownloadSource &s : det.sources) {
        QTreeWidgetItem *item = rows.value(s.friendId);
        if (!item) {
            item = new QTreeWidgetItem(m_sources);
            item->setData(FriendCol, Qt::UserRole, s.friendId);
            for (int c : {HasCol, SpeedCol, RequestsCol, ReceivedCol, DamagedCol})
                item->setTextAlignment(c, Qt::AlignRight | Qt::AlignVCenter);
        }
        item->setText(FriendCol, friendName(s.friendId));
        item->setIcon(FriendCol, swatch(StatusIcon::friendColor(s.friendId)));
        QString state;
        if (s.state == "active"_L1)
            state = tr("Sending");
        else if (s.state == "busy"_L1)
            state = tr("Busy, waiting a moment");
        else if (s.state == "idle"_L1)
            state = tr("Has nothing more we need");
        else
            state = tr("Not used");
        if (!s.error.isEmpty())
            state += u": "_s + Ui::sentence(s.error);
        item->setText(StateCol, state);
        item->setToolTip(StateCol, state);
        const qint64 chunks = qMax<qint64>(d.chunks, 1);
        item->setText(HasCol, s.complete ? tr("All") : QLocale().toString(100 * s.available / chunks) + u'%');
        item->setText(SpeedCol, s.bytesPerSec > 0 ? TransferFormat::rate(s.bytesPerSec) : QString());
        item->setText(RequestsCol, s.state == "dropped"_L1 ? QString()
                                                           : tr("%1 of %2").arg(s.inFlight).arg(s.pipeline));
        item->setText(ReceivedCol, formatSize(s.bytes));
        item->setText(DamagedCol, s.strikes > 0 ? QString::number(s.strikes) : QString());
        QVariant fg; // the view's text colour
        if (s.strikes > 0)
            fg = QBrush(QColor(0xc0, 0x39, 0x2b));
        else if (s.state == "dropped"_L1)
            fg = palette().brush(QPalette::PlaceholderText);
        for (int c = 0; c < ColCount; ++c)
            item->setData(c, Qt::ForegroundRole, fg);
    }
}
