// SPDX-License-Identifier: GPL-3.0-or-later
#include "client/Statistics.h"

using namespace Qt::StringLiterals;

Statistics Statistics::fromJson(const QJsonObject &o)
{
    Statistics s;
    s.since = QDateTime::fromString(o.value("since"_L1).toString(), Qt::ISODate);
    s.sentBytes = o.value("sentBytes"_L1).toInteger();
    s.receivedBytes = o.value("receivedBytes"_L1).toInteger();
    s.relayedBytes = o.value("relayedBytes"_L1).toInteger();
    s.peakSentPerSec = o.value("peakSentPerSec"_L1).toInteger();
    s.peakReceivedPerSec = o.value("peakReceivedPerSec"_L1).toInteger();
    return s;
}

NetworkSize NetworkSize::fromJson(const QJsonObject &o)
{
    return {o.value("files"_L1).toInteger(), o.value("bytes"_L1).toInteger()};
}

OnlyCopies OnlyCopies::fromJson(const QJsonObject &o)
{
    return {o.value("files"_L1).toInteger(), o.value("bytes"_L1).toInteger()};
}
