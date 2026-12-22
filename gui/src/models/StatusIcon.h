// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include <QColor>
#include <QIcon>

namespace StatusIcon {

// Colours for connection states, shared by every status indicator.
QColor online();
QColor pending(); // connecting, waiting
QColor offline();

// How reachable we are, from net.status: green when friends can reach us,
// amber when only some can or it isn't known, red when hardly anyone can.
QColor reachability(const QString &reachClass, const QString &port);

// Text colour for friends' files we already have: the normal text colour
// tinted green, so it stays readable in light and dark themes.
QColor alreadyHave();
// Text colour for friends' files we're downloading: tinted blue.
QColor downloading();

// The colour of a friend in chunk maps and their legends: a hue spread by
// a hash of the ID, the same in every run of the GUI.
QColor friendColor(const QString &friendId);

// A small filled circle.
QIcon dot(const QColor &color, int size = 10);
// A small amber warning triangle.
QIcon warning(int size = 12);
// A small blue circle with an arrow pointing up: a newer version.
QIcon newer(int size = 12);

} // namespace StatusIcon
