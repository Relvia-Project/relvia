// SPDX-License-Identifier: GPL-3.0-or-later
#include "client/Transfers.h"

#include <QCoreApplication>
#include <QLocale>

using namespace Qt::StringLiterals;

namespace {

QDateTime time(const QJsonObject &o, QLatin1StringView key)
{
    const QString s = o.value(key).toString();
    return s.isEmpty() ? QDateTime() : QDateTime::fromString(s, Qt::ISODateWithMs);
}

qint64 etaOf(const QJsonObject &o)
{
    return o.value("etaSeconds"_L1).toInteger(-1);
}

} // namespace

Download Download::fromJson(const QJsonObject &o)
{
    Download d;
    d.id = o.value("id"_L1).toInteger();
    d.groupId = o.value("groupId"_L1).toInteger();
    d.name = o.value("name"_L1).toString();
    d.hash = o.value("hash"_L1).toString();
    d.size = o.value("size"_L1).toInteger();
    d.relDir = o.value("relDir"_L1).toString();
    d.dir = o.value("dir"_L1).toString();
    d.path = o.value("path"_L1).toString();
    d.friendId = o.value("friend"_L1).toString();
    d.current = o.value("current"_L1).toString();
    d.state = o.value("state"_L1).toString();
    d.status = o.value("status"_L1).toString();
    d.error = o.value("error"_L1).toString();
    d.doneBytes = o.value("doneBytes"_L1).toInteger();
    d.bytesPerSec = o.value("bytesPerSec"_L1).toDouble();
    d.etaSeconds = etaOf(o);
    d.chunks = o.value("chunks"_L1).toInteger();
    d.chunksDone = o.value("chunksDone"_L1).toInteger();
    d.position = o.value("position"_L1).toInteger();
    d.addedAt = time(o, "addedAt"_L1);
    d.completedAt = time(o, "completedAt"_L1);
    return d;
}

DownloadGroup DownloadGroup::fromJson(const QJsonObject &o)
{
    DownloadGroup g;
    g.id = o.value("id"_L1).toInteger();
    g.name = o.value("name"_L1).toString();
    g.dir = o.value("dir"_L1).toString();
    g.addedAt = time(o, "addedAt"_L1);
    return g;
}

DownloadProgress DownloadProgress::fromJson(const QJsonObject &o)
{
    DownloadProgress p;
    p.id = o.value("id"_L1).toInteger();
    p.status = o.value("status"_L1).toString();
    p.doneBytes = o.value("doneBytes"_L1).toInteger();
    p.chunksDone = o.value("chunksDone"_L1).toInteger();
    p.bytesPerSec = o.value("bytesPerSec"_L1).toDouble();
    p.etaSeconds = etaOf(o);
    return p;
}

DownloadSettings DownloadSettings::fromJson(const QJsonObject &o)
{
    DownloadSettings s;
    s.dir = o.value("dir"_L1).toString();
    s.shareDownloads = o.value("shareDownloads"_L1).toBool();
    s.maxActive = o.value("maxActive"_L1).toInt(3);
    s.shareId = o.value("shareId"_L1).toInteger();
    s.sharePath = o.value("sharePath"_L1).toString();
    s.shareError = o.value("shareError"_L1).toString();
    return s;
}

DownloadFolderAdded DownloadFolderAdded::fromJson(const QJsonObject &o)
{
    DownloadFolderAdded r;
    r.group = DownloadGroup::fromJson(o.value("group"_L1).toObject());
    r.files = o.value("files"_L1).toInt();
    r.bytes = o.value("bytes"_L1).toInteger();
    return r;
}

Upload Upload::fromJson(const QJsonObject &o)
{
    Upload u;
    u.friendId = o.value("friend"_L1).toString();
    u.name = o.value("name"_L1).toString();
    u.hash = o.value("hash"_L1).toString();
    u.size = o.value("size"_L1).toInteger();
    u.shareId = o.value("shareId"_L1).toInteger();
    u.shareName = o.value("shareName"_L1).toString();
    u.path = o.value("path"_L1).toString();
    u.bytes = o.value("bytes"_L1).toInteger();
    u.bytesPerSec = o.value("bytesPerSec"_L1).toDouble();
    u.active = o.value("active"_L1).toBool();
    u.startedAt = time(o, "startedAt"_L1);
    u.lastActiveAt = time(o, "lastActiveAt"_L1);
    return u;
}

QString TransferFormat::rate(double bytesPerSec)
{
    const QString size = QLocale().formattedDataSize(qint64(bytesPerSec), 1,
                                                     QLocale::DataSizeIecFormat);
    return QCoreApplication::translate("TransferFormat", "%1/s").arg(size);
}

QString TransferFormat::eta(qint64 seconds)
{
    if (seconds < 0)
        return {};
    if (seconds < 60)
        return QCoreApplication::translate("TransferFormat", "%n s", nullptr, int(seconds));
    const qint64 minutes = (seconds + 59) / 60;
    if (minutes < 60)
        return QCoreApplication::translate("TransferFormat", "%n min", nullptr, int(minutes));
    const qint64 hours = minutes / 60;
    if (hours < 48)
        return QCoreApplication::translate("TransferFormat", "%1 h %2 min")
            .arg(hours)
            .arg(minutes % 60);
    return QCoreApplication::translate("TransferFormat", "%n days", nullptr, int(hours / 24));
}
