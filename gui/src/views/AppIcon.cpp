// SPDX-License-Identifier: GPL-3.0-or-later
#include "views/AppIcon.h"

#include <QPainter>
#include <QPixmap>

namespace AppIcon {

namespace {

// The logo's geometry, in the coordinates of packaging/icons/relvia.svg.
// Keep the two in step.
struct Node {
    qreal x, y, r;
    QRgb fill;
    qreal stroke;
};
constexpr Node nodes[] = {
    {110.06633, 34.087902, 20.036245, 0xff87ded3, 1.17991},
    {46.184334, 71.816071, 20.116865, 0xff72cadc, 1.18279},
    {174.47989, 65.518448, 16.892109, 0xff75cbd9, 0.993188},
    {107.26235, 101.35176, 18.665724, 0xff76b8eb, 1.0},
    {105.59017, 174.21002, 20.036245, 0xff8ad5f7, 1.17805},
    {163.47304, 138.75583, 16.569633, 0xff77b2ed, 0.974227},
    {38.533848, 144.83557, 20.036245, 0xff74c0e8, 1.17805},
};
struct Link {
    qreal x1, y1, x2, y2;
};
constexpr Link links[] = {
    {109.23351, 54.104721, 108.19435, 82.563311},
    {158.34307, 71.402761, 122.96026, 90.509561},
    {127.87685, 43.342238, 159.00462, 58.176231},
    {123.44836, 111.22027, 149.69869, 129.07748},
    {87.516342, 165.21689, 57.333449, 151.63273},
    {45.535475, 92.098641, 41.75527, 125.35405},
    {90.53302, 109.61189, 55.553304, 134.12015},
    {89.606886, 94.062171, 64.140199, 81.163271},
    {107.30012, 120.09845, 106.22065, 154.16006},
};
constexpr QRgb outline = 0xff20746a;
constexpr qreal linkWidth = 2;
// The square that holds the drawing, with a little room for the outlines:
// the SVG's view box.
constexpr qreal cropX = 11.95, cropY = 11.15, cropSize = 186;

QColor shade(QRgb rgb, bool dimmed)
{
    if (!dimmed)
        return QColor::fromRgba(rgb);
    const int g = qGray(rgb);
    return QColor(g, g, g);
}

} // namespace

void paint(QPainter *p, const QRectF &rect, bool dimmed)
{
    p->save();
    p->setRenderHint(QPainter::Antialiasing);
    const qreal s = qMin(rect.width(), rect.height());
    const qreal k = s / cropSize;
    p->translate(rect.center().x() - s / 2, rect.center().y() - s / 2);
    p->scale(k, k);
    p->translate(-cropX, -cropY);

    // Strokes are at least about a pixel wide, so the links and outlines
    // don't vanish in small icons.
    const auto atLeast = [k](qreal width, qreal pixels) { return qMax(width, pixels / k); };

    p->setPen(QPen(shade(outline, dimmed), atLeast(linkWidth, 1.0), Qt::SolidLine, Qt::RoundCap));
    for (const Link &l : links)
        p->drawLine(QPointF(l.x1, l.y1), QPointF(l.x2, l.y2));

    for (const Node &n : nodes) {
        p->setPen(QPen(shade(outline, dimmed), atLeast(n.stroke, 0.8)));
        p->setBrush(shade(n.fill, dimmed));
        p->drawEllipse(QPointF(n.x, n.y), n.r, n.r);
    }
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
