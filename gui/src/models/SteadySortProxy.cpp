// SPDX-License-Identifier: GPL-3.0-or-later
#include "models/SteadySortProxy.h"

SteadySortProxy::SteadySortProxy(QObject *parent)
    : QSortFilterProxyModel(parent)
{
    setDynamicSortFilter(false);
}

void SteadySortProxy::setLiveColumns(const QList<int> &columns)
{
    m_live = columns;
    resort();
}

void SteadySortProxy::sort(int column, Qt::SortOrder order)
{
    // First, as with dynamic sorting on, the same order again does nothing.
    setDynamicSortFilter(false);
    QSortFilterProxyModel::sort(column, order);
    if (m_live.contains(column))
        setDynamicSortFilter(true);
}

void SteadySortProxy::setSourceModel(QAbstractItemModel *source)
{
    disconnect(m_inserted);
    QSortFilterProxyModel::setSourceModel(source);
    if (!source)
        return;
    // Connected after the base class's own slot, so the rows are there.
    m_inserted = connect(source, &QAbstractItemModel::rowsInserted, this, [this](const QModelIndex &parent) {
        // With dynamic sorting on, they're in their place already.
        if (!parent.isValid() && !dynamicSortFilter())
            resort();
    });
}

void SteadySortProxy::resort()
{
    sort(sortColumn(), sortOrder());
}
