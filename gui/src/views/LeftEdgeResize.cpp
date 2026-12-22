// SPDX-License-Identifier: GPL-3.0-or-later
#include "views/LeftEdgeResize.h"

#include <QHeaderView>
#include <QMouseEvent>
#include <QStyle>

#include <algorithm>

void LeftEdgeResize::install(QHeaderView *header)
{
    new LeftEdgeResize(header);
}

LeftEdgeResize::LeftEdgeResize(QHeaderView *header)
    : QObject(header)
    , m_header(header)
{
    // The mouse goes to the viewport; the cursor is the header's, as Qt
    // sets it there.
    header->viewport()->installEventFilter(this);
}

int LeftEdgeResize::stretchedColumn() const
{
    for (int v = 0; v < m_header->count(); ++v) {
        const int logical = m_header->logicalIndex(v);
        if (!m_header->isSectionHidden(logical)
            && m_header->sectionResizeMode(logical) == QHeaderView::Stretch)
            return logical;
    }
    return -1;
}

int LeftEdgeResize::columnAt(int x) const
{
    if (m_header->orientation() != Qt::Horizontal || m_header->isRightToLeft())
        return -1;
    const int stretched = stretchedColumn();
    if (stretched < 0)
        return -1;
    // Which divider x is on, found as Qt does: near the right edge of a
    // section, or near its left edge (the previous visible section's right).
    const int visual = m_header->visualIndexAt(x);
    if (visual < 0)
        return -1;
    const int logical = m_header->logicalIndex(visual);
    const int pos = m_header->sectionViewportPosition(logical);
    const int grip = m_header->style()->pixelMetric(QStyle::PM_HeaderGripMargin, nullptr, m_header);
    int left = -1; // visual index of the section left of the divider
    if (x < pos + grip) {
        for (int v = visual - 1; v >= 0 && left < 0; --v) {
            if (!m_header->isSectionHidden(m_header->logicalIndex(v)))
                left = v;
        }
    } else if (x > pos + m_header->sectionSize(logical) - grip) {
        left = visual;
    }
    if (left < 0 || left < m_header->visualIndex(stretched))
        return -1;
    for (int v = left + 1; v < m_header->count(); ++v) {
        const int right = m_header->logicalIndex(v);
        if (!m_header->isSectionHidden(right))
            return m_header->sectionResizeMode(right) == QHeaderView::Interactive ? right : -1;
    }
    return -1; // the right edge of the last column: Qt's
}

bool LeftEdgeResize::eventFilter(QObject *watched, QEvent *event)
{
    if (watched != m_header->viewport())
        return QObject::eventFilter(watched, event);
    switch (event->type()) {
    case QEvent::MouseButtonPress: {
        const auto *mouse = static_cast<QMouseEvent *>(event);
        const int x = mouse->position().toPoint().x();
        const int column = mouse->button() == Qt::LeftButton ? columnAt(x) : -1;
        if (column < 0)
            break;
        m_column = column;
        m_startX = x;
        m_startWidth = m_header->sectionSize(column);
        // As wide as the stretched column allows, so the list doesn't
        // outgrow its width and scroll while dragging.
        const int stretched = stretchedColumn();
        m_maxWidth = m_startWidth
            + std::max(0, m_header->sectionSize(stretched) - m_header->minimumSectionSize());
        return true;
    }
    case QEvent::MouseMove: {
        const auto *mouse = static_cast<QMouseEvent *>(event);
        const int x = mouse->position().toPoint().x();
        if (m_column >= 0) {
            const int width = std::clamp(m_startWidth + m_startX - x,
                                         m_header->minimumSectionSize(), m_maxWidth);
            m_header->resizeSection(m_column, width);
            return true;
        }
        if (mouse->buttons() == Qt::NoButton && columnAt(x) >= 0) {
            // Qt would take the cursor back, as the stretched column can't
            // be resized.
            m_header->setCursor(Qt::SplitHCursor);
            return true;
        }
        break;
    }
    case QEvent::MouseButtonRelease:
        if (m_column >= 0 && static_cast<QMouseEvent *>(event)->button() == Qt::LeftButton) {
            m_column = -1;
            return true;
        }
        break;
    case QEvent::MouseButtonDblClick: {
        const auto *mouse = static_cast<QMouseEvent *>(event);
        const int column = mouse->button() == Qt::LeftButton
            ? columnAt(mouse->position().toPoint().x())
            : -1;
        if (column < 0)
            break;
        // The view fits the column to its contents.
        Q_EMIT m_header->sectionHandleDoubleClicked(column);
        return true;
    }
    default:
        break;
    }
    return QObject::eventFilter(watched, event);
}
