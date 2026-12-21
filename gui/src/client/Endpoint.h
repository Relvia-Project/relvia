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

// The Windows service's control pipe as a QLocalSocket server name, or
// empty where there is no service (PLAN.md §2b). Must match winsvc.Endpoint.
QString serviceLocal();

// Whether endpoint names the Windows service's pipe (a bare name or a full
// \\.\pipe\ path, in any case).
bool isServiceLocal(const QString &endpoint);

// The SID Windows gives the service called name, as a string: S-1-5-80
// followed by the SHA-1 of its upper-case UTF-16LE name, read as five
// little-endian 32-bit numbers. Must match winsvc.ServiceSID.
QString serviceSid(const QString &name);

// The service's name in the service manager (winsvc.Name).
inline constexpr char16_t ServiceName[] = u"Relvia";

// Whether the Relvia service is installed on this computer, running or
// not. Always false outside Windows.
bool serviceInstalled();

// Whether Windows lists the current user in the service's group ("Relvia
// Users"). A user added since signing in is listed, but their sign-in
// doesn't carry the group yet. Always false outside Windows.
bool inServiceGroup();

} // namespace Endpoint
