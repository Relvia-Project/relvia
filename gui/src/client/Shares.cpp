// SPDX-License-Identifier: GPL-3.0-or-later
#include "client/Shares.h"

#include <QJsonArray>

using namespace Qt::StringLiterals;

Share Share::fromJson(const QJsonObject &o)
{
    Share s;
    s.id = o.value("id"_L1).toInteger();
    s.path = o.value("path"_L1).toString();
    s.name = o.value("name"_L1).toString();
    s.allFriends = o.value("allFriends"_L1).toBool(true);
    for (const QJsonValue &v : o.value("friends"_L1).toArray())
        s.friends.append(v.toString());
    s.threads = o.value("threads"_L1).toInt();
    s.files = o.value("files"_L1).toInteger();
    s.bytes = o.value("bytes"_L1).toInteger();
    s.error = o.value("error"_L1).toString();
    s.watch = o.value("watch"_L1).toString();
    s.watchEnabled = o.value("watchEnabled"_L1).toBool(true);
    s.rescanMinutes = o.value("rescanMinutes"_L1).toInt();
    s.defaultRescanMinutes = o.value("defaultRescanMinutes"_L1).toInt();
    s.createdAt = QDateTime::fromString(o.value("createdAt"_L1).toString(), Qt::ISODateWithMs);
    return s;
}

IndexStatus IndexStatus::fromJson(const QJsonObject &o)
{
    IndexStatus s;
    s.state = o.value("state"_L1).toString(u"idle"_s);
    s.filesTotal = o.value("filesTotal"_L1).toInteger();
    s.filesDone = o.value("filesDone"_L1).toInteger();
    s.bytesTotal = o.value("bytesTotal"_L1).toInteger();
    s.bytesDone = o.value("bytesDone"_L1).toInteger();
    s.bytesPerSec = o.value("bytesPerSec"_L1).toDouble();
    s.etaSeconds = o.value("etaSeconds"_L1).toInteger(-1);
    s.currentPath = o.value("currentPath"_L1).toString();
    s.errors = o.value("errors"_L1).toInteger();
    s.revision = o.value("revision"_L1).toInteger();
    return s;
}
