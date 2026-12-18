// SPDX-License-Identifier: GPL-3.0-or-later
#include "models/StatusIcon.h"

#include <QGuiApplication>
#include <QPainter>
#include <QPalette>
#include <QPixmap>

namespace StatusIcon {

QColor online()
{
    return QColor(0x2e, 0x9d, 0x4e);
}

QColor pending()
{
    return QColor(0xd3, 0x9b, 0x1f);
}

QColor offline()
{
    return QGuiApplication::palette().color(QPalette::PlaceholderText);
}

QColor alreadyHave()
{
    const QColor text = QGuiApplication::palette().color(QPalette::Text);
    const QColor green = online();
    auto mix = [](int a, int b) { return (a * 2 + b * 3) / 5; };
    return QColor(mix(text.red(), green.red()), mix(text.green(), green.green()),
                  mix(text.blue(), green.blue()));
}

QIcon dot(const QColor &color, int size)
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

} // namespace StatusIcon
