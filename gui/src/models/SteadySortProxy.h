// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include <QSortFilterProxyModel>

// Sorts like QSortFilterProxyModel, but rows only move when the user sorts
// or a new row arrives. Values that change by themselves (a speed, a
// friend's state) are shown where the row is, so that nothing moves away
// under the mouse. The exception is live columns: sorting by a speed is
// asking for the fastest right now, so the rows follow it.
class SteadySortProxy : public QSortFilterProxyModel
{
    Q_OBJECT

public:
    explicit SteadySortProxy(QObject *parent = nullptr);

    // Columns whose changes move the rows while they're sorted by them.
    void setLiveColumns(const QList<int> &columns);

    void sort(int column, Qt::SortOrder order = Qt::AscendingOrder) override;
    void setSourceModel(QAbstractItemModel *source) override;
    // Sorts by the current values, after something the user did.
    void resort();

private:
    QList<int> m_live;
    QMetaObject::Connection m_inserted;
};
