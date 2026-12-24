// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include <QElapsedTimer>
#include <QList>
#include <QObject>
#include <QSet>
#include <QString>
#include <QTimer>

class DaemonClient;
class TransfersService;
struct Download;

// Tells once about each download that stopped because of a problem
// (Download::hasProblem): the disk is full, a folder can't be written to.
// It compares the list with what it told before, which is kept per
// connection profile, so what stopped while the app was closed is told when
// it connects, but not again at every start.
class DownloadProblems : public QObject
{
    Q_OBJECT

public:
    // A stopped download, or the stopped files of a folder download.
    struct Item
    {
        qint64 downloadId = 0; // a single file
        qint64 groupId = 0;    // or a folder download
        QString name;
        QString error; // of the first file
        int files = 1;
    };

    DownloadProblems(DaemonClient *client, TransfersService *transfers, QObject *parent = nullptr);

    // How long to wait for more after the first, and after a notice (tests
    // shorten them).
    void setDelays(int first, int quiet)
    {
        m_firstMs = first;
        m_quietMs = quiet;
    }

Q_SIGNALS:
    // What stopped since the last notice, in order.
    void stopped(const QList<DownloadProblems::Item> &items);
    // TransfersService::problemCount() changed.
    void countChanged();

private:
    void checkAll();
    void check(const Download &d);
    void updateCount();
    void flush();
    QString settingsKey() const;
    void load();
    void save();

    DaemonClient *m_client;
    TransfersService *m_transfers;
    int m_firstMs;
    int m_quietMs;
    QSet<qint64> m_told;
    QList<qint64> m_pending;
    QSet<qint64> m_pendingIds; // the same, for lookups
    QTimer m_timer;
    QElapsedTimer m_sinceNotice;
    int m_count = 0;
};
