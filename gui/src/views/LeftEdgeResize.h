// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include <QObject>

class QHeaderView;

// In a list whose name column stretches (QHeaderView::Stretch), makes the
// dividers to the right of that column resize the column on their right,
// taking the width from the stretched one. Qt always resizes the column on
// a divider's left, which there means dragging a column's right edge (the
// one further from the name) to resize it. Double-clicking such a divider
// fits the column on its right to its contents.
class LeftEdgeResize : public QObject
{
    Q_OBJECT

public:
    static void install(QHeaderView *header);

    bool eventFilter(QObject *watched, QEvent *event) override;

private:
    explicit LeftEdgeResize(QHeaderView *header);
    // The column a divider at x resizes, if it's one this handles; else -1.
    int columnAt(int x) const;
    int stretchedColumn() const;

    QHeaderView *m_header;
    int m_column = -1; // being resized
    int m_startX = 0;
    int m_startWidth = 0;
    int m_maxWidth = 0;
};
