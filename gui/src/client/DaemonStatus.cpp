// SPDX-License-Identifier: GPL-3.0-or-later
#include "client/DaemonStatus.h"

#include <QJsonArray>

using namespace Qt::StringLiterals;

DaemonStatus DaemonStatus::fromJson(const QJsonObject &o)
{
    DaemonStatus s;
    s.version = o.value(u"version"_s).toString();
    s.apiVersion = o.value(u"apiVersion"_s).toInt();
    for (const QJsonValue &f : o.value(u"features"_s).toArray())
        s.features.append(f.toString());
    s.os = o.value(u"os"_s).toString();
    s.arch = o.value(u"arch"_s).toString();
    s.hostname = o.value(u"hostname"_s).toString();
    s.pid = o.value(u"pid"_s).toInteger();
    s.startedAt = QDateTime::fromString(o.value(u"startedAt"_s).toString(), Qt::ISODate);
    s.uptimeSeconds = o.value(u"uptimeSeconds"_s).toInteger();
    s.dataDir = o.value(u"dataDir"_s).toString();
    s.logDir = o.value(u"logDir"_s).toString();
    s.setupDone = o.value(u"setupDone"_s).toBool(true);
    s.pathSeparator = o.value(u"pathSeparator"_s).toString();
    s.service = o.value(u"service"_s).toBool(false);
    return s;
}
