// SPDX-License-Identifier: GPL-3.0-or-later
#include "views/ChoiceButton.h"

#include <QFontMetrics>
#include <QStyleOptionButton>
#include <QStylePainter>

#include <algorithm>

namespace {
constexpr int Margin = 8;
constexpr int IconSize = 22;
constexpr int TextLeft = Margin + IconSize + 8;
constexpr int LineGap = 2; // between the title and the description
constexpr int MinTextWidth = 135; // as QCommandLinkButton
} // namespace

QFont ChoiceButton::titleFont() const
{
    QFont f = font();
    f.setBold(true);
    return f;
}

// As macOS's small text beside its normal one: 11 points to 13.
QFont ChoiceButton::descriptionFont() const
{
    QFont f = font();
    if (f.pointSizeF() > 0)
        f.setPointSizeF(f.pointSizeF() * 11 / 13);
    return f;
}

int ChoiceButton::heightForWidth(int width) const
{
    int text = QFontMetrics(titleFont()).height();
    if (!description().isEmpty()) {
        const QRect room(0, 0, std::max(1, width - TextLeft - Margin), QWIDGETSIZE_MAX);
        text += LineGap
            + QFontMetrics(descriptionFont()).boundingRect(room, Qt::TextWordWrap, description()).height();
    }
    return std::max(text, IconSize) + 2 * Margin;
}

QSize ChoiceButton::sizeHint() const
{
    const int text = QFontMetrics(titleFont()).size(Qt::TextShowMnemonic, this->text()).width();
    const int width = TextLeft + std::max(text, MinTextWidth) + Margin;
    return {width, heightForWidth(width)};
}

QSize ChoiceButton::minimumSizeHint() const
{
    const int width = sizeHint().width();
    return {width, std::max(QFontMetrics(titleFont()).height(), IconSize) + 2 * Margin};
}

void ChoiceButton::paintEvent(QPaintEvent *)
{
    QStylePainter p(this);
    QStyleOptionButton option;
    initStyleOption(&option);
    option.text.clear(); // drawn below
    option.icon = QIcon();
    p.drawControl(QStyle::CE_PushButton, option);

    p.save();
    p.setRenderHint(QPainter::Antialiasing);
    p.translate(Margin, Margin);
    p.setPen(Qt::NoPen);
    const QColor accent = palette().color(QPalette::Accent);
    p.setBrush(isDown() ? accent.darker(120) : accent);
    p.drawEllipse(QRectF(0, 0, IconSize, IconSize));
    p.setPen(QPen(Qt::white, 1.8, Qt::SolidLine, Qt::RoundCap, Qt::RoundJoin));
    p.setBrush(Qt::NoBrush);
    const qreal s = IconSize;
    p.drawLine(QPointF(s * 0.28, s / 2), QPointF(s * 0.72, s / 2));
    p.drawPolyline(QPolygonF{QPointF(s * 0.53, s * 0.31), QPointF(s * 0.72, s / 2),
                             QPointF(s * 0.53, s * 0.69)});
    p.restore();

    const int mnemonic = style()->styleHint(QStyle::SH_UnderlineShortcut, &option, this)
        ? Qt::TextShowMnemonic
        : Qt::TextHideMnemonic;
    QRect r = rect().adjusted(TextLeft, Margin, -Margin, -Margin);
    p.setFont(titleFont());
    p.drawItemText(r, mnemonic, option.palette, isEnabled(), text(), QPalette::ButtonText);
    r.setTop(r.top() + QFontMetrics(titleFont()).height() + LineGap);
    p.setFont(descriptionFont());
    p.drawItemText(r, Qt::TextWordWrap, option.palette, isEnabled(), description(), QPalette::ButtonText);
}
