// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include "client/FriendsService.h"

#include <QDialog>

class QLabel;
class QPushButton;

// One friend request in full, with what the requester and whoever
// introduced them wrote, to accept, reject or block.
class RequestDialog : public QDialog
{
    Q_OBJECT

public:
    RequestDialog(FriendsService *service, const FriendRequest &request, QWidget *parent = nullptr);

private:
    using Call = void (FriendsService::*)(const QString &, QObject *, FriendsService::Done);
    void answer(Call call);

    FriendsService *m_service;
    QString m_id;
    QList<QPushButton *> m_answers;
    QLabel *m_error;
};
