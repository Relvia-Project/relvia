// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include <QDialog>

class FriendsService;
class QLabel;
class QPlainTextEdit;
class QPushButton;
class QTimer;

// Shows the user's friend code and fingerprint, with a Copy button, and
// lets them change the name friends see.
class MyCodeDialog : public QDialog
{
    Q_OBJECT

public:
    explicit MyCodeDialog(FriendsService *service, QWidget *parent = nullptr);

private:
    void update();
    void copy();
    void changeName();

    FriendsService *m_service;
    QLabel *m_name;
    QLabel *m_fingerprint;
    QPlainTextEdit *m_code;
    QLabel *m_addresses;
    QLabel *m_warningIcon;
    QLabel *m_warning;
    QPushButton *m_copy;
    QTimer *m_copiedTimer;
};
