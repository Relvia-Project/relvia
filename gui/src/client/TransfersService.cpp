// SPDX-License-Identifier: GPL-3.0-or-later
#include "client/TransfersService.h"

#include "client/DaemonClient.h"

#include <QJsonArray>

using namespace Qt::StringLiterals;

namespace {

QString contentKey(const QString &hash, qint64 size)
{
    return hash + u':' + QString::number(size);
}

QJsonObject idsJson(const QList<qint64> &ids, const QList<qint64> &groups)
{
    QJsonObject o;
    if (!ids.isEmpty()) {
        QJsonArray a;
        for (qint64 id : ids)
            a.append(id);
        o.insert(u"ids"_s, a);
    }
    if (!groups.isEmpty()) {
        QJsonArray a;
        for (qint64 id : groups)
            a.append(id);
        o.insert(u"groups"_s, a);
    }
    return o;
}

} // namespace

TransfersService::TransfersService(DaemonClient *client, QObject *parent)
    : QObject(parent)
    , m_client(client)
{
    connect(client, &DaemonClient::stateChanged, this, &TransfersService::onClientState);
    connect(client->rpc(), &JsonRpcConnection::notificationReceived, this,
            &TransfersService::onNotification);
    onClientState();
}

const Download *TransfersService::download(qint64 id) const
{
    const int row = indexOf(id);
    return row < 0 ? nullptr : &m_downloads.at(row);
}

const DownloadGroup *TransfersService::group(qint64 id) const
{
    const int row = m_groupRows.value(id, -1);
    return row < 0 ? nullptr : &m_groups.at(row);
}

const Download *TransfersService::unfinished(const QString &hash, qint64 size) const
{
    const auto it = m_unfinished.constFind(contentKey(hash, size));
    return it == m_unfinished.cend() ? nullptr : download(*it);
}

const Download *TransfersService::completed(const QString &hash, qint64 size) const
{
    const auto it = m_completed.constFind(contentKey(hash, size));
    return it == m_completed.cend() ? nullptr : download(*it);
}

void TransfersService::onClientState()
{
    const bool connected = m_client->state() == DaemonClient::State::Connected;
    if (connected == m_connected)
        return;
    m_connected = connected;
    ++m_generation;
    if (!connected) {
        const bool wasLoaded = m_loaded;
        m_loaded = false;
        m_hasSettings = false;
        m_downloads.clear();
        m_groups.clear();
        m_load.reset();
        m_pendingStates.clear();
        m_lastSeq = -1;
        m_uploads.clear();
        m_settings = {};
        m_downloadRate = m_uploadRate = 0;
        reindex();
        Q_EMIT downloadsReset();
        Q_EMIT uploadsChanged();
        Q_EMIT settingsChanged();
        Q_EMIT ratesChanged();
        if (wasLoaded)
            Q_EMIT loadedChanged();
        return;
    }
    m_client->rpc()->call(u"daemon.subscribe"_s,
                          QJsonObject{{u"topics"_s, QJsonArray{u"download"_s, u"upload"_s}}}, this,
                          [](const QJsonValue &) {});
    refresh();
}

void TransfersService::refresh()
{
    if (!m_connected)
        return;
    refreshDownloads();
    const quint64 gen = m_generation;
    m_client->rpc()->call(u"uploads.list"_s, QJsonValue(), this, [this, gen](const QJsonValue &v) {
        if (gen == m_generation)
            setUploads(v.toObject());
    });
    m_client->rpc()->call(u"downloads.getSettings"_s, QJsonValue(), this,
                          [this, gen](const QJsonValue &v) {
                              if (gen != m_generation)
                                  return;
                              m_settings = DownloadSettings::fromJson(v.toObject());
                              m_hasSettings = true;
                              Q_EMIT settingsChanged();
                          });
}

void TransfersService::refreshDownloads()
{
    // Only the latest load counts: an older one may miss changes made since.
    const quint64 request = ++m_listRequest;
    m_load.emplace();
    fetchPage(m_generation, request);
}

// A big list comes in pages (downloads.list caps them). Pages of different
// list revisions don't fit together: then start over. download.state events
// that arrive meanwhile are kept, and applied over the downloads whose page
// is older than them (by seq) once the list is complete.
void TransfersService::fetchPage(quint64 gen, quint64 request)
{
    const auto stale = [this, gen, request] {
        return gen != m_generation || request != m_listRequest || !m_load;
    };
    const qsizetype offset = m_load->downloads.size();
    m_client->rpc()->call(
        u"downloads.list"_s, QJsonObject{{u"offset"_s, offset}}, this,
        [this, stale, gen, request, offset](const QJsonValue &v) {
            if (stale())
                return;
            const QJsonObject o = v.toObject();
            const qint64 revision = o.value("revision"_L1).toInteger();
            if (offset > 0 && revision != m_load->revision) {
                refreshDownloads(); // the list changed between pages
                return;
            }
            m_load->revision = revision;
            const qint64 seq = o.value("seq"_L1).toInteger();
            // Every event up to the page's seq comes before the page: if
            // one didn't, it was dropped, and pages already in may miss it.
            if (o.contains("seq"_L1)) {
                const bool lost = m_lastSeq >= 0 && seq > m_lastSeq;
                m_lastSeq = std::max(m_lastSeq, seq);
                if (lost) {
                    refreshDownloads();
                    return;
                }
            }
            const QJsonArray page = o.value("downloads"_L1).toArray();
            for (const QJsonValue &d : page) {
                m_load->downloads.append(Download::fromJson(d.toObject()));
                m_load->seqs.append(seq);
            }
            m_load->groups.clear();
            for (const QJsonValue &g : o.value("groups"_L1).toArray())
                m_load->groups.append(DownloadGroup::fromJson(g.toObject()));
            // An older daemon sends everything at once, without a total.
            const qint64 total = o.value("total"_L1).toInteger(m_load->downloads.size());
            if (!page.isEmpty() && m_load->downloads.size() < total)
                fetchPage(gen, request);
            else
                finishLoad();
        },
        [this, stale](const RpcError &) {
            // Keep the list we have; the next change event loads it again.
            if (stale())
                return;
            m_load.reset();
            m_pendingStates.clear();
        });
}

void TransfersService::finishLoad()
{
    Load load = std::move(*m_load);
    m_load.reset();
    QHash<qint64, int> rows;
    for (int i = 0; i < load.downloads.size(); ++i)
        rows.insert(load.downloads.at(i).id, i);
    for (const auto &[seq, d] : std::as_const(m_pendingStates)) {
        const int row = rows.value(d.id, -1);
        if (row >= 0 && seq > load.seqs.at(row))
            load.downloads[row] = d;
    }
    m_pendingStates.clear();
    m_downloads = std::move(load.downloads);
    m_groups = std::move(load.groups);
    reindex();
    // The rate too, in case the last download.progress went missing.
    m_downloadRate = 0;
    for (const Download &d : std::as_const(m_downloads)) {
        if (d.isActive())
            m_downloadRate += d.bytesPerSec;
    }
    Q_EMIT downloadsReset();
    Q_EMIT ratesChanged();
    if (!m_loaded) {
        m_loaded = true;
        Q_EMIT loadedChanged();
    }
}

void TransfersService::reindex()
{
    m_rows.clear();
    m_groupRows.clear();
    m_unfinished.clear();
    m_completed.clear();
    m_running = m_paused = m_finished = m_problems = 0;
    m_groupCounts.clear();
    for (int i = 0; i < m_downloads.size(); ++i) {
        const Download &d = m_downloads.at(i);
        m_rows.insert(d.id, i);
        account(d, 1);
    }
    for (int i = 0; i < m_groups.size(); ++i)
        m_groupRows.insert(m_groups.at(i).id, i);
}

void TransfersService::account(const Download &d, int sign)
{
    const QString key = contentKey(d.hash, d.size);
    QMultiHash<QString, qint64> *byContent = !d.isFinished() ? &m_unfinished
                                             : d.isCompleted() ? &m_completed
                                                               : nullptr;
    if (byContent) {
        if (sign > 0)
            byContent->insert(key, d.id);
        else
            byContent->remove(key, d.id);
    }
    if (d.isActive() || d.isQueued())
        m_running += sign;
    else if (d.isPaused())
        m_paused += sign;
    else if (d.isFinished())
        m_finished += sign;
    if (d.hasProblem())
        m_problems += sign;
    if (d.groupId != 0) {
        GroupCount &g = m_groupCounts[d.groupId];
        g.files += sign;
        if (!d.isFinished())
            g.unfinished += sign;
        else if (d.isFailed())
            g.failed += sign;
        if (g.files == 0)
            m_groupCounts.remove(d.groupId);
    }
}

void TransfersService::setUploads(const QJsonObject &o)
{
    m_uploads.clear();
    for (const QJsonValue &u : o.value("uploads"_L1).toArray())
        m_uploads.append(Upload::fromJson(u.toObject()));
    m_uploadRate = o.value("bytesPerSec"_L1).toDouble();
    Q_EMIT uploadsChanged();
    Q_EMIT ratesChanged();
}

void TransfersService::onNotification(const QString &method, const QJsonValue &params)
{
    if (!m_connected)
        return;
    if (method == "download.progress"_L1) {
        const QJsonObject o = params.toObject();
        QList<int> rows;
        for (const QJsonValue &v : o.value("downloads"_L1).toArray()) {
            const DownloadProgress p = DownloadProgress::fromJson(v.toObject());
            const int row = indexOf(p.id);
            if (row < 0)
                continue;
            Download &d = m_downloads[row];
            if (!p.status.isEmpty())
                d.status = p.status;
            d.doneBytes = p.doneBytes;
            d.chunksDone = p.chunksDone;
            d.bytesPerSec = p.bytesPerSec;
            d.etaSeconds = p.etaSeconds;
            d.sources = p.sources;
            d.current = p.current;
            rows.append(row);
        }
        m_downloadRate = o.value("bytesPerSec"_L1).toDouble();
        if (!rows.isEmpty())
            Q_EMIT progressChanged(rows);
        Q_EMIT ratesChanged();
    } else if (method == "download.state"_L1) {
        const QJsonObject o = params.toObject();
        const Download d = Download::fromJson(o);
        if (m_lastSeq >= 0 && o.contains("seq"_L1)) {
            const qint64 seq = o.value("seq"_L1).toInteger();
            const bool lost = seq != m_lastSeq + 1;
            m_lastSeq = seq;
            if (lost)
                refreshDownloads(); // and apply this one meanwhile
        }
        if (m_load)
            m_pendingStates.append({o.value("seq"_L1).toInteger(), d});
        const int row = indexOf(d.id);
        if (row < 0) {
            if (!m_load)
                refreshDownloads(); // new to us: listChanged follows anyway
            return;
        }
        const bool wasCompleted = m_downloads.at(row).isCompleted();
        account(m_downloads.at(row), -1);
        m_downloads[row] = d;
        account(d, 1);
        Q_EMIT downloadChanged(row);
        if (!wasCompleted && d.isCompleted())
            Q_EMIT downloadCompleted(d);
    } else if (method == "download.listChanged"_L1) {
        refreshDownloads();
    } else if (method == "download.settingsChanged"_L1) {
        m_settings = DownloadSettings::fromJson(params.toObject());
        m_hasSettings = true;
        Q_EMIT settingsChanged();
    } else if (method == "upload.progress"_L1) {
        setUploads(params.toObject());
    } else if (DaemonClient::eventsDropped(method, params, {"download"_L1, "upload"_L1})) {
        refresh();
    }
}

void TransfersService::call(const QString &method, const QJsonValue &params, QObject *context,
                            std::function<void(const QJsonValue &, const RpcError *)> done)
{
    if (!m_connected) {
        const RpcError e{RpcError::ConnectionLost, tr("Not connected to the daemon."), {}};
        if (done)
            done(QJsonValue(), &e);
        return;
    }
    m_client->rpc()->call(
        method, params, context,
        [done](const QJsonValue &v) {
            if (done)
                done(v, nullptr);
        },
        [done](const RpcError &e) {
            if (done)
                done(QJsonValue(), &e);
        });
}

void TransfersService::callDone(const QString &method, const QJsonValue &params,
                                QObject *context, Done done)
{
    call(method, params, context, [done](const QJsonValue &, const RpcError *e) {
        if (done)
            done(e);
    });
}

void TransfersService::addFile(const QString &friendId, const QString &hash, qint64 size,
                               const QString &name, const QString &dir, QObject *context,
                               std::function<void(const Download *, const RpcError *)> done)
{
    QJsonObject p{{u"friend"_s, friendId}, {u"hash"_s, hash}, {u"size"_s, size}, {u"name"_s, name}};
    if (!dir.isEmpty())
        p.insert(u"dir"_s, dir);
    call(u"downloads.add"_s, p, context, [done](const QJsonValue &v, const RpcError *e) {
        if (!done)
            return;
        if (e) {
            done(nullptr, e);
            return;
        }
        const Download d = Download::fromJson(v.toObject());
        done(&d, nullptr);
    });
}

void TransfersService::addFolder(
    const QString &friendId, qint64 shareId, const QString &path, const QString &dir,
    QObject *context, std::function<void(const DownloadFolderAdded *, const RpcError *)> done, bool onlyCopies)
{
    QJsonObject p{{u"friend"_s, friendId}, {u"shareId"_s, shareId}};
    if (!path.isEmpty())
        p.insert(u"path"_s, path);
    if (!dir.isEmpty())
        p.insert(u"dir"_s, dir);
    if (onlyCopies)
        p.insert(u"onlyCopies"_s, true);
    call(u"downloads.addFolder"_s, p, context, [done](const QJsonValue &v, const RpcError *e) {
        if (!done)
            return;
        if (e) {
            done(nullptr, e);
            return;
        }
        const DownloadFolderAdded r = DownloadFolderAdded::fromJson(v.toObject());
        done(&r, nullptr);
    });
}

void TransfersService::pause(const QList<qint64> &ids, const QList<qint64> &groups,
                             QObject *context, Done done)
{
    callDone(u"downloads.pause"_s, idsJson(ids, groups), context, std::move(done));
}

void TransfersService::resume(const QList<qint64> &ids, const QList<qint64> &groups,
                              QObject *context, Done done)
{
    callDone(u"downloads.resume"_s, idsJson(ids, groups), context, std::move(done));
}

void TransfersService::cancel(const QList<qint64> &ids, const QList<qint64> &groups,
                              bool keepPartial, QObject *context, Done done)
{
    QJsonObject p = idsJson(ids, groups);
    if (keepPartial)
        p.insert(u"keepPartial"_s, true);
    callDone(u"downloads.cancel"_s, p, context, std::move(done));
}

void TransfersService::clearFinished(QObject *context, Done done)
{
    callDone(u"downloads.clear"_s, QJsonValue(), context, std::move(done));
}

void TransfersService::move(const QList<qint64> &ids, const QList<qint64> &groups,
                            const QString &to, QObject *context, Done done)
{
    QJsonObject p = idsJson(ids, groups);
    p.insert(u"to"_s, to);
    callDone(u"downloads.move"_s, p, context, std::move(done));
}

void TransfersService::setSequential(const QList<qint64> &ids, const QList<qint64> &groups,
                                     bool sequential, QObject *context, Done done)
{
    QJsonObject p = idsJson(ids, groups);
    p.insert(u"sequential"_s, sequential);
    callDone(u"downloads.setSequential"_s, p, context, std::move(done));
}

void TransfersService::detail(qint64 id, int cells, QObject *context,
                              std::function<void(const DownloadDetail *, const RpcError *)> done)
{
    call(u"downloads.detail"_s, QJsonObject{{u"id"_s, id}, {u"cells"_s, cells}}, context,
         [done](const QJsonValue &v, const RpcError *e) {
             if (!done)
                 return;
             if (e) {
                 done(nullptr, e);
                 return;
             }
             const DownloadDetail d = DownloadDetail::fromJson(v.toObject());
             done(&d, nullptr);
         });
}

void TransfersService::setSettings(const DownloadSettingsChange &change, QObject *context, Done done)
{
    call(u"downloads.setSettings"_s, change.toJson(), context,
         [this, done](const QJsonValue &v, const RpcError *e) {
             if (!e) {
                 m_settings = DownloadSettings::fromJson(v.toObject());
                 m_hasSettings = true;
                 Q_EMIT settingsChanged();
             }
             if (done)
                 done(e);
         });
}
