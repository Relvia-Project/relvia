// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include <QDateTime>
#include <QJsonObject>
#include <QList>
#include <QString>
#include <QStringList>

#include <optional>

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
    QString current;   // the fastest friend it's coming from right now
    int sources = 0;   // how many friends it's coming from right now
    QString state;     // queued, active, paused, completed, failed
    QString status;    // waiting, connecting, checking, downloading, finishing
    QString error;
    qint64 doneBytes = 0;
    double bytesPerSec = 0;
    qint64 etaSeconds = -1;
    qint64 chunks = 0;
    qint64 chunksDone = 0;
    qint64 position = 0; // in the queue, from 1
    bool sequential = false; // fetched in order, for previewing media
    QDateTime addedAt;
    QDateTime completedAt;

    bool isCompleted() const { return state == QLatin1String("completed"); }
    bool isFailed() const { return state == QLatin1String("failed"); }
    bool isPaused() const { return state == QLatin1String("paused"); }
    bool isActive() const { return state == QLatin1String("active"); }
    bool isQueued() const { return state == QLatin1String("queued"); }
    bool isFinished() const { return isCompleted() || isFailed(); }
    // It stopped because of a problem the user has to solve, such as a full
    // disk: the daemon pauses it with an error, or gives up. (Pausing it by
    // hand clears the error; a queued one with an error is retried.)
    bool hasProblem() const { return isFailed() || (isPaused() && !error.isEmpty()); }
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

// The folder a folder download created (daemon-side), from its members'
// folders; empty if none tells.
QString downloadGroupRoot(const QList<const Download *> &members);

// One running download in a download.progress event.
struct DownloadProgress
{
    qint64 id = 0;
    QString status;
    qint64 doneBytes = 0;
    qint64 chunksDone = 0;
    double bytesPerSec = 0;
    qint64 etaSeconds = -1;
    int sources = 0;
    QString current;

    static DownloadProgress fromJson(const QJsonObject &o);
};

// downloads.getSettings
// When the alternate speed limits apply, in the daemon's local time: from
// `from` to `to` (minutes after midnight) on `days` (bit 1 << n, n = 0 for
// Sunday … 6 for Saturday). A window ending before it starts runs past
// midnight; from == to means all day.
struct LimitSchedule
{
    bool enabled = false;
    int from = 9 * 60;
    int to = 17 * 60;
    int days = 0b0111110;

    bool operator==(const LimitSchedule &) const = default;
    static LimitSchedule fromJson(const QJsonObject &o);
    QJsonObject toJson() const;
};

struct DownloadSettings
{
    QString dir; // the download folder (daemon-side)
    bool shareDownloads = false;
    int maxActive = 3;
    qint64 shareId = 0;
    QString sharePath;
    QString shareError;
    // Speed limits for all transfers together, bytes per second (0: none).
    qint64 uploadLimit = 0;
    qint64 downloadLimit = 0;
    int uploadSlots = 16; // chunks sent at once, to all friends
    // Alternate limits, used instead while the schedule says so.
    qint64 altUploadLimit = 0;
    qint64 altDownloadLimit = 0;
    LimitSchedule schedule;
    bool altActive = false; // the alternate limits apply now

    static DownloadSettings fromJson(const QJsonObject &o);
};

// A change to downloads.setSettings; unset fields stay as they are.
struct DownloadSettingsChange
{
    std::optional<QString> dir{};
    std::optional<bool> shareDownloads{};
    std::optional<int> maxActive{};
    std::optional<qint64> uploadLimit{};
    std::optional<qint64> downloadLimit{};
    std::optional<int> uploadSlots{};
    std::optional<qint64> altUploadLimit{};
    std::optional<qint64> altDownloadLimit{};
    std::optional<LimitSchedule> schedule{};

    QJsonObject toJson() const;
};

// One friend a running download gets chunks from (downloads.detail).
struct DownloadSource
{
    QString friendId;
    QString state; // active, busy, idle, dropped
    bool complete = false; // has the whole file
    qint64 available = 0;  // chunks it has
    double bytesPerSec = 0;
    int inFlight = 0;      // requests outstanding
    int pipeline = 0;      // requests it may have outstanding
    qint64 chunks = 0;     // received from it in this run
    qint64 bytes = 0;
    int strikes = 0;       // damaged chunks it sent
    QString error;

    static DownloadSource fromJson(const QJsonObject &o);
};

// downloads.detail: a download with its sources and chunk map.
struct DownloadDetail
{
    // Chunk map cell values.
    enum Cell : quint8 {
        Missing = 0,
        Requested = 1, // being fetched
        Partly = 2,    // some of the cell's chunks are done
        Done = 3,      // done, source unknown (an earlier run)
        From = 4,      // From + k: done, from peers[k]
    };

    Download download;
    QList<DownloadSource> sources;
    QByteArray map; // one byte per cell
    QStringList peers;

    static DownloadDetail fromJson(const QJsonObject &o);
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
    bool partial = false; // served from a download of ours still in progress

    static Upload fromJson(const QJsonObject &o);
};

namespace TransferFormat {
// "1.5 MB/s"
QString rate(double bytesPerSec);
// A speed limit: "2.0 MiB/s", or "No limit" for 0.
QString limit(qint64 bytesPerSec);
// "3 min", "2 h 5 min"; empty when unknown.
QString eta(qint64 seconds);
} // namespace TransferFormat
