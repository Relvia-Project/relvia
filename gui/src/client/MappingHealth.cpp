// SPDX-License-Identifier: GPL-3.0-or-later
#include "client/MappingHealth.h"

#include "client/DaemonClient.h"
#include "client/MappingTester.h"

#include <QPointer>

using namespace Qt::StringLiterals;

MappingHealth::MappingHealth(DaemonClient *client, QObject *parent)
    : QObject(parent)
    , m_client(client)
{
    connect(client, &DaemonClient::stateChanged, this, &MappingHealth::onClientState);
    // daemon.status (the daemon's OS) arrives with the connection.
    connect(client, &DaemonClient::statusChanged, this, &MappingHealth::onClientState);
    connect(client, &DaemonClient::pathMappingsChanged, this, [this] {
        if (m_connected)
            checkAll();
    });
    onClientState();
}

QString MappingHealth::key(const PathMapping &rule)
{
    return rule.daemonPath + u'\n' + rule.localPath;
}

void MappingHealth::onClientState()
{
    const bool connected = m_client->state() == DaemonClient::State::Connected
                           && m_client->status().isValid();
    if (connected == m_connected)
        return;
    m_connected = connected;
    ++m_generation;
    m_results.clear();
    m_pending = 0;
    if (connected)
        checkAll();
}

void MappingHealth::checkAll()
{
    ++m_generation;
    m_results.clear();
    m_pending = 0;
    if (!m_connected || m_client->profile().isLocal())
        return;
    for (const PathMapping &rule : m_client->profile().mappings) {
        if (rule.enabled)
            check(rule, {});
    }
}

void MappingHealth::check(const PathMapping &rule, std::function<void(const Result &)> done)
{
    const quint64 gen = m_generation;
    ++m_pending;
    testPathMapping(m_client, rule, this, [this, gen, rule, done](MappingCheck c, const QString &detail) {
        if (gen != m_generation)
            return;
        --m_pending;
        const Result r{c, detail};
        m_results.insert(key(rule), r);
        Q_EMIT checked(rule, r);
        if (done)
            done(r);
    });
}

std::optional<PathMapping> MappingHealth::ruleFor(const QString &daemonPath) const
{
    const ConnectionProfile &profile = m_client->profile();
    if (profile.isLocal())
        return std::nullopt;
    std::optional<PathMapping> best;
    qsizetype bestLen = -1;
    for (const PathMapping &rule : profile.mappings) {
        if (!rule.enabled)
            continue;
        const PathMapper one({rule}, m_client->daemonIsWindows());
        if (!one.toLocal(daemonPath))
            continue;
        const qsizetype len =
            PathMapper::parse(rule.daemonPath, m_client->daemonIsWindows()).parts.size();
        if (len > bestLen) {
            best = rule;
            bestLen = len;
        }
    }
    return best;
}

std::optional<MappingHealth::Result> MappingHealth::result(const PathMapping &rule) const
{
    const auto it = m_results.constFind(key(rule));
    if (it == m_results.cend())
        return std::nullopt;
    return *it;
}

void MappingHealth::ensure(const QString &daemonPath, QObject *context,
                           std::function<void(const Result &)> done)
{
    const std::optional<PathMapping> rule = ruleFor(daemonPath);
    if (!rule || !m_connected) {
        done(Result{});
        return;
    }
    const std::optional<Result> last = result(*rule);
    if (last && !last->failed()) {
        done(*last);
        return;
    }
    // Never checked yet, or failed last time: check now.
    QPointer<QObject> ctx(context);
    check(*rule, [ctx, done](const Result &r) {
        if (ctx)
            done(r);
    });
}
