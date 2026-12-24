// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include <QSortFilterProxyModel>

// Sorts like QSortFilterProxyModel, but rows only move when the user sorts
// or a new row arrives. Values that change by themselves (a speed, a
// friend's state) are shown where the row is, so that nothing moves away
// under the mouse.
class SteadySortProxy : public QSortFilterProxyModel
{
    Q_OBJECT

public:
    explicit SteadySortProxy(QObject *parent = nullptr);

    void setSourceModel(QAbstractItemModel *source) override;
    // Sorts by the current values, after something the user did.
    void resort();

private:
    QMetaObject::Connection m_inserted;
};
