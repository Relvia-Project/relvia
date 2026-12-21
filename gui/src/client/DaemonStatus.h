// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include <QDateTime>
#include <QJsonObject>
#include <QString>
#include <QStringList>

// Result of daemon.status (daemon/internal/api.Status).
struct DaemonStatus
{
    // The control API versions this GUI works with. A new apiVersion means
    // a breaking change (daemon/internal/buildinfo): support it here, then
    // raise MaxApiVersion; raise MinApiVersion when dropping an old one.
    static constexpr int MinApiVersion = 1;
    static constexpr int MaxApiVersion = 1;

    QString version;
    int apiVersion = 0;
    // What was added to the API since apiVersion (buildinfo.APIFeatures);
    // empty for daemons from before features were reported.
    QStringList features;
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
    // The daemon runs as the Windows service, shared by the members of a
    // local group (PLAN.md §2b): Windows starts and stops it, so
    // daemon.shutdown is refused. Older daemons don't report it.
    bool service = false;

    bool isValid() const { return apiVersion > 0; }
    bool isCompatible() const { return apiVersion >= MinApiVersion && apiVersion <= MaxApiVersion; }
    // Whether the daemon has an API addition. Check before using anything
    // listed in buildinfo.APIFeatures, and hide what it lacks.
    bool has(QLatin1StringView feature) const { return features.contains(feature); }
    static DaemonStatus fromJson(const QJsonObject &o);
};
