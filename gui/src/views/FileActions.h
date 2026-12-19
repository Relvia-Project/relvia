// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include <QObject>

#include <optional>

class DaemonClient;
class MappingHealth;
class QWidget;

// Actions on daemon-side files through path mappings (§9a): Open, Show in
// Folder and Copy Daemon Path, plus choosing a daemon-side folder.
class FileActions : public QObject
{
    Q_OBJECT

public:
    FileActions(DaemonClient *client, MappingHealth *health, QObject *parent = nullptr);

    DaemonClient *client() const { return m_client; }

    // Where a daemon path is on this computer, if a mapping covers it.
    std::optional<QString> localPath(const QString &daemonPath) const;
    bool isMapped(const QString &daemonPath) const { return localPath(daemonPath).has_value(); }
    // Offer "Set Up Path Mapping…" for this path: a remote daemon and no
    // mapping covers it.
    bool canSetUpMapping(const QString &daemonPath) const;
    // Tooltip for a disabled Open/Show action.
    QString unmappedReason(const QString &daemonPath) const;

    // Opens a file or folder with its default application, after a warning
    // if it could run code (a program, script, installer or shortcut).
    void open(const QString &daemonPath, QWidget *parent);
    // Opens the file manager with the file selected.
    void showInFolder(const QString &daemonPath, QWidget *parent);
    void copyDaemonPath(const QString &daemonPath);

    // Asks for a folder on the daemon's machine: the native dialog for the
    // local daemon; for a remote one, a menu (at anchor) between its
    // folders and mapped folders here. Returns the daemon path, or empty.
    static QString chooseDaemonFolder(DaemonClient *client, QWidget *parent, QWidget *anchor,
                                      const QString &title, const QString &start = {});

    // Selects a local file in the system's file manager.
    static void revealLocal(const QString &localPath);

Q_SIGNALS:
    void pathMappingRequested(const QString &daemonPath);
    void message(const QString &text);

private:
    // Runs fn with the local path once the mapping covering daemonPath
    // looks right (or the user chooses to go ahead anyway).
    void withLocalPath(const QString &daemonPath, QWidget *parent, const QString &action,
                       std::function<void(const QString &local)> fn);

    DaemonClient *m_client;
    MappingHealth *m_health;
};
