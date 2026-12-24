// SPDX-License-Identifier: GPL-3.0-or-later
#include "client/DownloadProblems.h"

#include "client/DaemonClient.h"
#include "client/TransfersService.h"

#include <QHash>
#include <QSettings>
#include <QVariant>

#include <algorithm>
#include <utility>

using namespace Qt::StringLiterals;

namespace {
// Downloads stopping this soon after the first share a notice.
constexpr int DefaultFirstMs = 3000;
// A full disk stops the queued downloads one after the other: those after a
// notice wait this long, and are told together.
constexpr int DefaultQuietMs = 60000;
} // namespace

DownloadProblems::DownloadProblems(DaemonClient *client, TransfersService *transfers, QObject *parent)
    : QObject(parent)
    , m_client(client)
    , m_transfers(transfers)
    , m_firstMs(DefaultFirstMs)
    , m_quietMs(DefaultQuietMs)
{
    m_timer.setSingleShot(true);
    connect(&m_timer, &QTimer::timeout, this, &DownloadProblems::flush);
    connect(transfers, &TransfersService::loadedChanged, this, [this] {
        // Connected (maybe to another daemon), or not any more: then the
        // list is empty, which says nothing about its downloads.
        m_timer.stop();
        m_pending.clear();
        m_pendingIds.clear();
        m_told.clear();
        m_sinceNotice.invalidate();
        if (m_transfers->isLoaded()) {
            load();
            checkAll();
        }
        updateCount();
    });
    connect(transfers, &TransfersService::downloadsReset, this, [this] {
        if (m_transfers->isLoaded()) // else loadedChanged follows
            checkAll();
        updateCount();
    });
    connect(transfers, &TransfersService::downloadChanged, this, [this](int row) {
        if (!m_transfers->isLoaded() || row < 0 || row >= m_transfers->downloads().size())
            return;
        const Download &d = m_transfers->downloads().at(row);
        if (d.hasProblem())
            check(d);
        else if (m_told.remove(d.id)) // resumed: tell if it stops again
            save();
        updateCount();
    });
}

void DownloadProblems::checkAll()
{
    QSet<qint64> stillStopped;
    for (const Download &d : m_transfers->downloads()) {
        if (!d.hasProblem())
            continue;
        if (m_told.contains(d.id))
            stillStopped.insert(d.id);
        check(d);
    }
    if (stillStopped.size() != m_told.size()) {
        m_told = stillStopped;
        save();
    }
}

void DownloadProblems::check(const Download &d)
{
    if (m_told.contains(d.id) || m_pendingIds.contains(d.id))
        return;
    m_pending.append(d.id);
    m_pendingIds.insert(d.id);
    if (m_timer.isActive())
        return;
    int wait = m_firstMs;
    if (m_sinceNotice.isValid())
        wait = std::max(wait, m_quietMs - int(std::min<qint64>(m_sinceNotice.elapsed(), m_quietMs)));
    m_timer.start(wait);
}

void DownloadProblems::updateCount()
{
    if (m_count == m_transfers->problemCount())
        return;
    m_count = m_transfers->problemCount();
    Q_EMIT countChanged();
}

void DownloadProblems::flush()
{
    QList<Item> items;
    QHash<qint64, qsizetype> groups; // group id -> index in items
    m_pendingIds.clear();
    for (const qint64 id : std::exchange(m_pending, {})) {
        const Download *d = m_transfers->download(id);
        if (!d || !d->hasProblem())
            continue; // resumed or removed meanwhile
        m_told.insert(id);
        const TransfersService::GroupCount c = m_transfers->groupCount(d->groupId);
        if (d->isFailed() && c.unfinished == 0 && c.failed < c.files)
            continue; // DownloadNotices tells: "8 of 10 files downloaded"
        if (d->groupId != 0) {
            if (const auto it = groups.constFind(d->groupId); it != groups.cend()) {
                ++items[*it].files;
                continue;
            }
            groups.insert(d->groupId, items.size());
        }
        const DownloadGroup *g = m_transfers->group(d->groupId);
        items.append(Item{.downloadId = d->groupId == 0 ? id : 0,
                          .groupId = d->groupId,
                          .name = g ? g->name : d->name,
                          .error = d->error});
    }
    save();
    if (items.isEmpty())
        return;
    m_sinceNotice.start();
    Q_EMIT stopped(items);
}

QString DownloadProblems::settingsKey() const
{
    QString id = m_client->profile().id;
    id.replace(u'/', u'_').replace(u'\\', u'_');
    return u"toldProblems/"_s + (id.isEmpty() ? u"default"_s : id);
}

void DownloadProblems::load()
{
    const QStringList ids = QSettings().value(settingsKey()).toStringList();
    for (const QString &id : ids)
        m_told.insert(id.toLongLong());
}

void DownloadProblems::save()
{
    QSettings settings;
    if (m_told.isEmpty()) {
        settings.remove(settingsKey());
        return;
    }
    QStringList ids;
    for (const qint64 id : std::as_const(m_told))
        ids.append(QString::number(id));
    ids.sort();
    settings.setValue(settingsKey(), ids);
}
