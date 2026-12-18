// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include <QString>

#include <memory>
#include <optional>

// Secrets (controller tokens) in the OS keychain: Windows Credential
// Manager, or the freedesktop Secret Service (GNOME Keyring, KWallet) on
// Linux. Calls block; on Linux, unlocking a locked keyring may show the
// desktop's password prompt.
class SecretStore
{
public:
    virtual ~SecretStore() = default;

    // The platform's keychain, or nullptr if there is none (no Secret
    // Service running, or a build without D-Bus).
    static std::unique_ptr<SecretStore> system();

    // A short name for messages ("Windows Credential Manager").
    virtual QString name() const = 0;
    // nullopt if there's no such secret or it couldn't be read.
    virtual std::optional<QString> read(const QString &key) = 0;
    // label is what the keychain shows the user.
    virtual bool write(const QString &key, const QString &label, const QString &value) = 0;
    virtual void remove(const QString &key) = 0;
};
