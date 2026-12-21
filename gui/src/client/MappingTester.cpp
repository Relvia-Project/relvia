// SPDX-License-Identifier: GPL-3.0-or-later
#include "client/MappingTester.h"

#include "client/DaemonClient.h"

#include <QCoreApplication>
#include <QDir>
#include <QFileInfo>
#include <QJsonArray>
#include <QJsonObject>

using namespace Qt::StringLiterals;

namespace {
QString tr(const char *s, const char *c = nullptr, int n = -1)
{
    return QCoreApplication::translate("PathMapping", s, c, n);
}
} // namespace

QString mappingCheckLabel(MappingCheck check)
{
    switch (check) {
    case MappingCheck::Ok:
        return tr("OK");
    case MappingCheck::Partial:
        return tr("Partial");
    case MappingCheck::NotFound:
        return tr("Not found");
    case MappingCheck::Mismatch:
        return tr("Mismatch");
    case MappingCheck::Error:
        break;
    }
    return tr("Error");
}

void testPathMapping(DaemonClient *client, const PathMapping &mapping, QObject *context,
                     std::function<void(MappingCheck, const QString &)> done)
{
    const bool daemonWindows = client->daemonIsWindows();
    if (!PathMapper::parse(mapping.daemonPath, daemonWindows).isValid()) {
        done(MappingCheck::Error, tr("The daemon path must be an absolute path on the daemon's machine."));
        return;
    }
    if (!PathMapper::parse(mapping.localPath, PathMapper::LocalIsWindows).isValid()) {
        done(MappingCheck::Error, tr("The local path must be an absolute path on this computer."));
        return;
    }
    client->rpc()->call(
        u"fs.listDirectory"_s, QJsonObject{{u"path"_s, mapping.daemonPath}}, context,
        [mapping, daemonWindows, done](const QJsonValue &v) {
            QList<MappingEntry> remote;
            for (const QJsonValue &e : v.toObject().value("entries"_L1).toArray()) {
                const QJsonObject o = e.toObject();
                remote.append({o.value("name"_L1).toString(), o.value("isDir"_L1).toBool(),
                               o.value("size"_L1).toInteger()});
            }
            const QFileInfo dirInfo(mapping.localPath);
            QList<MappingEntry> local;
            const bool exists = dirInfo.isDir();
            if (exists) {
                const QFileInfoList list = QDir(mapping.localPath)
                                               .entryInfoList(QDir::AllEntries | QDir::Hidden
                                                              | QDir::System | QDir::NoDotAndDotDot);
                for (const QFileInfo &fi : list)
                    local.append({fi.fileName(), fi.isDir(), fi.isDir() ? 0 : fi.size()});
            }
            const MappingCheck r = compareListings(remote, local, exists, daemonWindows);
            QString detail;
            switch (r) {
            case MappingCheck::Ok:
                detail = remote.size() == 1 ? tr("Both folders have the same entry.")
                                             : tr("Both folders have the same %n entries.", nullptr, int(remote.size()));
                break;
            case MappingCheck::Partial:
                detail = tr("Some entries match, others differ or are missing. The folders may be "
                            "out of sync, or one side hides some files.");
                break;
            case MappingCheck::NotFound:
                detail = tr("%1 doesn't exist on this computer. Is the drive mapped or the share "
                            "mounted?").arg(mapping.localPath);
                break;
            case MappingCheck::Mismatch:
                detail = tr("None of the entries match: this looks like a different folder.");
                break;
            case MappingCheck::Error:
                break;
            }
            done(r, detail);
        },
        [done](const RpcError &e) { done(MappingCheck::Error, e.message); });
}
