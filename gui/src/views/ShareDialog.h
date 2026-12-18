// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include "client/Shares.h"

#include <QDialog>

class DaemonClient;
class FriendsService;
class SharesService;
class QCheckBox;
class QDialogButtonBox;
class QSpinBox;
class QLabel;
class QLineEdit;
class QListWidget;
class QPushButton;
class QRadioButton;

// Adds a share (no share given) or edits an existing one's name and
// visibility.
class ShareDialog : public QDialog
{
    Q_OBJECT

public:
    ShareDialog(DaemonClient *client, SharesService *shares, FriendsService *friends,
                const Share *existing, QWidget *parent = nullptr);

    void setPath(const QString &path);
    void accept() override;

private:
    void browse();
    void updateState();
    QStringList checkedFriends() const;

    DaemonClient *m_client;
    SharesService *m_shares;
    FriendsService *m_friends;
    qint64 m_id = 0;
    bool m_nameEdited = false;
    QLineEdit *m_path;
    QPushButton *m_browse;
    QLineEdit *m_name;
    QRadioButton *m_all;
    QRadioButton *m_some;
    QListWidget *m_friendList;
    QCheckBox *m_watch;
    QSpinBox *m_rescanHours;
    QLabel *m_error;
    QDialogButtonBox *m_buttons;
};
