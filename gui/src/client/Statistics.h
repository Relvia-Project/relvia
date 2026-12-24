// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include <QDateTime>
#include <QJsonObject>

// Result of stats.get (daemon/internal/api.Stats): the daemon's overall
// totals. Needs the "stats" API feature.
struct Statistics
{
    QDateTime since; // when the daemon began counting
    qint64 sentBytes = 0;
    qint64 receivedBytes = 0;
    qint64 relayedBytes = 0; // passed on between friends, counted once
    qint64 peakSentPerSec = 0;
    qint64 peakReceivedPerSec = 0;

    static Statistics fromJson(const QJsonObject &o);
};

// Result of stats.network (daemon/internal/api.NetworkSize): what the daemon
// and its friends share, the same content counted once. Needs the
// "stats.network" API feature.
struct NetworkSize
{
    qint64 files = 0;
    qint64 bytes = 0;

    static NetworkSize fromJson(const QJsonObject &o);
};

// Result of stats.onlyCopies (daemon/internal/api.OnlyCopies): the daemon's
// own files that no friend shares a copy of with it, the same content
// counted once. Needs the "onlyCopies" API feature.
struct OnlyCopies
{
    qint64 files = 0;
    qint64 bytes = 0;

    static OnlyCopies fromJson(const QJsonObject &o);
};
