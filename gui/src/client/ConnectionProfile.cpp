// SPDX-License-Identifier: GPL-3.0-or-later
#include "client/ConnectionProfile.h"

#include "client/Endpoint.h"
#include "client/SecretStore.h"

#include <QCoreApplication>
#include <QFile>
#include <QSettings>
#include <QUuid>

#include <algorithm>

using namespace Qt::StringLiterals;

bool ConnectionProfile::isValid() const
{
    if (id.isEmpty())
        return false;
    if (isLocal())
        return true;
    return !host.isEmpty() && port != 0 && certPin.size() == 32 && !controllerId.isEmpty();
}

QString ConnectionProfile::target() const
{
    if (isLocal())
        return endpoint.isEmpty() ? Endpoint::defaultLocal() : endpoint;
    // Bracket IPv6 literals.
    const QString h = host.contains(u':') ? u"[%1]"_s.arg(host) : host;
    return u"%1:%2"_s.arg(h).arg(port);
}

ConnectionProfile ConnectionProfile::makeLocal(const QString &endpoint)
{
    ConnectionProfile p;
    p.id = newId();
    p.name = QCoreApplication::translate("ConnectionProfile", "This Computer");
    p.kind = Kind::Local;
    p.endpoint = endpoint;
    return p;
}

QString ConnectionProfile::newId()
{
    return QUuid::createUuid().toString(QUuid::WithoutBraces);
}

ProfileStore::ProfileStore(QSettings *settings)
    : m_settings(settings ? settings : new QSettings)
    , m_ownsSettings(settings == nullptr)
    , m_secrets(settings ? nullptr : SecretStore::system())
    , m_systemSecrets(settings == nullptr)
{
}

ProfileStore::ProfileStore(QSettings *settings, std::unique_ptr<SecretStore> secrets)
    : m_settings(settings ? settings : new QSettings)
    , m_ownsSettings(settings == nullptr)
    , m_secrets(std::move(secrets))
    , m_systemSecrets(false)
{
}

QString ProfileStore::secretStoreName() const
{
    return m_secrets ? m_secrets->name() : QString();
}

QString ProfileStore::secretKey(const QString &profileId)
{
    return u"controller/"_s + profileId;
}

ProfileStore::~ProfileStore()
{
    if (m_ownsSettings)
        delete m_settings;
}

void ProfileStore::readToken(ConnectionProfile &p)
{
    using Status = SecretStore::Secret::Status;
    m_tokenStatus.remove(p.id);
    // The keychain's copy wins; a token still in the settings (from
    // before the keychain was used, or when it failed) moves there on the
    // next save.
    Status status = Status::Unavailable; // no keychain (yet)
    if (m_secrets) {
        const SecretStore::Secret t = m_secrets->read(secretKey(p.id));
        if (t.found()) {
            p.token = t.value;
            m_stored.insert(p.id, t.value);
            return;
        }
        status = t.status;
    }
    if (p.token.isEmpty())
        m_tokenStatus.insert(p.id, status);
}

SecretStore::Secret::Status ProfileStore::tokenStatus(const QString &id) const
{
    return m_tokenStatus.value(id, SecretStore::Secret::Status::Found);
}

bool ProfileStore::reloadToken(const QString &id)
{
    auto it = std::find_if(m_profiles.begin(), m_profiles.end(),
                           [&](const ConnectionProfile &p) { return p.id == id; });
    if (it == m_profiles.end() || it->isLocal())
        return false;
    if (!it->token.isEmpty())
        return true;
    if (!m_secrets && m_systemSecrets)
        m_secrets = SecretStore::system(); // it may be running by now
    readToken(*it);
    return !it->token.isEmpty();
}

void ProfileStore::load()
{
    m_profiles.clear();
    m_tokenStatus.clear();
    QSettings &s = *m_settings;
    s.beginGroup(u"connections"_s);
    const int n = s.beginReadArray(u"profiles"_s);
    for (int i = 0; i < n; ++i) {
        s.setArrayIndex(i);
        ConnectionProfile p;
        p.id = s.value(u"id"_s).toString();
        p.name = s.value(u"name"_s).toString();
        p.kind = s.value(u"kind"_s).toString() == u"remote"_s ? ConnectionProfile::Kind::Remote
                                                               : ConnectionProfile::Kind::Local;
        p.endpoint = s.value(u"endpoint"_s).toString();
        p.host = s.value(u"host"_s).toString();
        p.port = quint16(s.value(u"port"_s, ConnectionProfile::DefaultRemotePort).toUInt());
        p.certPin = QByteArray::fromHex(s.value(u"certPin"_s).toByteArray());
        p.controllerId = s.value(u"controllerId"_s).toString();
        p.token = s.value(u"token"_s).toString();
        if (p.kind == ConnectionProfile::Kind::Remote && !p.id.isEmpty())
            readToken(p);
        p.mappings = pathMappingsFromJson(s.value(u"pathMappings"_s).toString());
        if (p.isValid())
            m_profiles.append(p);
    }
    s.endArray();
    m_defaultId = s.value(u"defaultId"_s).toString();
    m_lastUsedId = s.value(u"lastUsedId"_s).toString();
    m_localOffered = s.value(u"localOffered"_s, false).toBool();
    s.endGroup();
}

void ProfileStore::save()
{
    QSettings &s = *m_settings;
    s.beginGroup(u"connections"_s);
    s.remove(u"profiles"_s);
    s.beginWriteArray(u"profiles"_s, int(m_profiles.size()));
    for (int i = 0; i < m_profiles.size(); ++i) {
        const ConnectionProfile &p = m_profiles.at(i);
        s.setArrayIndex(i);
        s.setValue(u"id"_s, p.id);
        s.setValue(u"name"_s, p.name);
        s.setValue(u"kind"_s, p.isLocal() ? u"local"_s : u"remote"_s);
        if (p.isLocal()) {
            s.setValue(u"endpoint"_s, p.endpoint);
        } else {
            s.setValue(u"host"_s, p.host);
            s.setValue(u"port"_s, p.port);
            s.setValue(u"certPin"_s, p.certPin.toHex());
            s.setValue(u"controllerId"_s, p.controllerId);
            bool kept = false;
            if (m_secrets && !p.token.isEmpty()) {
                kept = m_stored.value(p.id) == p.token
                       || m_secrets->write(secretKey(p.id),
                                           QCoreApplication::translate("ProfileStore",
                                                                       "Relvia: controller token for %1")
                                               .arg(p.name),
                                           p.token);
                if (kept)
                    m_stored.insert(p.id, p.token);
            }
            if (!kept && !p.token.isEmpty()) // empty: still in the keychain
                s.setValue(u"token"_s, p.token);
            s.setValue(u"pathMappings"_s, pathMappingsToJson(p.mappings));
        }
    }
    s.endArray();
    // Tokens of profiles that are gone.
    for (const QString &id : m_stored.keys()) {
        if (!find(id)) {
            m_secrets->remove(secretKey(id));
            m_stored.remove(id);
        }
    }
    s.setValue(u"defaultId"_s, m_defaultId);
    s.setValue(u"lastUsedId"_s, m_lastUsedId);
    s.setValue(u"localOffered"_s, m_localOffered);
    s.endGroup();
    s.sync();
#ifndef Q_OS_WIN
    // The file holds controller tokens: owner-only.
    if (!s.fileName().isEmpty())
        QFile::setPermissions(s.fileName(), QFile::ReadOwner | QFile::WriteOwner);
#endif
}

const ConnectionProfile *ProfileStore::find(const QString &id) const
{
    for (const ConnectionProfile &p : m_profiles)
        if (p.id == id)
            return &p;
    return nullptr;
}

bool ProfileStore::hasLocal() const
{
    for (const ConnectionProfile &p : m_profiles)
        if (p.isLocal())
            return true;
    return false;
}

void ProfileStore::upsert(const ConnectionProfile &p)
{
    if (!p.token.isEmpty())
        m_tokenStatus.remove(p.id); // paired again
    for (ConnectionProfile &existing : m_profiles) {
        if (existing.id == p.id) {
            existing = p;
            return;
        }
    }
    m_profiles.append(p);
}

void ProfileStore::remove(const QString &id)
{
    m_profiles.removeIf([&](const ConnectionProfile &p) { return p.id == id; });
    m_tokenStatus.remove(id);
    if (m_defaultId == id)
        m_defaultId.clear();
    if (m_lastUsedId == id)
        m_lastUsedId.clear();
}

const ConnectionProfile *ProfileStore::startupProfile() const
{
    if (const ConnectionProfile *p = find(m_lastUsedId))
        return p;
    if (const ConnectionProfile *p = find(m_defaultId))
        return p;
    return m_profiles.isEmpty() ? nullptr : &m_profiles.first();
}
