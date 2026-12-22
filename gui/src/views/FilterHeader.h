// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include <QHeaderView>
#include <QKeySequence>

class QFrame;
class QLineEdit;

// A horizontal header with a filter button at the right end of one column's
// section. Clicking the button (or openFilter()) pops up a line edit below
// it; the rest of the section still sorts when clicked. While a filter is
// set, the button is highlighted and the section shows the filter text.
class FilterHeader : public QHeaderView
{
    Q_OBJECT

public:
    FilterHeader(int filterColumn, QWidget *parent = nullptr);

    QString filterText() const { return m_text; }
    // Sets the filter, emitting filterChanged() if it changes.
    void setFilterText(const QString &text);
    // Pops up the line edit below the button.
    void openFilter();
    // The key that opens the filter, for the button's tooltip.
    void setShortcut(const QKeySequence &key) { m_shortcut = key; }
    // The button's area in viewport coordinates; empty if the column is
    // hidden or too narrow for it.
    QRect buttonRect() const;

Q_SIGNALS:
    void filterChanged(const QString &text);

protected:
    void paintSection(QPainter *painter, const QRect &rect, int logicalIndex) const override;
    void mousePressEvent(QMouseEvent *event) override;
    void mouseReleaseEvent(QMouseEvent *event) override;
    void mouseMoveEvent(QMouseEvent *event) override;
    void leaveEvent(QEvent *event) override;
    bool viewportEvent(QEvent *event) override;
    bool eventFilter(QObject *watched, QEvent *event) override;

private:
    int buttonWidth() const;
    void setButtonHover(bool hover);

    int m_column;
    QString m_text;
    QKeySequence m_shortcut;
    bool m_hover = false;
    bool m_swallowRelease = false;
    QFrame *m_popup = nullptr;
    QLineEdit *m_edit = nullptr;
};
