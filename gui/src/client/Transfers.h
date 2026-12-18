// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include <QDateTime>
#include <QJsonObject>
#include <QList>
#include <QString>

// Mirrors of daemon/internal/api download and upload types.

// downloads.list entry, and the download.state event.
struct Download
{
    qint64 id = 0;
    qint64 groupId = 0; // its folder download, if any
    QString name;       // as the friend names it
    QString hash;
    qint64 size = 0;
    QString relDir; // folder within a folder download ('/'-separated)
    QString dir;    // daemon-side folder it goes to
    QString path;   // daemon-side file, once completed
    QString friendId;  // who it was added from
    QString current;   // who it's coming from right now
    QString state;     // queued, active, paused, completed, failed
    QString status;    // waiting, connecting, checking, downloading, finishing
    QString error;
    qint64 doneBytes = 0;
    double bytesPerSec = 0;
    qint64 etaSeconds = -1;
    qint64 chunks = 0;
    qint64 chunksDone = 0;
    qint64 position = 0; // in the queue, from 1
    QDateTime addedAt;
    QDateTime completedAt;

    bool isCompleted() const { return state == QLatin1String("completed"); }
    bool isFailed() const { return state == QLatin1String("failed"); }
    bool isPaused() const { return state == QLatin1String("paused"); }
    bool isActive() const { return state == QLatin1String("active"); }
    bool isQueued() const { return state == QLatin1String("queued"); }
    bool isFinished() const { return isCompleted() || isFailed(); }
    static Download fromJson(const QJsonObject &o);
};

// A folder download.
struct DownloadGroup
{
    qint64 id = 0;
    QString name;
    QString dir; // where its folder was created
    QDateTime addedAt;

    static DownloadGroup fromJson(const QJsonObject &o);
};

// One running download in a download.progress event.
struct DownloadProgress
{
    qint64 id = 0;
    QString status;
    qint64 doneBytes = 0;
    qint64 chunksDone = 0;
    double bytesPerSec = 0;
    qint64 etaSeconds = -1;

    static DownloadProgress fromJson(const QJsonObject &o);
};

// downloads.getSettings
struct DownloadSettings
{
    QString dir; // the download folder (daemon-side)
    bool shareDownloads = false;
    int maxActive = 3;
    qint64 shareId = 0;
    QString sharePath;
    QString shareError;

    static DownloadSettings fromJson(const QJsonObject &o);
};

// downloads.addFolder result.
struct DownloadFolderAdded
{
    DownloadGroup group;
    int files = 0;
    qint64 bytes = 0;

    static DownloadFolderAdded fromJson(const QJsonObject &o);
};

// A file a friend is downloading from us (or did recently).
struct Upload
{
    QString friendId;
    QString name;
    QString hash;
    qint64 size = 0;
    qint64 shareId = 0;
    QString shareName;
    QString path; // within the share, '/'-separated
    qint64 bytes = 0;
    double bytesPerSec = 0;
    bool active = false;
    QDateTime startedAt;
    QDateTime lastActiveAt;

    static Upload fromJson(const QJsonObject &o);
};

namespace TransferFormat {
// "1.5 MB/s"
QString rate(double bytesPerSec);
// "3 min", "2 h 5 min"; empty when unknown.
QString eta(qint64 seconds);
} // namespace TransferFormat
