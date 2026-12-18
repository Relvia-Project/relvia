// SPDX-License-Identifier: GPL-3.0-or-later
#include "views/UiHelpers.h"

#include <QFontDatabase>
#include <QLabel>
#include <QPainter>
#include <QPixmap>

namespace Ui {

void makeHeading(QLabel *label, qreal scale)
{
    QFont f = label->font();
    f.setPointSizeF(f.pointSizeF() * scale);
    f.setWeight(QFont::DemiBold);
    label->setFont(f);
}

void makeSecondary(QLabel *label)
{
    QPalette p = label->palette();
    p.setColor(QPalette::WindowText, p.color(QPalette::PlaceholderText));
    label->setPalette(p);
}

void fixWrappedLabelWidth(QLabel *label, int width)
{
    label->setWordWrap(true);
    label->setFixedWidth(width);
    label->setFixedHeight(label->text().isEmpty() ? 0 : label->heightForWidth(width));
}

QIcon statusDot(const QColor &color, int size)
{
    QIcon icon;
    // Provide 1x and 2x so it stays crisp on high-DPI screens.
    for (int scale : {1, 2}) {
        QPixmap pm(size * scale, size * scale);
        pm.setDevicePixelRatio(scale);
        pm.fill(Qt::transparent);
        QPainter p(&pm);
        p.setRenderHint(QPainter::Antialiasing);
        p.setPen(color.darker(130));
        p.setBrush(color);
        p.drawEllipse(QRectF(0.5, 0.5, size - 1.0, size - 1.0));
        icon.addPixmap(pm);
    }
    return icon;
}

QFont monospaceFont()
{
    QFont font = QFontDatabase::systemFont(QFontDatabase::FixedFont);
#ifdef Q_OS_WIN
    font.setFamilies({QStringLiteral("Cascadia Mono"), QStringLiteral("Consolas"), font.family()});
#endif
    return font;
}

} // namespace Ui
