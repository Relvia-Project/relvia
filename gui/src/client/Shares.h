// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include <QDateTime>
#include <QJsonObject>
#include <QString>
#include <QStringList>

// Mirrors of daemon/internal/api share and index types.

// shares.list entry
struct Share
{
    qint64 id = 0;
    QString path; // daemon-side absolute path
    QString name; // the name friends see
    bool allFriends = true;
    QStringList friends; // friend IDs when !allFriends
    int threads = 0;     // 0 = automatic
    qint64 files = 0;
    qint64 bytes = 0;
    QString error; // set when the share can't be scanned
    bool watchEnabled = true; // the "watch for changes" setting
    QString watch;            // watching, off, tooManyFolders, unavailable
    int rescanMinutes = 0;    // 0 = the daemon default
    int defaultRescanMinutes = 0;
    QDateTime createdAt;

    static Share fromJson(const QJsonObject &o);
};

// What shares.add and shares.update set.
struct ShareSettings
{
    QString name; // empty: the folder name (add) / unchanged (update)
    bool allFriends = true;
    QStringList friends; // when !allFriends
    bool watch = true;
    int rescanMinutes = 0; // 0 = the daemon default
};

// index.status / index.progress
struct IndexStatus
{
    QString state = QStringLiteral("idle"); // idle, scanning, hashing, paused
    qint64 filesTotal = 0;
    qint64 filesDone = 0;
    qint64 bytesTotal = 0;
    qint64 bytesDone = 0;
    double bytesPerSec = 0;
    qint64 etaSeconds = -1;
    QString currentPath;
    qint64 errors = 0;
    qint64 revision = 0;

    bool isIdle() const { return state == QLatin1String("idle"); }
    bool isPaused() const { return state == QLatin1String("paused"); }
    static IndexStatus fromJson(const QJsonObject &o);
};
