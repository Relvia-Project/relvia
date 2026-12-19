// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include <QObject>
#include <QStringList>

#include <memory>

class QLocalServer;
class QLockFile;

// Keeps one GUI per user. The first to start holds a lock file and
// listens on a local socket only this user can reach; a later one hands
// its arguments to it (so it can show its window) and exits.
class SingleInstance : public QObject
{
    Q_OBJECT

public:
    enum class Role {
        Primary,   // the first: carry on
        Forwarded, // another one is running and got our arguments: exit
        Failed,    // couldn't tell (no lock file, no answer): carry on
    };

    // name: a socket name, or on Unix an absolute socket path; the lock
    // file goes next to it (or in the temp folder).
    explicit SingleInstance(const QString &name, QObject *parent = nullptr);
    ~SingleInstance() override;

    // The name for this user's Relvia GUI: in the per-user runtime folder
    // on Unix, a per-user pipe name on Windows.
    static QString defaultName();

    // Becomes the primary instance, or hands arguments to the running one
    // (waiting up to timeoutMs for it to answer).
    Role start(const QStringList &arguments, int timeoutMs = 5000);
    // The lock file the running instance holds.
    QString lockFileName() const;

Q_SIGNALS:
    // Another launch handed us its arguments (the primary only).
    void activated(const QStringList &arguments);

private:
    void onConnection();
    bool forward(const QStringList &arguments, int timeoutMs);

    QString m_name;
    std::unique_ptr<QLockFile> m_lock;
    QLocalServer *m_server = nullptr;
};
