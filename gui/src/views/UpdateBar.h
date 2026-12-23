// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include "client/Updates.h"

#include <QFrame>
#include <QSet>

class DaemonClient;
class QLabel;
class QPushButton;

// The bar at the top of the main window that says a newer Relvia is
// available (for this app, or for the daemon it controls), with Download…
// and Dismiss. Dismissing lasts for that version on that connection; a
// release that fixes a security problem comes back at the next start.
class UpdateBar : public QFrame
{
    Q_OBJECT

public:
    UpdateBar(DaemonClient *client, UpdateService *updates, QWidget *parent = nullptr);

    const UpdateNotice &notice() const { return m_notice; }

Q_SIGNALS:
    // A notice for a version not announced before on this connection:
    // worth a desktop notification.
    void newNotice(const UpdateNotice &notice);

protected:
    void changeEvent(QEvent *event) override;

private:
    void applyTint();
    void refresh();
    void dismiss();
    QString settingsKey(const char *name) const;
    bool isDismissed() const;

    DaemonClient *m_client;
    UpdateService *m_updates;
    QLabel *m_icon;
    QLabel *m_text;
    QPushButton *m_download;
    QPushButton *m_dismiss;
    UpdateNotice m_notice;
    // Security releases dismissed in this run only: profile + version.
    QSet<QString> m_dismissedNow;
};
