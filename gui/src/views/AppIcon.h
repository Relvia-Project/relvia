// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include <QIcon>

class QPainter;
class QRectF;

namespace AppIcon {

// Paints the Relvia logo (three linked friends on a rounded square) into
// rect. Dimmed: grey, for "not connected".
void paint(QPainter *p, const QRectF &rect, bool dimmed = false);
// The logo at the usual icon sizes.
QIcon icon(bool dimmed = false);

} // namespace AppIcon
