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
