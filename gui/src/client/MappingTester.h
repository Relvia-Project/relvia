// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include "client/PathMapping.h"

#include <QObject>

#include <functional>

class DaemonClient;

// Checks a path mapping: lists the daemon folder through fs.listDirectory,
// lists the local folder, and compares them. done gets the result and a
// sentence explaining it.
void testPathMapping(DaemonClient *client, const PathMapping &mapping, QObject *context,
                     std::function<void(MappingCheck, const QString &detail)> done);

// Short label for a result ("OK", "Partial", …).
QString mappingCheckLabel(MappingCheck check);
