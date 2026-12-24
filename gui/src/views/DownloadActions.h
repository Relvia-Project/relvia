// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include "client/FileLists.h"

#include <QObject>

class FileActions;
class SharesService;
class TransfersService;
class QWidget;

// Download and Download To… for friends' files and folders (Browse and
// Search), and what we know about a file locally.
class DownloadActions : public QObject
{
    Q_OBJECT

public:
    DownloadActions(TransfersService *transfers, SharesService *shares, FileActions *files,
                    QObject *parent = nullptr);

    TransfersService *transfers() const { return m_transfers; }
    FileActions *files() const { return m_files; }

    struct File
    {
        QString friendId;
        QString hash;
        qint64 size = 0;
        QString name;
        LocalCopy have;
    };

    // How a friend's file stands for us.
    enum class State { None, Have, Downloading };
    struct Status
    {
        State state = State::None;
        QString localPath; // daemon path of our copy (Have)
        QString text;      // for a tooltip
        qint64 downloadId = 0;
    };
    Status status(const QString &hash, qint64 size, const LocalCopy &have) const;

    // Asks where to save (Download To…); anchor is the widget a menu
    // drops from (null: the cursor). Returns the daemon path, or empty.
    QString chooseFolder(QWidget *parent, QWidget *anchor = nullptr) const;
    // dir: daemon-side folder to save in; empty for the download folder.
    void downloadFiles(const QList<File> &files, QWidget *parent, const QString &dir = {});
    // path: folder within the share; empty for the whole share. onlyCopies:
    // just the files nobody else has, as Browse shows them.
    void downloadFolder(const QString &friendId, qint64 shareId, const QString &path,
                        QWidget *parent, const QString &dir = {}, bool onlyCopies = false);
    // Double-click on a file: show its download, offer our copy, or
    // download it.
    void activateFile(const File &file, QWidget *parent);
    // The daemon path of a file in one of our shares (empty: no such share).
    QString sharePath(const LocalCopy &copy) const;

Q_SIGNALS:
    void message(const QString &text);
    void showDownload(qint64 id);
    void showGroup(qint64 id);

private:
    bool connected(QWidget *parent) const;

    TransfersService *m_transfers;
    SharesService *m_shares;
    FileActions *m_files;
};
