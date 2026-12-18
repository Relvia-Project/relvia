// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include <QDialog>

class DaemonClient;
class QComboBox;
class QDialogButtonBox;
class QLabel;
class QLineEdit;
class QListWidget;
class QPushButton;

// Picks a folder on the daemon's machine through fs.roots and
// fs.listDirectory (used when the daemon is remote).
class RemoteFolderDialog : public QDialog
{
    Q_OBJECT

public:
    RemoteFolderDialog(DaemonClient *client, const QString &start, QWidget *parent = nullptr);

    QString selectedPath() const { return m_path; }

    // Convenience: returns the chosen daemon-side path, or empty if cancelled.
    static QString getFolder(DaemonClient *client, QWidget *parent, const QString &title,
                             const QString &start = {});

private:
    void loadRoots(const QString &start);
    void open(const QString &path);
    void openEntry();

    DaemonClient *m_client;
    QComboBox *m_roots;
    QLineEdit *m_pathEdit;
    QPushButton *m_up;
    QListWidget *m_list;
    QLabel *m_error;
    QDialogButtonBox *m_buttons;
    QString m_path;
    QString m_parent;
    quint64 m_request = 0;
};
