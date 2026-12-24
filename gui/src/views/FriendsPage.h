// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include "client/FriendsService.h"

#include <QWidget>

class FriendsModel;
class QAction;
class QGroupBox;
class QLabel;
class QPlainTextEdit;
class QPushButton;
class QSortFilterProxyModel;
class QStackedWidget;
class QTreeView;
class QTreeWidget;

// The Friends page: the friend list with online status, pending friend
// requests, and the actions on them.
class FriendsPage : public QWidget
{
    Q_OBJECT

public:
    FriendsPage(FriendsService *service, QWidget *parent = nullptr);

    void addFriend();
    void showMyCode();

Q_SIGNALS:
    void browseRequested(const QString &friendId);

protected:
    bool eventFilter(QObject *watched, QEvent *event) override;

private:
    void updateRequests();
    void updateSuggestions();
    void updateRequestTexts();
    void sizeRequestTexts();
    // What came with a request, as lines ("" if nothing).
    QString requestText(const FriendRequest &r) const;
    void updateEmptyState();
    void updateActions();
    void selectPending();
    QString currentId() const;
    QString currentName() const;
    void renameSelected();
    void limitsSelected();
    void removeSelected();
    void blockSelected();
    void copyFingerprint();
    void introduceSelected();
    void reviewSuggestions();
    void dismissSuggestions();
    QStringList selectedRequestIds() const;
    // Calls start for each selected request, and shows what (with the first
    // error) if any failed.
    using RequestCall = void (FriendsService::*)(const QString &, QObject *, FriendsService::Done);
    void forSelectedRequests(RequestCall start, const QString &what);
    void acceptRequest();
    void rejectRequest();
    void rejectAllRequests();
    void blockRequest();
    void showError(const QString &what, const QString &message);

    FriendsService *m_service;
    FriendsModel *m_model;
    QSortFilterProxyModel *m_proxy;

    QGroupBox *m_suggestionsBox;
    QLabel *m_suggestionsLabel;

    QGroupBox *m_requestsBox;
    QLabel *m_requestsLabel;
    QTreeWidget *m_requests;
    QPlainTextEdit *m_requestTexts; // what came with the selected request
    QPushButton *m_accept;
    QPushButton *m_reject;
    QPushButton *m_blockRequest;
    QPushButton *m_rejectAll;

    QStackedWidget *m_listStack;
    QTreeView *m_view;
    QWidget *m_empty;

    QAction *m_renameAction;
    QAction *m_removeAction;
    QAction *m_blockAction;
    QAction *m_copyFingerprintAction;
    QAction *m_browseAction;
    QAction *m_limitsAction;
    QAction *m_introduceAction;
    QPushButton *m_rename;
    QPushButton *m_remove;
    QPushButton *m_block;

    QString m_selectAfterReset; // friend to select once the list contains it
};
