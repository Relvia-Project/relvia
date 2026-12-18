// SPDX-License-Identifier: GPL-3.0-or-later
#include "views/PlaceholderPage.h"

#include "views/UiHelpers.h"

#include <QIcon>
#include <QLabel>
#include <QVBoxLayout>

PlaceholderPage::PlaceholderPage(const QIcon &icon, const QString &title,
                                 const QString &description, QWidget *parent)
    : QWidget(parent)
{
    auto *iconLabel = new QLabel(this);
    iconLabel->setPixmap(icon.pixmap(48, 48));
    iconLabel->setAlignment(Qt::AlignHCenter);

    auto *titleLabel = new QLabel(title, this);
    Ui::makeHeading(titleLabel);
    titleLabel->setAlignment(Qt::AlignHCenter);

    auto *descLabel = new QLabel(description, this);
    descLabel->setWordWrap(true);
    descLabel->setAlignment(Qt::AlignHCenter);
    Ui::makeSecondary(descLabel);
    Ui::fixWrappedLabelWidth(descLabel, 420);

    auto *layout = new QVBoxLayout(this);
    layout->addStretch(2);
    layout->addWidget(iconLabel);
    layout->addSpacing(8);
    layout->addWidget(titleLabel);
    layout->addWidget(descLabel, 0, Qt::AlignHCenter);
    layout->addStretch(3);
}
