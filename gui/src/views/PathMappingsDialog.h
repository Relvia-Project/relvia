// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include "client/ConnectionProfile.h"

#include <QDialog>

class DaemonClient;
class QLabel;
class QPushButton;
class QTableWidget;

// Edits a remote profile's path mappings: daemon folder → local folder
// rules, with folder pickers for both sides and Test mapping. Browsing the
// daemon side and testing need `client` to be connected to that profile.
class PathMappingsDialog : public QDialog
{
    Q_OBJECT

public:
    PathMappingsDialog(DaemonClient *client, const ConnectionProfile &profile,
                       QWidget *parent = nullptr);

    QList<PathMapping> mappings() const;
    // Adds a row pre-filled with this daemon path (Set up path mapping…).
    void addSuggested(const QString &daemonPath);

private:
    enum Column { DaemonCol, LocalCol, ResultCol };
    void addRow(const PathMapping &m);
    void moveRow(int delta);
    void browseDaemon();
    void browseLocal();
    void testRow(int row);
    void updateButtons();
    bool canUseDaemon() const;

    DaemonClient *m_client;
    ConnectionProfile m_profile;
    QTableWidget *m_table;
    QLabel *m_detail;
    QPushButton *m_add;
    QPushButton *m_remove;
    QPushButton *m_up;
    QPushButton *m_down;
    QPushButton *m_browseDaemon;
    QPushButton *m_browseLocal;
    QPushButton *m_test;
};
