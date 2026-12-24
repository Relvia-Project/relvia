// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include <QDialog>

class FriendsService;
class QDialogButtonBox;
class QLabel;
class QLineEdit;
class QTreeWidget;

// The people our friends want to introduce us to: pick whom to send a
// friend request. The others are dropped from the list.
class SuggestionsDialog : public QDialog
{
    Q_OBJECT

public:
    explicit SuggestionsDialog(FriendsService *service, QWidget *parent = nullptr);

    void accept() override;

private:
    QStringList people(Qt::CheckState state) const;
    void updateState();
    void showError(const QString &message);

    FriendsService *m_service;
    QTreeWidget *m_list;
    QLineEdit *m_message;
    QLabel *m_error;
    QDialogButtonBox *m_buttons;
};
