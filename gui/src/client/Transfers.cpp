// SPDX-License-Identifier: GPL-3.0-or-later
#include "client/Transfers.h"

#include <QCoreApplication>
#include <QJsonArray>
#include <QLocale>

#include <algorithm>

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
    d.sources = o.value("sources"_L1).toInt();
    d.state = o.value("state"_L1).toString();
    d.status = o.value("status"_L1).toString();
    d.error = o.value("error"_L1).toString();
    d.doneBytes = o.value("doneBytes"_L1).toInteger();
    d.bytesPerSec = o.value("bytesPerSec"_L1).toDouble();
    d.etaSeconds = etaOf(o);
    d.chunks = o.value("chunks"_L1).toInteger();
    d.chunksDone = o.value("chunksDone"_L1).toInteger();
    d.position = o.value("position"_L1).toInteger();
    d.sequential = o.value("sequential"_L1).toBool();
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
    p.sources = o.value("sources"_L1).toInt();
    p.current = o.value("current"_L1).toString();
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
    s.uploadLimit = o.value("uploadLimit"_L1).toInteger();
    s.downloadLimit = o.value("downloadLimit"_L1).toInteger();
    s.uploadSlots = o.value("uploadSlots"_L1).toInt(16);
    s.altUploadLimit = o.value("altUploadLimit"_L1).toInteger();
    s.altDownloadLimit = o.value("altDownloadLimit"_L1).toInteger();
    s.schedule = LimitSchedule::fromJson(o.value("schedule"_L1).toObject());
    s.altActive = o.value("altActive"_L1).toBool();
    return s;
}

LimitSchedule LimitSchedule::fromJson(const QJsonObject &o)
{
    LimitSchedule s;
    if (o.isEmpty())
        return s;
    s.enabled = o.value("enabled"_L1).toBool();
    s.from = o.value("from"_L1).toInt();
    s.to = o.value("to"_L1).toInt();
    s.days = 0;
    for (const QJsonValue &d : o.value("days"_L1).toArray()) {
        const int n = d.toInt(-1);
        if (n >= 0 && n < 7)
            s.days |= 1 << n;
    }
    return s;
}

QJsonObject LimitSchedule::toJson() const
{
    QJsonArray d;
    for (int n = 0; n < 7; ++n) {
        if (days & (1 << n))
            d.append(n);
    }
    return {{u"enabled"_s, enabled}, {u"from"_s, from}, {u"to"_s, to}, {u"days"_s, d}};
}

QJsonObject DownloadSettingsChange::toJson() const
{
    QJsonObject p;
    if (dir)
        p.insert(u"dir"_s, *dir);
    if (shareDownloads)
        p.insert(u"shareDownloads"_s, *shareDownloads);
    if (maxActive)
        p.insert(u"maxActive"_s, *maxActive);
    if (uploadLimit)
        p.insert(u"uploadLimit"_s, *uploadLimit);
    if (downloadLimit)
        p.insert(u"downloadLimit"_s, *downloadLimit);
    if (uploadSlots)
        p.insert(u"uploadSlots"_s, *uploadSlots);
    if (altUploadLimit)
        p.insert(u"altUploadLimit"_s, *altUploadLimit);
    if (altDownloadLimit)
        p.insert(u"altDownloadLimit"_s, *altDownloadLimit);
    if (schedule)
        p.insert(u"schedule"_s, schedule->toJson());
    return p;
}

DownloadSource DownloadSource::fromJson(const QJsonObject &o)
{
    DownloadSource s;
    s.friendId = o.value("friend"_L1).toString();
    s.state = o.value("state"_L1).toString();
    s.complete = o.value("complete"_L1).toBool();
    s.available = o.value("available"_L1).toInteger();
    s.bytesPerSec = o.value("bytesPerSec"_L1).toDouble();
    s.inFlight = o.value("inFlight"_L1).toInt();
    s.pipeline = o.value("pipeline"_L1).toInt();
    s.chunks = o.value("chunks"_L1).toInteger();
    s.bytes = o.value("bytes"_L1).toInteger();
    s.strikes = o.value("strikes"_L1).toInt();
    s.error = o.value("error"_L1).toString();
    return s;
}

DownloadDetail DownloadDetail::fromJson(const QJsonObject &o)
{
    DownloadDetail d;
    d.download = Download::fromJson(o.value("download"_L1).toObject());
    for (const QJsonValue &v : o.value("sources"_L1).toArray())
        d.sources.append(DownloadSource::fromJson(v.toObject()));
    d.map = QByteArray::fromBase64(o.value("map"_L1).toString().toLatin1());
    for (const QJsonValue &v : o.value("peers"_L1).toArray())
        d.peers.append(v.toString());
    return d;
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
    u.partial = o.value("partial"_L1).toBool();
    return u;
}

QString TransferFormat::rate(double bytesPerSec)
{
    const QString size = QLocale().formattedDataSize(qint64(bytesPerSec), 1,
                                                     QLocale::DataSizeIecFormat);
    return QCoreApplication::translate("TransferFormat", "%1/s").arg(size);
}

QString TransferFormat::limit(qint64 bytesPerSec)
{
    if (bytesPerSec <= 0)
        return QCoreApplication::translate("TransferFormat", "No limit");
    return rate(double(bytesPerSec));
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
    return QCoreApplication::translate("TransferFormat", "%n days", nullptr, int(hours / 24)); // 2 or more
}

QString downloadGroupRoot(const QList<const Download *> &members)
{
    for (const Download *d : members) {
        QString dir = d->dir;
        const qsizetype depth = d->relDir.isEmpty() ? 0 : d->relDir.count(u'/') + 1;
        for (qsizetype i = 0; i < depth; ++i) {
            const qsizetype cut = std::max(dir.lastIndexOf(u'/'), dir.lastIndexOf(u'\\'));
            if (cut <= 0)
                break;
            dir.truncate(cut);
        }
        if (!dir.isEmpty())
            return dir;
    }
    return {};
}
