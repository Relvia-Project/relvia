// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include <QString>

#include <memory>

// Secrets (controller tokens) in the OS keychain: Windows Credential
// Manager, or the freedesktop Secret Service (GNOME Keyring, KWallet) on
// Linux. Calls block, for a few seconds at most if the keychain doesn't
// answer; on Linux, unlocking a locked keyring may show the desktop's
// password prompt, which is waited for (up to two minutes).
class SecretStore
{
public:
    // What reading a secret found.
    struct Secret
    {
        enum class Status {
            Found,
            NotFound,    // the keychain has no such secret
            Unavailable, // the keychain is locked, refused (a dismissed
                         // prompt) or not answering: it may be there
        };
        Status status = Status::NotFound;
        QString value; // when Found

        bool found() const { return status == Status::Found; }
    };

    virtual ~SecretStore() = default;

    // The platform's keychain, or nullptr if there is none (no Secret
    // Service running, or a build without D-Bus).
    static std::unique_ptr<SecretStore> system();

    // A short name for messages ("Windows Credential Manager").
    virtual QString name() const = 0;
    virtual Secret read(const QString &key) = 0;
    // label is what the keychain shows the user.
    virtual bool write(const QString &key, const QString &label, const QString &value) = 0;
    virtual void remove(const QString &key) = 0;
};
