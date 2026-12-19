// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include "client/PathMapping.h"
#include "client/SecretStore.h"

#include <QByteArray>
#include <QHash>
#include <QList>
#include <QString>

#include <memory>

class QSettings;

// A daemon the GUI can connect to: the local one, or a paired remote one.
struct ConnectionProfile
{
    enum class Kind { Local, Remote };

    static constexpr quint16 DefaultRemotePort = 47531;

    QString id;
    QString name;
    Kind kind = Kind::Local;

    // Local: control endpoint; empty means the platform default.
    QString endpoint;

    // Remote.
    QString host;
    quint16 port = DefaultRemotePort;
    QByteArray certPin; // SHA-256 of the daemon's certificate
    QString controllerId;
    QString token;
    // Remote: where the daemon's folders are mounted here (§9a).
    QList<PathMapping> mappings;

    bool isLocal() const { return kind == Kind::Local; }
    bool isValid() const;
    // Where it connects to, for display: "relvia-drakia" or "nas:47531".
    QString target() const;

    static ConnectionProfile makeLocal(const QString &endpoint = {});
    static QString newId();
};

// Persists connection profiles in QSettings (group "connections").
//
// Tokens are stored here too. On Windows QSettings uses the per-user
// registry; on Linux the settings file is made readable by the owner only.
class ProfileStore
{
public:
    // Uses `settings` if given (tests), else the application's QSettings
    // and the OS keychain for controller tokens. Tests may pass their own
    // secret store.
    explicit ProfileStore(QSettings *settings = nullptr);
    ProfileStore(QSettings *settings, std::unique_ptr<SecretStore> secrets);
    ~ProfileStore();

    // Where controller tokens are kept: the keychain's name, or empty for
    // the settings file.
    QString secretStoreName() const;

    void load();
    void save();

    // Whether a remote profile's token could be read: Found if it has one;
    // else the keychain has none for it (NotFound) or couldn't be read
    // (Unavailable: locked, a dismissed prompt, no keychain running yet).
    SecretStore::Secret::Status tokenStatus(const QString &id) const;
    // Reads a remote profile's token from the keychain again (after
    // Unavailable). Returns whether the profile has one now.
    bool reloadToken(const QString &id);

    const QList<ConnectionProfile> &profiles() const { return m_profiles; }
    bool isEmpty() const { return m_profiles.isEmpty(); }
    const ConnectionProfile *find(const QString &id) const;
    bool hasLocal() const;

    // Adds or replaces (by id).
    void upsert(const ConnectionProfile &p);
    void remove(const QString &id);

    QString defaultId() const { return m_defaultId; }
    void setDefaultId(const QString &id) { m_defaultId = id; }
    QString lastUsedId() const { return m_lastUsedId; }
    void setLastUsedId(const QString &id) { m_lastUsedId = id; }

    // Whether a local profile was ever created automatically; if the user
    // removed it, don't add it back.
    bool localOffered() const { return m_localOffered; }
    void setLocalOffered(bool v) { m_localOffered = v; }

    // The profile to open at startup: last used, else default, else first.
    // Returns nullptr if there are none.
    const ConnectionProfile *startupProfile() const;

private:
    static QString secretKey(const QString &profileId);
    // Fills in p's token from the keychain, noting why if there's none.
    void readToken(ConnectionProfile &p);

    QSettings *m_settings;
    bool m_ownsSettings;
    std::unique_ptr<SecretStore> m_secrets;
    // Whether m_secrets is the OS keychain (and may be opened later, once
    // it's running).
    bool m_systemSecrets;
    // Remote profiles without a token, and why.
    QHash<QString, SecretStore::Secret::Status> m_tokenStatus;
    // Tokens as the keychain has them (profile id → token), so saving only
    // writes changes.
    QHash<QString, QString> m_stored;
    QList<ConnectionProfile> m_profiles;
    QString m_defaultId;
    QString m_lastUsedId;
    bool m_localOffered = false;
};
