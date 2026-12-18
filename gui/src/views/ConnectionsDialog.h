// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include <QDialog>

#include <functional>

class ProfileStore;
class QPushButton;
class QTreeWidget;

// "Manage Connections": lists the saved daemons and lets the user add,
// rename, remove and connect to them. Changes are saved immediately.
class ConnectionsDialog : public QDialog
{
    Q_OBJECT

public:
    ConnectionsDialog(ProfileStore *store, const QString &currentId, bool localDaemonAvailable,
                      QWidget *parent = nullptr);

    // The profile the user chose to connect to (empty if none).
    QString connectToId() const { return m_connectTo; }
    // Enables the Path Mappings… button; called with the selected profile.
    void setEditMappings(std::function<void(const QString &id)> fn);

Q_SIGNALS:
    void profilesChanged();

private:
    void reload(const QString &selectId = {});
    QString selectedId() const;
    void updateButtons();
    void addRemote();
    void addLocal();
    void renameSelected();
    void removeSelected();
    void connectSelected();

    ProfileStore *m_store;
    QString m_currentId;
    bool m_localAvailable;
    QString m_connectTo;
    std::function<void(const QString &)> m_editMappings;

    QTreeWidget *m_list;
    QPushButton *m_connect;
    QPushButton *m_addRemote;
    QPushButton *m_addLocal;
    QPushButton *m_rename;
    QPushButton *m_remove;
    QPushButton *m_mappings;
};
