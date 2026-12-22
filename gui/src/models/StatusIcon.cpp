// SPDX-License-Identifier: GPL-3.0-or-later
#include "models/StatusIcon.h"

#include <QGuiApplication>
#include <QHash>
#include <QPainter>
#include <QPalette>
#include <QPixmap>

using namespace Qt::StringLiterals;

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

QColor reachability(const QString &reachClass, const QString &port)
{
    // A public address alone isn't green: a firewall may still block the port.
    if (port == "open"_L1 || port == "mapped"_L1)
        return online();
    if (port == "closed"_L1 || reachClass == "symmetric"_L1 || reachClass == "cgnat"_L1)
        return QColor(0xd0, 0x45, 0x3a);
    return pending();
}

namespace {
// The text colour tinted towards a colour, readable on light and dark themes.
QColor tinted(const QColor &tint)
{
    const QColor text = QGuiApplication::palette().color(QPalette::Text);
    auto mix = [](int a, int b) { return (a * 2 + b * 3) / 5; };
    return QColor(mix(text.red(), tint.red()), mix(text.green(), tint.green()),
                  mix(text.blue(), tint.blue()));
}
} // namespace

QColor friendColor(const QString &friendId)
{
    // FNV-1a over the UTF-8: qHash differs between processes, even with a
    // seed given.
    quint32 h = 2166136261u;
    for (const char c : friendId.toUtf8()) {
        h ^= quint8(c);
        h *= 16777619u;
    }
    return QColor::fromHsv(int(h % 360), 150 + int((h >> 9) % 60), 190 + int((h >> 15) % 40));
}

QColor alreadyHave()
{
    return tinted(online());
}

QColor downloading()
{
    return tinted(QColor(0x2f, 0x80, 0xed)); // blue
}

QIcon dot(const QColor &color, int size)
{
    // Models return dots for every row they paint, so they're drawn once
    // and shared. A palette change gives offline() a new colour, and so a
    // new key; there are only ever a handful.
    static QHash<quint64, QIcon> cache;
    const quint64 key = quint64(color.rgba()) << 32 | quint32(size);
    if (auto it = cache.constFind(key); it != cache.cend())
        return *it;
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
    cache.insert(key, icon);
    return icon;
}

QIcon warning(int size)
{
    QIcon icon;
    for (int scale : {1, 2}) {
        QPixmap pm(size * scale, size * scale);
        pm.setDevicePixelRatio(scale);
        pm.fill(Qt::transparent);
        QPainter p(&pm);
        p.setRenderHint(QPainter::Antialiasing);
        const QColor amber = pending();
        p.setPen(QPen(amber.darker(140), 1.0));
        p.setBrush(amber);
        const qreal s = size;
        p.drawPolygon(QPolygonF{QPointF(s / 2, 0.5), QPointF(s - 0.5, s - 0.5), QPointF(0.5, s - 0.5)});
        p.setPen(QPen(QColor(0x30, 0x20, 0x00), 1.4, Qt::SolidLine, Qt::RoundCap));
        p.drawLine(QPointF(s / 2, s * 0.35), QPointF(s / 2, s * 0.62));
        p.drawPoint(QPointF(s / 2, s * 0.8));
        icon.addPixmap(pm);
    }
    return icon;
}

QIcon newer(int size)
{
    QIcon icon;
    for (int scale : {1, 2}) {
        QPixmap pm(size * scale, size * scale);
        pm.setDevicePixelRatio(scale);
        pm.fill(Qt::transparent);
        QPainter p(&pm);
        p.setRenderHint(QPainter::Antialiasing);
        const QColor blue(0x3a, 0x7b, 0xd5);
        const qreal s = size;
        p.setPen(QPen(blue.darker(130), 1.0));
        p.setBrush(blue);
        p.drawEllipse(QRectF(0.5, 0.5, s - 1, s - 1));
        p.setPen(QPen(Qt::white, 1.4, Qt::SolidLine, Qt::RoundCap, Qt::RoundJoin));
        p.drawLine(QPointF(s / 2, s * 0.75), QPointF(s / 2, s * 0.28));
        p.drawPolyline(QPolygonF{QPointF(s * 0.3, s * 0.48), QPointF(s / 2, s * 0.28),
                                 QPointF(s * 0.7, s * 0.48)});
        icon.addPixmap(pm);
    }
    return icon;
}

} // namespace StatusIcon
