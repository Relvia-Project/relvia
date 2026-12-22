// SPDX-License-Identifier: GPL-3.0-or-later
#include "views/FilterHeader.h"

#include <QContextMenuEvent>
#include <QFrame>
#include <QHBoxLayout>
#include <QHelpEvent>
#include <QKeySequence>
#include <QLineEdit>
#include <QMouseEvent>
#include <QPainter>
#include <QPainterPath>
#include <QScreen>
#include <QStyleOptionHeaderV2>
#include <QToolTip>

#include <algorithm>

using namespace Qt::StringLiterals;

FilterHeader::FilterHeader(int filterColumn, QWidget *parent)
    : QHeaderView(Qt::Horizontal, parent)
    , m_column(filterColumn)
{
    // What QTreeView sets on the header it makes itself, but not on one
    // given to setHeader(): without it the labels are centred.
    setDefaultAlignment(Qt::AlignLeft | Qt::AlignVCenter);
    setSectionsMovable(true);
    setStretchLastSection(true);
    setMouseTracking(true);
}

void FilterHeader::setFilterText(const QString &text)
{
    if (m_edit && m_edit->text() != text)
        m_edit->setText(text); // comes back here through textChanged
    if (text == m_text)
        return;
    m_text = text;
    viewport()->update();
    Q_EMIT filterChanged(text);
}

int FilterHeader::buttonWidth() const
{
    return fontMetrics().height() + 6;
}

QRect FilterHeader::buttonRect() const
{
    if (isSectionHidden(m_column))
        return {};
    const int left = sectionViewportPosition(m_column);
    const int width = sectionSize(m_column);
    // Clear of the divider's grip, which resizes the next column.
    const int grip = style()->pixelMetric(QStyle::PM_HeaderGripMargin, nullptr, this);
    const int w = buttonWidth();
    if (width < w + 2 * grip)
        return {};
    return {left + width - grip - w, 0, w, viewport()->height()};
}

void FilterHeader::paintSection(QPainter *painter, const QRect &rect, int logicalIndex) const
{
    if (logicalIndex != m_column || !rect.isValid()) {
        QHeaderView::paintSection(painter, rect, logicalIndex);
        return;
    }
    // As QHeaderView and QCommonStyle's CE_Header draw a section, but with
    // the label and sort arrow left of the button.
    QStyleOptionHeaderV2 opt;
    initStyleOption(&opt);
    initStyleOptionForIndex(&opt, logicalIndex);
    opt.rect = rect;
    if (!m_text.isEmpty())
        opt.text = tr("%1: “%2”").arg(opt.text, m_text);
    const QPointF oldOrigin = painter->brushOrigin();
    painter->setBrushOrigin(rect.topLeft());
    style()->drawControl(QStyle::CE_HeaderSection, &opt, painter, this);

    const int grip = style()->pixelMetric(QStyle::PM_HeaderGripMargin, nullptr, this);
    QStyleOptionHeaderV2 sub = opt;
    sub.rect = rect.adjusted(0, 0, -(buttonWidth() + grip), 0);
    QStyleOptionHeaderV2 label = sub;
    label.rect = style()->subElementRect(QStyle::SE_HeaderLabel, &sub, this);
    if (label.rect.isValid())
        style()->drawControl(QStyle::CE_HeaderLabel, &label, painter, this);
    if (sub.sortIndicator != QStyleOptionHeader::None) {
        QStyleOptionHeaderV2 arrow = sub;
        arrow.rect = style()->subElementRect(QStyle::SE_HeaderArrow, &sub, this);
        style()->drawPrimitive(QStyle::PE_IndicatorHeaderArrow, &arrow, painter, this);
    }
    painter->setBrushOrigin(oldOrigin);

    // The button: a funnel, highlighted while a filter is set.
    const QRect button = buttonRect();
    if (button.isEmpty())
        return;
    painter->save();
    painter->setRenderHint(QPainter::Antialiasing);
    const QPalette &pal = palette();
    if (m_hover || (m_popup && m_popup->isVisible())) {
        QColor bg = pal.color(QPalette::Text);
        bg.setAlphaF(0.1f);
        painter->setPen(Qt::NoPen);
        painter->setBrush(bg);
        painter->drawRoundedRect(QRectF(button).adjusted(1, 3, -1, -3), 3, 3);
    }
    const QColor color = !m_text.isEmpty() ? pal.color(QPalette::Highlight)
                       : m_hover           ? pal.color(QPalette::Text)
                                           : pal.color(QPalette::PlaceholderText);
    const qreal s = fontMetrics().height() * 0.6; // funnel size
    const QPointF o = QRectF(button).center() - QPointF(s / 2, s / 2);
    QPainterPath funnel;
    funnel.moveTo(o + QPointF(0, 0));
    funnel.lineTo(o + QPointF(s, 0));
    funnel.lineTo(o + QPointF(s * 0.6, s * 0.5));
    funnel.lineTo(o + QPointF(s * 0.6, s));
    funnel.lineTo(o + QPointF(s * 0.4, s * 0.85));
    funnel.lineTo(o + QPointF(s * 0.4, s * 0.5));
    funnel.closeSubpath();
    if (m_text.isEmpty()) {
        painter->setPen(QPen(color, 1.2, Qt::SolidLine, Qt::RoundCap, Qt::RoundJoin));
        painter->setBrush(Qt::NoBrush);
    } else {
        painter->setPen(QPen(color, 1.0, Qt::SolidLine, Qt::RoundCap, Qt::RoundJoin));
        painter->setBrush(color);
    }
    painter->drawPath(funnel);
    painter->restore();
}

void FilterHeader::openFilter()
{
    if (isSectionHidden(m_column))
        return;
    if (!m_popup) {
        m_popup = new QFrame(this, Qt::Popup);
        m_popup->setFrameShape(QFrame::StyledPanel);
        m_edit = new QLineEdit(m_popup);
        m_edit->setClearButtonEnabled(true);
        m_edit->setPlaceholderText(tr("Filter by name"));
        m_edit->setAccessibleName(tr("Filter by name"));
        m_edit->setText(m_text);
        auto *layout = new QHBoxLayout(m_popup);
        layout->setContentsMargins(4, 4, 4, 4);
        layout->addWidget(m_edit);
        connect(m_edit, &QLineEdit::textChanged, this, &FilterHeader::setFilterText);
        // Escape closes it too, as for any popup.
        connect(m_edit, &QLineEdit::returnPressed, m_popup, &QWidget::close);
        m_popup->installEventFilter(this); // repaint the button as it closes
    }
    QRect button = buttonRect();
    if (button.isEmpty()) {
        const int left = sectionViewportPosition(m_column);
        button = {left, 0, sectionSize(m_column), viewport()->height()};
    }
    const int width = std::max(240, m_popup->sizeHint().width());
    m_popup->resize(width, m_popup->sizeHint().height());
    QPoint pos = viewport()->mapToGlobal(QPoint(button.right() + 1 - width, button.bottom() + 1));
    if (const QScreen *screen = this->screen()) {
        const QRect avail = screen->availableGeometry();
        pos.setX(std::clamp(pos.x(), avail.left(), std::max(avail.left(), avail.right() - width)));
    }
    m_popup->move(pos);
    m_popup->show();
    m_edit->setFocus(Qt::PopupFocusReason);
    m_edit->selectAll();
    viewport()->update();
}

void FilterHeader::mousePressEvent(QMouseEvent *event)
{
    const bool onButton = buttonRect().contains(event->position().toPoint());
    if (onButton && event->button() == Qt::LeftButton) {
        m_swallowRelease = true;
        event->accept();
        openFilter();
        return;
    }
    if (onButton && event->button() == Qt::RightButton) {
        // A right-click clears the filter.
        m_swallowRelease = true;
        event->accept();
        setFilterText({});
        return;
    }
    QHeaderView::mousePressEvent(event);
}

void FilterHeader::mouseReleaseEvent(QMouseEvent *event)
{
    if (m_swallowRelease) {
        m_swallowRelease = false;
        event->accept();
        return;
    }
    QHeaderView::mouseReleaseEvent(event);
}

void FilterHeader::mouseMoveEvent(QMouseEvent *event)
{
    setButtonHover(event->buttons() == Qt::NoButton
                   && buttonRect().contains(event->position().toPoint()));
    QHeaderView::mouseMoveEvent(event);
}

void FilterHeader::leaveEvent(QEvent *event)
{
    setButtonHover(false);
    QHeaderView::leaveEvent(event);
}

void FilterHeader::setButtonHover(bool hover)
{
    if (hover == m_hover)
        return;
    m_hover = hover;
    viewport()->update(buttonRect());
}

bool FilterHeader::viewportEvent(QEvent *event)
{
    if (event->type() == QEvent::ToolTip) {
        const auto *help = static_cast<QHelpEvent *>(event);
        if (buttonRect().contains(help->pos())) {
            QString tip = m_text.isEmpty() ? tr("Filter by name") : tr("Filtered by “%1”").arg(m_text);
            if (!m_shortcut.isEmpty())
                tip += u" ("_s + m_shortcut.toString(QKeySequence::NativeText) + u')';
            if (!m_text.isEmpty())
                tip += u'\n' + tr("Right-click to clear");
            QToolTip::showText(help->globalPos(), tip, viewport(), buttonRect());
            return true;
        }
    } else if (event->type() == QEvent::ContextMenu) {
        // The right-click cleared the filter: no menu as well.
        if (buttonRect().contains(static_cast<QContextMenuEvent *>(event)->pos())) {
            event->accept();
            return true;
        }
    } else if (event->type() == QEvent::Leave) {
        setButtonHover(false);
    }
    return QHeaderView::viewportEvent(event);
}

bool FilterHeader::eventFilter(QObject *watched, QEvent *event)
{
    if (watched == m_popup && event->type() == QEvent::Hide)
        viewport()->update();
    return QHeaderView::eventFilter(watched, event);
}
