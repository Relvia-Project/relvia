// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include <QColor>
#include <QIcon>

namespace StatusIcon {

// Colours for connection states, shared by every status indicator.
QColor online();
QColor pending(); // connecting, waiting
QColor offline();

// A small filled circle.
QIcon dot(const QColor &color, int size = 10);

} // namespace StatusIcon
