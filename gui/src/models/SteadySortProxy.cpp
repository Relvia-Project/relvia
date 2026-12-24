// SPDX-License-Identifier: GPL-3.0-or-later
#include "models/SteadySortProxy.h"

SteadySortProxy::SteadySortProxy(QObject *parent)
    : QSortFilterProxyModel(parent)
{
    setDynamicSortFilter(false);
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
