// SPDX-License-Identifier: GPL-3.0-or-later
#include "views/AppStyle.h"

#include <QAbstractItemView>
#include <QAbstractSpinBox>
#include <QApplication>
#include <QComboBox>
#include <QPainter>
#include <QPainterPath>
#include <QStyleFactory>
#include <QStyleOptionButton>
#include <QStyleOptionComboBox>
#include <QStyleOptionMenuItem>
#include <QStyleOptionSpinBox>
#include <QStyleOptionTab>
#include <QStyleOptionTabBarBase>
#include <QStyleOptionToolButton>
#include <QTabBar>

using namespace Qt::StringLiterals;

namespace {

bool isNorth(QTabBar::Shape shape)
{
    return shape == QTabBar::RoundedNorth || shape == QTabBar::TriangularNorth;
}

// The tab bar's lines: the text colour, faint, so they suit light and dark
// palettes alike.
QColor lineColor(const QPalette &palette)
{
    QColor c = palette.color(QPalette::WindowText);
    c.setAlphaF(0.28);
    return c;
}

} // namespace

AppStyle::AppStyle(QStyle *base)
    : QProxyStyle(base)
{
    m_windows11 = baseStyle()->name().compare("windows11"_L1, Qt::CaseInsensitive) == 0;
}

void AppStyle::drawFocusBorder(QPainter *painter, const QStyleOption *option)
{
    // The frame Windows 11 draws: 1.5 px in, 4 px corners.
    painter->save();
    painter->setRenderHint(QPainter::Antialiasing);
    painter->setPen(QPen(option->palette.color(QPalette::Accent), 1));
    painter->setBrush(Qt::NoBrush);
    painter->drawRoundedRect(QRectF(option->rect).adjusted(1.5, 1.5, -1.5, -1.5), 4, 4);
    painter->restore();
}

void AppStyle::drawComplexControl(ComplexControl control, const QStyleOptionComplex *option,
                                  QPainter *painter, const QWidget *widget) const
{
    if (m_windows11 && control == CC_SpinBox) {
        if (const auto *sb = qstyleoption_cast<const QStyleOptionSpinBox *>(option)) {
            // Without "frame" the style skips only the line under it.
            QStyleOptionSpinBox copy = *sb;
            copy.frame = false;
            // ...but the buttons where the widget expects them (subControlRect).
            m_framedSpinBox = sb->frame;
            QProxyStyle::drawComplexControl(control, &copy, painter, widget);
            m_framedSpinBox = false;
            if (sb->frame && (sb->state & State_HasFocus))
                drawFocusBorder(painter, sb);
            return;
        }
    }
    if (m_windows11 && control == CC_ComboBox) {
        if (const auto *cb = qstyleoption_cast<const QStyleOptionComboBox *>(option)) {
            // Editable ones get the line; it's the only thing that changes.
            QStyleOptionComboBox copy = *cb;
            copy.editable = false;
            QProxyStyle::drawComplexControl(control, &copy, painter, widget);
            if (cb->state & State_HasFocus)
                drawFocusBorder(painter, cb);
            return;
        }
    }
    QProxyStyle::drawComplexControl(control, option, painter, widget);
}

QRect AppStyle::subControlRect(ComplexControl control, const QStyleOptionComplex *option,
                               SubControl subControl, const QWidget *widget) const
{
    if (control == CC_SpinBox && m_framedSpinBox) {
        // The frameless copy drawComplexControl draws: lay it out as framed.
        if (const auto *sb = qstyleoption_cast<const QStyleOptionSpinBox *>(option)) {
            QStyleOptionSpinBox framed = *sb;
            framed.frame = true;
            m_framedSpinBox = false;
            const QRect rect = subControlRect(control, &framed, subControl, widget);
            m_framedSpinBox = true;
            return rect;
        }
    }
    QRect rect = QProxyStyle::subControlRect(control, option, subControl, widget);
    if (control == CC_SpinBox) {
        const auto *sb = qstyleoption_cast<const QStyleOptionSpinBox *>(option);
        if (!sb || sb->buttonSymbols == QAbstractSpinBox::NoButtons)
            return rect;
        // The buttons move in; the text field gives up the room.
        if (subControl == SC_SpinBoxUp || subControl == SC_SpinBoxDown)
            rect.translate(-ArrowPadding, 0);
        else if (subControl == SC_SpinBoxEditField)
            rect.setRight(rect.right() - ArrowPadding);
    } else if (control == CC_ComboBox) {
        if (subControl == SC_ComboBoxArrow)
            rect.translate(-ArrowPadding, 0);
        else if (subControl == SC_ComboBoxEditField)
            rect.setRight(rect.right() - ArrowPadding);
    }
    return rect;
}

void AppStyle::polish(QWidget *widget)
{
    QProxyStyle::polish(widget);
    if (m_windows11 && qobject_cast<QAbstractSpinBox *>(widget))
        widget->installEventFilter(this);
}

void AppStyle::unpolish(QWidget *widget)
{
    if (qobject_cast<QAbstractSpinBox *>(widget))
        widget->removeEventFilter(this);
    QProxyStyle::unpolish(widget);
}

bool AppStyle::eventFilter(QObject *watched, QEvent *event)
{
    // The Windows 11 style picks the highlighted part of a spin box (a
    // button, or the whole box over the text) from where the cursor is
    // when it paints, but the spin box repaints only the button the cursor
    // left or entered. Repaint all of it as the cursor moves.
    switch (event->type()) {
    case QEvent::HoverEnter:
    case QEvent::HoverLeave:
    case QEvent::HoverMove:
        if (auto *w = qobject_cast<QWidget *>(watched))
            w->update();
        break;
    default:
        break;
    }
    return QProxyStyle::eventFilter(watched, event);
}

void AppStyle::install()
{
    // A copy of the current style rather than the current style itself,
    // which QApplication::setStyle deletes.
    QStyle *base = QStyleFactory::create(QApplication::style()->name());
    QApplication::setStyle(new AppStyle(base));
}

QSize AppStyle::sizeFromContents(ContentsType type, const QStyleOption *option,
                                 const QSize &contents, const QWidget *widget) const
{
    QSize size = QProxyStyle::sizeFromContents(type, option, contents, widget);
    if (!option)
        return size;
    const int minHeight = option->fontMetrics.height() + 2 * VerticalPadding;
    switch (type) {
    case CT_PushButton: {
        const auto *button = qstyleoption_cast<const QStyleOptionButton *>(option);
        if (!button || (button->features & QStyleOptionButton::Flat) || button->text.isEmpty())
            break;
        size = size.expandedTo(QSize(contents.width() + 2 * HorizontalPadding, minHeight));
        break;
    }
    case CT_ToolButton: {
        // Only stand-alone text buttons (Move), not toolbar ones.
        const auto *button = qstyleoption_cast<const QStyleOptionToolButton *>(option);
        if (!button || (button->state & State_AutoRaise)
            || button->toolButtonStyle != Qt::ToolButtonTextOnly || button->text.isEmpty())
            break;
        int width = contents.width() + 2 * HorizontalPadding;
        // An instant popup's arrow is drawn inside the button.
        if ((button->features & QStyleOptionToolButton::HasMenu)
            && !(button->features & QStyleOptionToolButton::MenuButtonPopup))
            width += proxy()->pixelMetric(PM_MenuButtonIndicator, option, widget);
        size = size.expandedTo(QSize(width, minHeight));
        break;
    }
    case CT_TabBarTab: {
        const auto *tab = qstyleoption_cast<const QStyleOptionTab *>(option);
        if (!tab || !isNorth(tab->shape))
            break;
        // Width comes from PM_TabBarTabHSpace, which also moves an icon in.
        size.setHeight(std::max(size.height(), minHeight + 2));
        break;
    }
    case CT_ItemViewItem:
        size.rheight() += 2 * RowPadding;
        break;
    case CT_MenuItem: {
        // Taller entries in popup menus; separators stay as they are, and
        // icons keep their size, centred in the extra room.
        const auto *item = qstyleoption_cast<const QStyleOptionMenuItem *>(option);
        if (item && item->menuItemType != QStyleOptionMenuItem::Separator)
            size.rheight() += 2 * MenuItemPadding;
        break;
    }
    case CT_SpinBox:
    case CT_ComboBox: {
        // Room for the arrows' padding (subControlRect).
        const auto *sb = qstyleoption_cast<const QStyleOptionSpinBox *>(option);
        if (type == CT_ComboBox || (sb && sb->buttonSymbols != QAbstractSpinBox::NoButtons))
            size.rwidth() += ArrowPadding;
    }
        [[fallthrough]];
    case CT_LineEdit:
        // Not editors inside item views, which fit their row.
        if (widget && qobject_cast<const QAbstractItemView *>(widget->parentWidget()
                                                                  ? widget->parentWidget()->parentWidget()
                                                                  : nullptr))
            break;
        size.setHeight(std::max(size.height(), minHeight));
        break;
    default:
        break;
    }
    return size;
}

int AppStyle::pixelMetric(PixelMetric metric, const QStyleOption *option, const QWidget *widget) const
{
    if (metric == PM_HeaderDefaultSectionSizeVertical) {
        // A table's rows, as tall as the padded items of other views.
        const int base = QProxyStyle::pixelMetric(metric, option, widget);
        const QFontMetrics fm = widget ? widget->fontMetrics() : QFontMetrics(QApplication::font());
        return std::max(base, fm.height() + 2 * (RowPadding + 2));
    }
    const auto *tab = qstyleoption_cast<const QStyleOptionTab *>(option);
    if (tab && isNorth(tab->shape)) {
        switch (metric) {
        case PM_TabBarBaseOverlap: // the line under the bar is the tabs' last pixel row
            return 1;
        case PM_TabBarTabHSpace: // both sides together
            return std::max(QProxyStyle::pixelMetric(metric, option, widget), 2 * TabPadding);
        case PM_TabBarTabShiftVertical: // the current tab's text stays level with the others
        case PM_TabBarTabShiftHorizontal:
            return 0;
        default:
            break;
        }
    }
    return QProxyStyle::pixelMetric(metric, option, widget);
}

void AppStyle::drawPrimitive(PrimitiveElement element, const QStyleOption *option, QPainter *painter,
                             const QWidget *widget) const
{
    if (m_windows11 && element == PE_FrameLineEdit
        && !(widget && qobject_cast<const QComboBox *>(widget->parentWidget()))) {
        // The style's frame without its last two pixel rows: the line is
        // in the last, the frame's own edge 1.5 px up, and two rows also
        // hold at fractional scales. Then the accent border if focused.
        painter->save();
        const QRect r = option->rect;
        painter->setClipRect(QRect(r.left(), r.top(), r.width(), r.height() - 2), Qt::IntersectClip);
        QProxyStyle::drawPrimitive(element, option, painter, widget);
        painter->restore();
        if (option->state & State_HasFocus)
            drawFocusBorder(painter, option);
        return;
    }
    if (element == PE_FrameTabBarBase) {
        const auto *base = qstyleoption_cast<const QStyleOptionTabBarBase *>(option);
        if (base && isNorth(base->shape)) {
            // A line along the bottom, across the whole width it's given.
            const QRect r = base->rect;
            painter->fillRect(QRect(r.left(), r.bottom(), r.width(), 1), lineColor(base->palette));
            return;
        }
    }
    QProxyStyle::drawPrimitive(element, option, painter, widget);
}

void AppStyle::drawControl(ControlElement element, const QStyleOption *option, QPainter *painter,
                           const QWidget *widget) const
{
    if (element == CE_TabBarTabShape) {
        const auto *tab = qstyleoption_cast<const QStyleOptionTab *>(option);
        if (tab && isNorth(tab->shape)) {
            const bool selected = tab->state & State_Selected;
            const bool hover = (tab->state & State_MouseOver) && (tab->state & State_Enabled);
            if (!selected && !hover)
                return; // just the label, over the line
            painter->save();
            painter->setRenderHint(QPainter::Antialiasing);
            // Rounded at the top, square at the bottom, which reaches the
            // line under the bar.
            const QRectF r = QRectF(tab->rect).adjusted(0.5, 0.5, -0.5, 0.5);
            const qreal radius = 5;
            QPainterPath outline;
            outline.moveTo(r.left(), r.bottom() + 0.5);
            outline.lineTo(r.left(), r.top() + radius);
            outline.arcTo(QRectF(r.left(), r.top(), 2 * radius, 2 * radius), 180, -90);
            outline.lineTo(r.right() - radius, r.top());
            outline.arcTo(QRectF(r.right() - 2 * radius, r.top(), 2 * radius, 2 * radius), 90, -90);
            outline.lineTo(r.right(), r.bottom() + 0.5);
            if (selected) {
                // The page's background, covering the line beneath it.
                painter->fillPath(outline, tab->palette.color(QPalette::Window));
                painter->setPen(QPen(lineColor(tab->palette), 1));
                painter->setBrush(Qt::NoBrush);
                painter->drawPath(outline);
            } else {
                QColor hoverColor = tab->palette.color(QPalette::WindowText);
                hoverColor.setAlphaF(0.07);
                QPainterPath fill = outline;
                fill.closeSubpath();
                painter->fillPath(fill, hoverColor);
            }
            painter->restore();
            return;
        }
    }
    QProxyStyle::drawControl(element, option, painter, widget);
}
