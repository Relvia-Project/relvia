// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include <QDialog>

class DaemonClient;
class QLabel;

// Help ▸ Statistics: the connected daemon's overall transfer totals and
// highest speeds, kept up to date while open, the size of what everyone
// shares, and how much of ours no friend has. Those take the daemon a while
// with many files, so they are only calculated once, when the dialog opens.
class StatisticsDialog : public QDialog
{
    Q_OBJECT

public:
    explicit StatisticsDialog(DaemonClient *client, QWidget *parent = nullptr);

    // Whether the connected daemon keeps statistics (older ones don't).
    static bool isSupported(const DaemonClient *client);

Q_SIGNALS:
    // The link beside the files no friend has.
    void showOnlyCopies();

private:
    void refresh();
    void fetchNetworkSize();
    void fetchOnlyCopies();
    void clear(const QString &note);

    DaemonClient *m_client;
    QLabel *m_network;
    QLabel *m_files;
    QLabel *m_onlyCopies;
    QLabel *m_showOnlyCopies;
    QLabel *m_sent;
    QLabel *m_received;
    QLabel *m_relayed;
    QLabel *m_peakSent;
    QLabel *m_peakReceived;
    QLabel *m_note;
};
