// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include <QDialog>

// First run with no connection configured: choose between running the
// daemon on this computer (if installed) and controlling a remote one.
class WelcomeDialog : public QDialog
{
    Q_OBJECT

public:
    enum class Choice { None, ThisComputer, RemoteDaemon };

    explicit WelcomeDialog(bool localDaemonAvailable, QWidget *parent = nullptr);
    Choice choice() const { return m_choice; }

private:
    Choice m_choice = Choice::None;
};
