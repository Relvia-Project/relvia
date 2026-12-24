// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include <QDialog>

class FriendsService;
class QDialogButtonBox;
class QLabel;
class QLineEdit;
class QListWidget;
class QPushButton;

// Picks which of our friends to introduce a friend to. That friend then
// chooses whom of them to send a friend request.
class IntroduceDialog : public QDialog
{
    Q_OBJECT

public:
    IntroduceDialog(FriendsService *service, const QString &friendId, QWidget *parent = nullptr);

    // True (after accept()) if the friend is offline and gets the
    // introduction when they next connect.
    bool isQueued() const { return m_queued; }

    void accept() override;

private:
    QStringList checkedFriends() const;
    void updateState();
    void toggleAll();

    FriendsService *m_service;
    QString m_friendId;
    QListWidget *m_list;
    QPushButton *m_all;
    QLineEdit *m_note;
    QLabel *m_error;
    QDialogButtonBox *m_buttons;
    bool m_queued = false;
};
