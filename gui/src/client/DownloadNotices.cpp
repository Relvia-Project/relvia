// SPDX-License-Identifier: GPL-3.0-or-later
#include "client/DownloadNotices.h"

#include "client/TransfersService.h"

#include <QHash>

#include <utility>

namespace {
// Downloads finishing this soon after the first share a notice.
constexpr int DefaultDelayMs = 3000;
} // namespace

DownloadNotices::DownloadNotices(TransfersService *transfers, QObject *parent)
    : QObject(parent)
    , m_transfers(transfers)
{
    m_timer.setSingleShot(true);
    m_timer.setInterval(DefaultDelayMs);
    connect(&m_timer, &QTimer::timeout, this, &DownloadNotices::flush);
    // Checking folder downloads once per burst of events, not per event:
    // finishing a folder of thousands of files is thousands of events.
    m_check.setSingleShot(true);
    m_check.setInterval(0);
    connect(&m_check, &QTimer::timeout, this, &DownloadNotices::checkGroups);

    connect(transfers, &TransfersService::downloadCompleted, this, [this](const Download &d) {
        if (d.groupId == 0) {
            add(Item{.downloadId = d.id, .name = d.name, .path = d.path});
            return;
        }
        m_groups.insert(d.groupId);
        m_check.start();
    });
    // A file of a folder download failing may be the last one; a reload
    // may finish or remove folder downloads.
    connect(transfers, &TransfersService::downloadChanged, this, [this](int row) {
        if (row >= 0 && row < m_transfers->downloads().size()
            && m_groups.contains(m_transfers->downloads().at(row).groupId))
            m_check.start();
    });
    connect(transfers, &TransfersService::downloadsReset, this, [this] {
        if (!m_groups.isEmpty())
            m_check.start();
    });
}

void DownloadNotices::checkGroups()
{
    struct Count
    {
        QList<const Download *> members;
        int unfinished = 0;
        int failed = 0;
    };
    QHash<qint64, Count> counts;
    for (const Download &d : m_transfers->downloads()) {
        if (!m_groups.contains(d.groupId))
            continue;
        Count &c = counts[d.groupId];
        c.members.append(&d);
        if (!d.isFinished())
            ++c.unfinished;
        else if (d.isFailed())
            ++c.failed;
    }
    for (auto it = m_groups.begin(); it != m_groups.end();) {
        const auto c = counts.constFind(*it);
        if (c == counts.cend()) {
            it = m_groups.erase(it); // gone (cleared, cancelled, disconnected)
            continue;
        }
        if (c->unfinished > 0) {
            ++it;
            continue;
        }
        const DownloadGroup *g = m_transfers->group(*it);
        add(Item{.groupId = *it,
                 .name = g ? g->name : c->members.first()->name,
                 .path = downloadGroupRoot(c->members),
                 .files = int(c->members.size()),
                 .failed = c->failed});
        it = m_groups.erase(it);
    }
}

void DownloadNotices::add(const Item &item)
{
    m_pending.append(item);
    if (!m_timer.isActive())
        m_timer.start(); // not restarted: a steady trickle still gets told
}

void DownloadNotices::flush()
{
    if (m_pending.isEmpty())
        return;
    const QList<Item> items = std::exchange(m_pending, {});
    Q_EMIT finished(items);
}
