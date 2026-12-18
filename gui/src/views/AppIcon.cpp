// SPDX-License-Identifier: GPL-3.0-or-later
#include "views/AppIcon.h"

#include <QPainter>
#include <QPainterPath>
#include <QPixmap>

namespace AppIcon {

void paint(QPainter *p, const QRectF &rect, bool dimmed)
{
    p->save();
    p->setRenderHint(QPainter::Antialiasing);
    const qreal s = qMin(rect.width(), rect.height());
    const QRectF r(rect.center().x() - s / 2, rect.center().y() - s / 2, s, s);
    // Small sizes get less margin and thicker strokes, so they stay legible.
    const bool tiny = s <= 20;
    const qreal margin = tiny ? 0 : s * 0.04;
    const QRectF bg = r.adjusted(margin, margin, -margin, -margin);

    QLinearGradient grad(bg.topLeft(), bg.bottomRight());
    if (dimmed) {
        grad.setColorAt(0, QColor(0x8a, 0x8f, 0x96));
        grad.setColorAt(1, QColor(0x5d, 0x62, 0x69));
    } else {
        grad.setColorAt(0, QColor(0x3b, 0x8e, 0xea));
        grad.setColorAt(1, QColor(0x1b, 0x5c, 0xb8));
    }
    p->setPen(Qt::NoPen);
    p->setBrush(grad);
    p->drawRoundedRect(bg, bg.width() * 0.22, bg.height() * 0.22);

    // Three friends in a triangle, each linked to the other two.
    const qreal w = bg.width();
    const QPointF c = bg.center() + QPointF(0, w * 0.03);
    const qreal rad = w * 0.29;
    const QPointF top = c + QPointF(0, -rad);
    const QPointF left = c + QPointF(-rad * 0.87, rad * 0.5);
    const QPointF right = c + QPointF(rad * 0.87, rad * 0.5);
    QPen link(QColor(255, 255, 255, 220), tiny ? qMax(1.4, w * 0.09) : w * 0.065, Qt::SolidLine, Qt::RoundCap);
    p->setPen(link);
    p->drawLine(top, left);
    p->drawLine(left, right);
    p->drawLine(right, top);
    p->setPen(Qt::NoPen);
    p->setBrush(Qt::white);
    const qreal dot = tiny ? w * 0.15 : w * 0.12;
    for (const QPointF &pt : {top, left, right})
        p->drawEllipse(pt, dot, dot);
    p->restore();
}

QIcon icon(bool dimmed)
{
    QIcon out;
    for (int size : {16, 20, 24, 32, 48, 64, 128, 256}) {
        QPixmap pm(size, size);
        pm.fill(Qt::transparent);
        QPainter p(&pm);
        paint(&p, QRectF(0, 0, size, size), dimmed);
        p.end();
        out.addPixmap(pm);
    }
    return out;
}

} // namespace AppIcon
