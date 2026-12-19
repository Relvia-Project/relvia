// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include <QList>
#include <QObject>
#include <QSet>
#include <QString>
#include <QTimer>

class TransfersService;

// Turns finished downloads into notices for the user: a folder download
// once, when the last of its files has finished, rather than once per
// file; and downloads finishing within a few seconds of each other
// together, rather than one by one.
class DownloadNotices : public QObject
{
    Q_OBJECT

public:
    // One finished download, or folder download.
    struct Item
    {
        qint64 downloadId = 0; // a single file
        qint64 groupId = 0;    // or a folder download
        QString name;
        QString path; // daemon-side: the file, or the folder
        int files = 1;
        int failed = 0; // of files (folder downloads)
    };

    explicit DownloadNotices(TransfersService *transfers, QObject *parent = nullptr);

    // How long to wait for more after the first (tests shorten it).
    void setDelay(int ms) { m_timer.setInterval(ms); }

Q_SIGNALS:
    // What finished since the last notice, in order.
    void finished(const QList<DownloadNotices::Item> &items);

private:
    void checkGroups();
    void add(const Item &item);
    void flush();

    TransfersService *m_transfers;
    // Folder downloads with a file finished since their last notice: once
    // none of their files is left to do, they're announced.
    QSet<qint64> m_groups;
    QTimer m_check;
    QList<Item> m_pending;
    QTimer m_timer;
};
