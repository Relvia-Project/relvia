// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include <QProxyStyle>

// The platform style with roomier controls. Some styles (Windows 11 under
// Qt 6.8) leave only a few pixels around a button's text and make buttons
// and fields about 21 pixels tall, where current Windows apps use 32. This
// keeps at least HorizontalPadding on each side of a button's text, and
// makes buttons, text fields, spin boxes and drop-down lists at least
// VerticalPadding above and below the text. Controls that already have
// the room are left alone. Spin box and drop-down arrows sit ArrowPadding
// further in from the right edge, and those controls are that much wider.
// Items in lists, trees and tables get RowPadding above and below, and
// entries in popup menus MenuItemPadding.
//
// Tabs along the top get the same room and one look in every style: a line
// under the whole tab bar, and the current tab outlined on top and at the
// sides, open at the bottom so it joins its page.
//
// Under the Windows 11 style, text fields, spin boxes and drop-down lists
// lose the line that style draws under them (grey, or the accent colour
// while focused); instead their whole border takes the accent colour while
// they have the focus.
class AppStyle : public QProxyStyle
{
    Q_OBJECT

public:
    // Wraps base (owned); nullptr wraps the application's current style.
    explicit AppStyle(QStyle *base = nullptr);

    // Installs an AppStyle over the application's current style.
    static void install();

    // Makes the secondary text colour (PlaceholderText) strong enough to
    // read. macOS's is meant for hints in empty text fields only, at about a
    // quarter of the text's strength; Qt's own on other systems is at half.
    static void strengthenSecondaryText(QPalette &palette);

    QSize sizeFromContents(ContentsType type, const QStyleOption *option, const QSize &contents,
                           const QWidget *widget) const override;
    int pixelMetric(PixelMetric metric, const QStyleOption *option = nullptr,
                    const QWidget *widget = nullptr) const override;
    void drawPrimitive(PrimitiveElement element, const QStyleOption *option, QPainter *painter,
                       const QWidget *widget = nullptr) const override;
    void drawControl(ControlElement element, const QStyleOption *option, QPainter *painter,
                     const QWidget *widget = nullptr) const override;
    void drawComplexControl(ComplexControl control, const QStyleOptionComplex *option,
                            QPainter *painter, const QWidget *widget = nullptr) const override;
    QRect subControlRect(ComplexControl control, const QStyleOptionComplex *option,
                         SubControl subControl, const QWidget *widget = nullptr) const override;
    void polish(QWidget *widget) override;
    void polish(QPalette &palette) override;
    void unpolish(QWidget *widget) override;
    using QProxyStyle::polish;
    using QProxyStyle::unpolish;

protected:
    bool eventFilter(QObject *watched, QEvent *event) override;

public:

    static constexpr int HorizontalPadding = 12; // each side, device-independent pixels
    static constexpr int VerticalPadding = 8;    // above and below the text
    static constexpr int TabPadding = 16;        // each side of a tab's text
    static constexpr int ArrowPadding = 6;       // right of spin box and drop-down arrows
    static constexpr int RowPadding = 2;         // above and below each item in a list, tree or table
    static constexpr int MenuItemPadding = 2;    // above and below each entry in a popup menu

private:
    // Draws the accent border of a focused field, as Windows 11 rounds it.
    static void drawFocusBorder(QPainter *painter, const QStyleOption *option);

    bool m_windows11 = false; // wrapping Qt's Windows 11 style
    // Set while drawing a framed spin box without its frame, so its
    // buttons are laid out as the widget lays them out.
    mutable bool m_framedSpinBox = false;
};
