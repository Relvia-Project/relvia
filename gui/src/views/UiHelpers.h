// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include <QColor>
#include <QFont>
#include <QIcon>

class QLabel;
class QSpinBox;
class QWidget;

namespace Ui {

// Larger, semi-bold version of the widget's font for page headings.
void makeHeading(QLabel *label, qreal scale = 1.4);
// Dimmed text for secondary information.
void makeSecondary(QLabel *label);
// Gives a word-wrapping label a fixed width and the matching height. Box
// layouts don't apply height-for-width to aligned items, so without this
// centred multi-line labels get clipped to one line. Call again after
// changing the text.
void fixWrappedLabelWidth(QLabel *label, int width);
// The system's fixed-width font, preferring the modern ones on Windows
// (Qt's default there is Courier New).
QFont monospaceFont();
// Turns a daemon error message ("friend code is damaged") into a sentence
// for display ("Friend code is damaged.").
QString sentence(const QString &message);
// A name made safe to use in a file name on any OS (empty becomes "Relvia").
QString safeFileName(const QString &name);
// A small filled circle, used as a status indicator.
QIcon statusDot(const QColor &color, int size = 10);
// The platform's icon for a file name's type (the file needn't exist).
QIcon fileIcon(const QString &name);
QIcon folderIcon();
// The platform's file icons are drawn by the system each time they're
// painted, which made resizing a list of results lag: this copies one into
// pixmaps once, at the sizes a list row needs on any scale.
QIcon plainIcon(const QIcon &icon);
// A glyph of the Windows icon font (Segoe Fluent Icons, or Segoe MDL2 Assets
// on Windows 10), drawn in the palette's text colour like Qt's own theme
// icons there; fallback where neither font has it.
QIcon symbolIcon(char32_t glyph, const QIcon &fallback);
// Qt's theme icon, drawn like symbolIcon() where the Windows icon font has
// it: crisper, and a little smaller, than Qt draws it.
QIcon themeIcon(QIcon::ThemeIcon icon);
// A spin box for a speed limit in KiB/s, showing "No limit" at 0. Use
// limitValue/setLimitValue to read and set it in bytes per second.
QSpinBox *limitSpinBox(QWidget *parent);
qint64 limitValue(const QSpinBox *box);
void setLimitValue(QSpinBox *box, qint64 bytesPerSec);

} // namespace Ui
