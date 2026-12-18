// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include <QString>

namespace Endpoint {

// The local daemon's default control endpoint, as a QLocalSocket server
// name. Must match control.DefaultEndpoint in the daemon (for the
// non-overridden case; daemons started with --home need --endpoint).
QString defaultLocal();

// Lower-cases ASCII, replaces each code point outside [a-z0-9._-] with '_'
// and, if anything was replaced, appends '-' + the first 8 hex digits of
// SHA-256(UTF-8 name). Must match control.sanitizeTag.
QString sanitizeUserTag(const QString &name);

} // namespace Endpoint
