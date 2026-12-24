// SPDX-License-Identifier: GPL-3.0-or-later
#include "client/Updates.h"

#include "client/DaemonClient.h"

#include <QCoreApplication>
#include <QJsonArray>
#include <QPointer>
#include <QStringList>

#include <array>
#include <optional>

using namespace Qt::StringLiterals;

namespace {

QDateTime timeValue(const QJsonObject &o, QLatin1StringView key)
{
    const QString s = o.value(key).toString();
    return s.isEmpty() ? QDateTime() : QDateTime::fromString(s, Qt::ISODateWithMs);
}

std::optional<std::array<int, 3>> parse(const QString &v)
{
    const QStringList parts = v.split(u'.');
    if (parts.size() != 3)
        return std::nullopt;
    std::array<int, 3> out{};
    for (int i = 0; i < 3; ++i) {
        const QString &p = parts[i];
        if (p.isEmpty() || p.size() > 7 || (p.size() > 1 && p[0] == u'0'))
            return std::nullopt;
        for (QChar c : p) {
            if (c < u'0' || c > u'9')
                return std::nullopt;
        }
        out[i] = p.toInt();
        if (out[i] > 1000000)
            return std::nullopt;
    }
    return out;
}

QString tr(const char *text)
{
    return QCoreApplication::translate("UpdateNotice", text);
}

} // namespace

UpdateStatus UpdateStatus::fromJson(const QJsonObject &o)
{
    UpdateStatus s;
    s.check = o.value("check"_L1).toBool();
    s.manifestUrl = o.value("manifestUrl"_L1).toString();
    s.current = o.value("current"_L1).toString();
    s.packaging = o.value("packaging"_L1).toString();
    s.latest = o.value("latest"_L1).toString();
    s.released = o.value("released"_L1).toString();
    s.url = o.value("url"_L1).toString();
    s.security = o.value("security"_L1).toBool();
    s.available = o.value("available"_L1).toBool();
    s.checkedAt = timeValue(o, "checkedAt"_L1);
    s.error = o.value("error"_L1).toString();
    s.errorAt = timeValue(o, "errorAt"_L1);
    s.nextCheck = timeValue(o, "nextCheck"_L1);
    return s;
}

bool ReleaseVersion::isRelease(const QString &v)
{
    return parse(v).has_value();
}

bool ReleaseVersion::isNewer(const QString &latest, const QString &current)
{
    const auto l = parse(latest);
    const auto c = parse(current);
    return l && c && *l > *c;
}

QString UpdateNotice::howToUpdate(const QString &packaging)
{
    if (packaging == "windows"_L1)
        return tr("Download and run the new installer.");
    if (packaging == "appimage"_L1)
        return tr("Download the new AppImage.");
    if (packaging == "dmg"_L1)
        return tr("Download the new disk image and replace Relvia in Applications.");
    if (packaging == "docker"_L1)
        return tr("Pull the new image (docker compose pull, then docker compose up -d).");
    if (packaging == "package"_L1)
        return tr("Download and install the new package.");
    if (packaging == "archive"_L1)
        return tr("Download the new archive and replace relviad and relvia.");
    return {};
}

UpdateNotice UpdateNotice::from(const UpdateStatus &st, const QString &appVersion, bool localDaemon,
                                const QString &daemonName)
{
    UpdateNotice n;
    if (!ReleaseVersion::isRelease(st.latest))
        return n;
    const bool appOld = ReleaseVersion::isNewer(st.latest, appVersion);
    // The daemon's own judgement: it knows whether it's a release build.
    const bool daemonOld = st.available;
    if (!appOld && !daemonOld)
        return n;
    n.show = true;
    n.latest = st.latest;
    n.security = st.security;
    n.url = st.url;

    QStringList parts;
    if (appOld || (daemonOld && localDaemon)) {
        // A local daemon is installed with the app: one update covers both.
        parts << (st.security ? tr("Relvia %1 is available. It fixes a security problem.")
                              : tr("Relvia %1 is available."))
                     .arg(st.latest);
        if (localDaemon) {
            const QString how = howToUpdate(st.packaging);
            if (!how.isEmpty())
                parts << how;
        }
    }
    if (daemonOld && !localDaemon) {
        QString s = tr("The daemon on “%1” runs Relvia %2; %3 is available.")
                        .arg(daemonName, st.current, st.latest);
        if (st.security && !appOld)
            s += u' ' + tr("It fixes a security problem.");
        parts << s;
        const QString how = howToUpdate(st.packaging);
        if (!how.isEmpty())
            parts << how;
    }
    n.text = parts.join(u' ');
    return n;
}

UpdateService::UpdateService(DaemonClient *client, QObject *parent)
    : QObject(parent)
    , m_client(client)
{
    connect(client, &DaemonClient::stateChanged, this, &UpdateService::onClientState);
    connect(client->rpc(), &JsonRpcConnection::notificationReceived, this,
            &UpdateService::onNotification);
    onClientState();
}

bool UpdateService::isSupported() const
{
    return m_connected && m_client->status().has("update"_L1);
}

void UpdateService::onClientState()
{
    const bool connected = m_client->state() == DaemonClient::State::Connected;
    if (connected == m_connected)
        return;
    m_connected = connected;
    ++m_generation;
    m_loaded = false;
    m_status = {};
    if (connected && isSupported()) {
        m_client->rpc()->call(u"daemon.subscribe"_s, QJsonObject{{u"topics"_s, QJsonArray{u"update"_s}}},
                              this, [](const QJsonValue &) {});
        refresh();
    }
    Q_EMIT changed();
}

void UpdateService::refresh()
{
    const quint64 gen = m_generation;
    m_client->rpc()->call(u"update.status"_s, QJsonValue(), this, [this, gen](const QJsonValue &v) {
        if (gen == m_generation)
            apply(v);
    });
}

void UpdateService::apply(const QJsonValue &v)
{
    m_status = UpdateStatus::fromJson(v.toObject());
    m_loaded = true;
    Q_EMIT changed();
}

void UpdateService::onNotification(const QString &method, const QJsonValue &params)
{
    if (!isSupported())
        return;
    if (method == "update.changed"_L1)
        apply(params);
    else if (DaemonClient::eventsDropped(method, params, {"update"_L1}))
        refresh();
}

void UpdateService::setCheck(bool on, QObject *context, Done done)
{
    call(u"update.setSettings"_s, QJsonObject{{u"check"_s, on}}, context, std::move(done));
}

void UpdateService::checkNow(QObject *context, Done done)
{
    call(u"update.checkNow"_s, QJsonObject(), context, std::move(done));
}

void UpdateService::call(const QString &method, const QJsonObject &params, QObject *context, Done done)
{
    if (!isSupported()) {
        const RpcError e{RpcError::MethodNotFound, tr("The daemon needs an update for this."), {}};
        if (done)
            done(&e);
        return;
    }
    const quint64 gen = m_generation;
    m_client->rpc()->call(
        method, params, context,
        [self = QPointer(this), gen, done](const QJsonValue &v) {
            if (self && gen == self->m_generation)
                self->apply(v);
            if (done)
                done(nullptr);
        },
        [done](const RpcError &e) {
            if (done)
                done(&e);
        });
}
