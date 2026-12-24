// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include "client/RpcError.h"
#include "client/Transfers.h"

#include <QHash>
#include <QList>
#include <QObject>

#include <functional>
#include <optional>

class DaemonClient;

// Keeps the connected daemon's downloads, uploads and download settings up
// to date (by subscribing to its download and upload events), and wraps
// downloads.* and uploads.list.
class TransfersService : public QObject
{
    Q_OBJECT

public:
    using Done = std::function<void(const RpcError *error)>;

    explicit TransfersService(DaemonClient *client, QObject *parent = nullptr);

    bool isLoaded() const { return m_loaded; }
    const QList<Download> &downloads() const { return m_downloads; }
    const QList<DownloadGroup> &groups() const { return m_groups; }
    const QList<Upload> &uploads() const { return m_uploads; }
    const DownloadSettings &settings() const { return m_settings; }
    bool hasSettings() const { return m_hasSettings; }
    double downloadRate() const { return m_downloadRate; }
    double uploadRate() const { return m_uploadRate; }

    // Row of a download in downloads(), or -1.
    int indexOf(qint64 id) const { return m_rows.value(id, -1); }
    const Download *download(qint64 id) const;
    const DownloadGroup *group(qint64 id) const;
    // An unfinished download of this content, if any.
    const Download *unfinished(const QString &hash, qint64 size) const;
    // A completed download of this content still in the list, if any.
    const Download *completed(const QString &hash, qint64 size) const;

    // Counts, kept up to date as events come (not recounted each time).
    int runningCount() const { return m_running; }   // active or queued
    int pausedCount() const { return m_paused; }
    int finishedCount() const { return m_finished; } // completed or failed
    int problemCount() const { return m_problems; }  // Download::hasProblem
    struct GroupCount
    {
        int files = 0;
        int unfinished = 0;
        int failed = 0;
    };
    // A folder download's files (none if it isn't in the list).
    GroupCount groupCount(qint64 groupId) const { return m_groupCounts.value(groupId); }

    // dir: daemon-side folder; empty for the download folder.
    void addFile(const QString &friendId, const QString &hash, qint64 size, const QString &name,
                 const QString &dir, QObject *context,
                 std::function<void(const Download *added, const RpcError *error)> done);
    // path: folder within the share ('/'-separated); empty for the whole
    // share. onlyCopies: just the files FileListService::browse shows with it.
    void addFolder(const QString &friendId, qint64 shareId, const QString &path,
                   const QString &dir, QObject *context,
                   std::function<void(const DownloadFolderAdded *added, const RpcError *error)> done,
                   bool onlyCopies = false);

    void pause(const QList<qint64> &ids, const QList<qint64> &groups, QObject *context, Done done);
    void resume(const QList<qint64> &ids, const QList<qint64> &groups, QObject *context, Done done);
    // keepPartial keeps part files, so adding the same file again resumes it.
    void cancel(const QList<qint64> &ids, const QList<qint64> &groups, bool keepPartial,
                QObject *context, Done done);
    // Removes completed and failed downloads from the list.
    void clearFinished(QObject *context, Done done);
    // to: top, up, down or bottom.
    void move(const QList<qint64> &ids, const QList<qint64> &groups, const QString &to,
              QObject *context, Done done);

    // Fetch in order (to preview media while it downloads) or in the usual
    // swarming order.
    void setSequential(const QList<qint64> &ids, const QList<qint64> &groups, bool sequential,
                       QObject *context, Done done);

    void setSettings(const DownloadSettingsChange &change, QObject *context, Done done);

    // Fetches a download's sources and chunk map, of at most cells cells.
    void detail(qint64 id, int cells, QObject *context,
                std::function<void(const DownloadDetail *detail, const RpcError *error)> done);

    void refresh();

Q_SIGNALS:
    void loadedChanged();
    // The list was reloaded (downloads added, removed, reordered).
    void downloadsReset();
    // One download's state changed (row in downloads()).
    void downloadChanged(int row);
    // A download finished (sent with downloadChanged).
    void downloadCompleted(const Download &download);
    // Running downloads' progress (rows in downloads()).
    void progressChanged(const QList<int> &rows);
    void uploadsChanged();
    void settingsChanged();
    void ratesChanged();

private:
    void onClientState();
    void onNotification(const QString &method, const QJsonValue &params);
    // Loads the list, a page at a time (see fetchPage); the current one
    // stays until the whole new one is in.
    void refreshDownloads();
    void fetchPage(quint64 gen, quint64 request);
    void finishLoad();
    void setUploads(const QJsonObject &o);
    // Rebuilds the lookups and counts below from the whole list.
    void reindex();
    // Adds a download to the lookups and counts (sign 1), or takes it out
    // (-1), so a state change costs as much as one download, not the list.
    void account(const Download &d, int sign);
    void call(const QString &method, const QJsonValue &params, QObject *context,
              std::function<void(const QJsonValue &, const RpcError *)> done);
    void callDone(const QString &method, const QJsonValue &params, QObject *context, Done done);

    DaemonClient *m_client;
    bool m_connected = false;
    bool m_loaded = false;
    bool m_hasSettings = false;
    quint64 m_generation = 0;
    quint64 m_listRequest = 0;
    QList<Download> m_downloads;
    QList<DownloadGroup> m_groups;

    // A list being loaded, page by page.
    struct Load
    {
        QList<Download> downloads;
        QList<qint64> seqs; // per download: the event seq its page was current to
        QList<DownloadGroup> groups;
        qint64 revision = 0;
    };
    std::optional<Load> m_load;
    // download.state events received while loading, with their seq: those
    // newer than a download's page apply on top of it.
    QList<std::pair<qint64, Download>> m_pendingStates;
    // The seq of the last download.state event, or of the last page if
    // that's newer; -1 before the first page. The daemon numbers the
    // events one by one, so a gap means it dropped some: then reload.
    qint64 m_lastSeq = -1;

    QHash<qint64, int> m_rows;
    QHash<qint64, int> m_groupRows; // group id -> row in m_groups
    // "hash:size" -> ids (the same content may be downloaded twice).
    QMultiHash<QString, qint64> m_unfinished;
    QMultiHash<QString, qint64> m_completed;
    int m_running = 0;
    int m_paused = 0;
    int m_finished = 0;
    int m_problems = 0;
    QHash<qint64, GroupCount> m_groupCounts;
    QList<Upload> m_uploads;
    DownloadSettings m_settings;
    double m_downloadRate = 0;
    double m_uploadRate = 0;
};
