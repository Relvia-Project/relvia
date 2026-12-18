// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include <QWidget>

// An empty-state page for sections that aren't implemented yet.
class PlaceholderPage : public QWidget
{
    Q_OBJECT

public:
    PlaceholderPage(const QIcon &icon, const QString &title, const QString &description,
                    QWidget *parent = nullptr);
};
