// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include "client/ConnectionProfile.h"

#include <QDialog>

class PairingSession;
class QDialogButtonBox;
class QLabel;
class QLineEdit;
class QProgressBar;
class QSpinBox;

// "Add Remote Daemon": pairs with a daemon on another computer and returns
// the resulting connection profile.
class PairDialog : public QDialog
{
    Q_OBJECT

public:
    explicit PairDialog(QWidget *parent = nullptr);

    // Re-pairs an existing profile: address prefilled, and the result keeps
    // the profile's id and name.
    void setExistingProfile(const ConnectionProfile &profile);

    // Valid after the dialog is accepted.
    ConnectionProfile profile() const { return m_result; }

private:
    void updateButtons();
    void startPairing();
    void setBusy(bool busy);
    void showError(const QString &message);

    PairingSession *m_session;
    QLineEdit *m_host;
    QSpinBox *m_port;
    QLineEdit *m_code;
    QLineEdit *m_name;
    QProgressBar *m_busy;
    QLabel *m_errorIcon;
    QLabel *m_message;
    QDialogButtonBox *m_buttons;
    QPushButton *m_pairButton;
    ConnectionProfile m_existing;
    ConnectionProfile m_result;
};
