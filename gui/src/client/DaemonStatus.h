// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include <QDateTime>
#include <QJsonObject>
#include <QString>

// Result of daemon.status (daemon/internal/api.Status).
struct DaemonStatus
{
    QString version;
    int apiVersion = 0;
    QString os;
    QString arch;
    QString hostname;
    qint64 pid = 0;
    QDateTime startedAt;
    qint64 uptimeSeconds = 0;
    QString dataDir;
    QString logDir;
    // False until first-run setup is done; daemons from before setup existed
    // don't report it, and count as set up.
    bool setupDone = true;
    QString pathSeparator;

    bool isValid() const { return apiVersion > 0; }
    static DaemonStatus fromJson(const QJsonObject &o);
};
