// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include "client/Friends.h"

#include <QDialog>

class FriendsService;
class QDialogButtonBox;
class QLabel;
class QLineEdit;
class QPlainTextEdit;
class QPushButton;
class QTimer;
class QWidget;

// Paste a friend's code, check what it contains (name, fingerprint) and
// add them.
class AddFriendDialog : public QDialog
{
    Q_OBJECT

public:
    explicit AddFriendDialog(FriendsService *service, QWidget *parent = nullptr);

    void setCode(const QString &code);
    // The friend that was added (valid after accept()).
    QString addedId() const { return m_info.id; }

private:
    void validate();
    void showInfo(const FriendCodeInfo &info);
    void showProblem(const QString &text, bool warning = true);
    void add();

    FriendsService *m_service;
    QPlainTextEdit *m_code;
    QTimer *m_debounce;
    QLabel *m_statusIcon;
    QLabel *m_status;
    QWidget *m_details;
    QLabel *m_name;
    QLabel *m_fingerprint;
    QLabel *m_addresses;
    QLabel *m_note;
    QLineEdit *m_nickname;
    QDialogButtonBox *m_buttons;
    QPushButton *m_addButton;

    FriendCodeInfo m_info;
    bool m_valid = false;
    int m_requestSeq = 0;
};
