// SPDX-License-Identifier: GPL-3.0-or-later
#include "views/FriendsPage.h"

#include "client/FriendsService.h"
#include "models/FriendsModel.h"
#include "views/AddFriendDialog.h"
#include "views/IntroduceDialog.h"
#include "views/LeftEdgeResize.h"
#include "views/MyCodeDialog.h"
#include "views/SuggestionsDialog.h"
#include "views/UiHelpers.h"

#include <QAction>
#include <QApplication>
#include <QClipboard>
#include <QDialog>
#include <QDialogButtonBox>
#include <QFormLayout>
#include <QGroupBox>
#include <QHBoxLayout>
#include <QHeaderView>
#include <QInputDialog>
#include <QLabel>
#include <QLocale>
#include <QMenu>
#include <QPlainTextEdit>
#include <QResizeEvent>
#include <QTextDocument>
#include <QMessageBox>
#include <QPushButton>
#include <QSortFilterProxyModel>
#include <QSpinBox>
#include <QStackedWidget>
#include <QTreeView>
#include <QTreeWidget>
#include <QVBoxLayout>

#include <algorithm>
#include <cmath>
#include <memory>

FriendsPage::FriendsPage(FriendsService *service, QWidget *parent)
    : QWidget(parent)
    , m_service(service)
    , m_model(new FriendsModel(service, this))
    , m_proxy(new QSortFilterProxyModel(this))
    , m_suggestionsBox(new QGroupBox(tr("Introductions"), this))
    , m_suggestionsLabel(new QLabel(this))
    , m_requestsBox(new QGroupBox(tr("Friend requests"), this))
    , m_requestsLabel(new QLabel(this))
    , m_requests(new QTreeWidget(this))
    , m_requestTexts(new QPlainTextEdit(this))
    , m_accept(new QPushButton(tr("&Accept"), this))
    , m_reject(new QPushButton(tr("Re&ject"), this))
    , m_blockRequest(new QPushButton(tr("B&lock"), this))
    , m_rejectAll(new QPushButton(tr("Rejec&t All…"), this))
    , m_listStack(new QStackedWidget(this))
    , m_view(new QTreeView(this))
    , m_empty(new QWidget(this))
    , m_rename(new QPushButton(tr("Re&name…"), this))
    , m_remove(new QPushButton(tr("&Remove…"), this))
    , m_block(new QPushButton(tr("&Block…"), this))
{
    // --- Header ---------------------------------------------------------
    auto *add = new QPushButton(Ui::themeIcon(QIcon::ThemeIcon::ContactNew), tr("A&dd Friend…"), this);
    add->setToolTip(tr("Add a friend from the friend code they sent you"));
    auto *myCode = new QPushButton(tr("My Friend &Code…"), this);
    myCode->setToolTip(tr("Show the code to send to friends"));
    connect(add, &QPushButton::clicked, this, &FriendsPage::addFriend);
    connect(myCode, &QPushButton::clicked, this, &FriendsPage::showMyCode);
    auto *top = new QHBoxLayout;
    top->addStretch();
    top->addWidget(add);
    top->addWidget(myCode);

    // --- Introductions --------------------------------------------------
    m_suggestionsLabel->setObjectName(QStringLiteral("suggestionsText"));
    m_suggestionsLabel->setTextFormat(Qt::PlainText);
    m_suggestionsLabel->setWordWrap(true);
    auto *review = new QPushButton(tr("Re&view…"), this);
    review->setToolTip(tr("See who they are, and choose whom to send a friend request"));
    auto *dismiss = new QPushButton(tr("Dis&miss"), this);
    dismiss->setToolTip(tr("Drop these introductions. Nobody is told."));
    connect(review, &QPushButton::clicked, this, &FriendsPage::reviewSuggestions);
    connect(dismiss, &QPushButton::clicked, this, &FriendsPage::dismissSuggestions);
    auto *suggestionsLayout = new QHBoxLayout(m_suggestionsBox);
    suggestionsLayout->addWidget(m_suggestionsLabel, 1);
    suggestionsLayout->addWidget(review);
    suggestionsLayout->addWidget(dismiss);
    m_suggestionsBox->hide();

    // --- Requests -------------------------------------------------------
    m_requestsLabel->setWordWrap(true);
    m_requests->setHeaderLabels({tr("Name"), tr("Fingerprint"), tr("From"), tr("Received")});
    m_requests->setRootIsDecorated(false);
    m_requests->setUniformRowHeights(true);
    m_requests->setAllColumnsShowFocus(true);
    m_requests->setSelectionMode(QAbstractItemView::ExtendedSelection);
    m_requests->header()->setStretchLastSection(false);
    m_requests->header()->setSectionResizeMode(0, QHeaderView::Stretch);
    m_requests->header()->resizeSection(1, 190);
    m_requests->header()->resizeSection(2, 160);
    m_requests->header()->resizeSection(3, 150);
    LeftEdgeResize::install(m_requests->header());
    m_requests->setVerticalScrollBarPolicy(Qt::ScrollBarAsNeeded);
    m_requests->setAccessibleName(tr("Friend requests"));
    connect(m_requests, &QTreeWidget::itemSelectionChanged, this, &FriendsPage::updateActions);
    connect(m_requests, &QTreeWidget::itemSelectionChanged, this, &FriendsPage::updateRequestTexts);
    m_requestTexts->setObjectName(QStringLiteral("requestTexts"));
    m_requestTexts->setAccessibleName(tr("Messages with the selected request"));
    m_requestTexts->setReadOnly(true);
    m_requestTexts->setTabChangesFocus(true);
    m_requestTexts->setFrameShape(QFrame::NoFrame);
    m_requestTexts->document()->setDocumentMargin(0);
    // Looks like a label: no background of its own.
    QPalette textsPalette = m_requestTexts->palette();
    textsPalette.setColor(QPalette::Base, Qt::transparent);
    m_requestTexts->setPalette(textsPalette);
    m_requestTexts->installEventFilter(this);
    connect(m_accept, &QPushButton::clicked, this, &FriendsPage::acceptRequest);
    connect(m_reject, &QPushButton::clicked, this, &FriendsPage::rejectRequest);
    connect(m_blockRequest, &QPushButton::clicked, this, &FriendsPage::blockRequest);
    connect(m_rejectAll, &QPushButton::clicked, this, &FriendsPage::rejectAllRequests);
    m_accept->setToolTip(tr("Add the selected people as friends and connect"));
    m_reject->setToolTip(tr("Discard the selected requests. They can ask again later."));
    m_blockRequest->setToolTip(tr("Discard the selected requests and ignore any future ones from them"));

    auto *requestButtons = new QHBoxLayout;
    requestButtons->addWidget(m_accept);
    requestButtons->addWidget(m_reject);
    requestButtons->addWidget(m_blockRequest);
    requestButtons->addStretch();
    requestButtons->addWidget(m_rejectAll);
    auto *requestsLayout = new QVBoxLayout(m_requestsBox);
    requestsLayout->addWidget(m_requestsLabel);
    requestsLayout->addWidget(m_requests);
    requestsLayout->addWidget(m_requestTexts);
    requestsLayout->addLayout(requestButtons);
    m_requestsBox->hide();

    // --- Friend list ----------------------------------------------------
    m_proxy->setSourceModel(m_model);
    m_proxy->setSortRole(FriendsModel::SortRole);
    m_view->setModel(m_proxy);
    // A new name for the saved column widths since the name took the spare
    // width from the status, which the widths saved before would bring back.
    m_view->setObjectName(QStringLiteral("friendsList"));
    m_view->setRootIsDecorated(false);
    m_view->setUniformRowHeights(true);
    m_view->setAllColumnsShowFocus(true);
    m_view->setSortingEnabled(true);
    m_view->sortByColumn(FriendsModel::NameColumn, Qt::AscendingOrder);
    m_view->setSelectionMode(QAbstractItemView::SingleSelection);
    m_view->setContextMenuPolicy(Qt::CustomContextMenu);
    m_view->setAccessibleName(tr("Friends"));
    QHeaderView *hdr = m_view->header();
    hdr->setStretchLastSection(false);
    hdr->setSectionResizeMode(FriendsModel::NameColumn, QHeaderView::Stretch);
    hdr->resizeSection(FriendsModel::StatusColumn, 150);
    hdr->resizeSection(FriendsModel::SharedColumn, 140);
    hdr->resizeSection(FriendsModel::LatencyColumn, 65);
    hdr->resizeSection(FriendsModel::ReachColumn, 120);
    hdr->resizeSection(FriendsModel::AddressColumn, 150);
    hdr->resizeSection(FriendsModel::FingerprintColumn, 170);
    LeftEdgeResize::install(hdr);
    connect(m_view->selectionModel(), &QItemSelectionModel::selectionChanged, this,
            &FriendsPage::updateActions);

    m_renameAction = new QAction(tr("Re&name…"), this);
    m_renameAction->setShortcut(Qt::Key_F2);
    m_renameAction->setShortcutContext(Qt::WidgetWithChildrenShortcut);
    m_removeAction = new QAction(Ui::themeIcon(QIcon::ThemeIcon::EditDelete), tr("&Remove…"), this);
    m_removeAction->setShortcut(QKeySequence::Delete);
    m_removeAction->setShortcutContext(Qt::WidgetWithChildrenShortcut);
    m_blockAction = new QAction(tr("&Block…"), this);
    m_copyFingerprintAction = new QAction(Ui::themeIcon(QIcon::ThemeIcon::EditCopy),
                                          tr("&Copy Fingerprint"), this);
    m_browseAction = new QAction(Ui::themeIcon(QIcon::ThemeIcon::FolderOpen), tr("&Browse Files"), this);
    connect(m_browseAction, &QAction::triggered, this, [this] {
        if (const QString id = currentId(); !id.isEmpty())
            Q_EMIT browseRequested(id);
    });
    connect(m_view, &QTreeView::doubleClicked, m_browseAction, &QAction::trigger);
    m_view->addAction(m_renameAction);
    m_view->addAction(m_removeAction);
    connect(m_renameAction, &QAction::triggered, this, &FriendsPage::renameSelected);
    m_limitsAction = new QAction(tr("Speed &Limits…"), this);
    m_introduceAction = new QAction(tr("&Introduce To…"), this);
    connect(m_introduceAction, &QAction::triggered, this, &FriendsPage::introduceSelected);
    connect(m_limitsAction, &QAction::triggered, this, &FriendsPage::limitsSelected);
    connect(m_removeAction, &QAction::triggered, this, &FriendsPage::removeSelected);
    connect(m_blockAction, &QAction::triggered, this, &FriendsPage::blockSelected);
    connect(m_copyFingerprintAction, &QAction::triggered, this, &FriendsPage::copyFingerprint);
    connect(m_rename, &QPushButton::clicked, this, &FriendsPage::renameSelected);
    connect(m_remove, &QPushButton::clicked, this, &FriendsPage::removeSelected);
    connect(m_block, &QPushButton::clicked, this, &FriendsPage::blockSelected);
    connect(m_view, &QTreeView::customContextMenuRequested, this, [this](const QPoint &pos) {
        if (!m_view->indexAt(pos).isValid())
            return;
        QMenu menu(this);
        menu.setToolTipsVisible(true);
        menu.addAction(m_browseAction);
        menu.setDefaultAction(m_browseAction);
        menu.addAction(m_introduceAction);
        menu.addSeparator();
        menu.addAction(m_renameAction);
        menu.addAction(m_limitsAction);
        menu.addAction(m_copyFingerprintAction);
        menu.addSeparator();
        menu.addAction(m_removeAction);
        menu.addAction(m_blockAction);
        menu.exec(m_view->viewport()->mapToGlobal(pos));
    });

    // Empty state.
    auto *emptyTitle = new QLabel(tr("No friends yet"), m_empty);
    Ui::makeHeading(emptyTitle, 1.2);
    auto *emptyText = new QLabel(
        tr("Relvia shares files only with people you add. Send each other your friend codes "
           "(My Friend Code), and both add the other's (Add Friend). If your friend can already "
           "reach you, one of you is enough: the other gets a friend request."),
        m_empty);
    Ui::makeSecondary(emptyText);
    emptyText->setAlignment(Qt::AlignCenter);
    Ui::fixWrappedLabelWidth(emptyText, 380);
    auto *emptyLayout = new QVBoxLayout(m_empty);
    emptyLayout->addStretch(1);
    emptyLayout->addWidget(emptyTitle, 0, Qt::AlignHCenter);
    emptyLayout->addWidget(emptyText, 0, Qt::AlignHCenter);
    emptyLayout->addStretch(2);

    m_listStack->addWidget(m_view);
    m_listStack->addWidget(m_empty);

    auto *listButtons = new QHBoxLayout;
    listButtons->addWidget(m_rename);
    listButtons->addWidget(m_remove);
    listButtons->addWidget(m_block);
    listButtons->addStretch();

    auto *layout = new QVBoxLayout(this);
    layout->addLayout(top);
    layout->addWidget(m_suggestionsBox);
    layout->addWidget(m_requestsBox);
    layout->addWidget(m_listStack, 1);
    layout->addLayout(listButtons);

    connect(m_service, &FriendsService::requestsChanged, this, &FriendsPage::updateRequests);
    connect(m_service, &FriendsService::suggestionsChanged, this, &FriendsPage::updateSuggestions);
    // The friends' names.
    connect(m_service, &FriendsService::friendsReset, this, &FriendsPage::updateSuggestions);
    connect(m_service, &FriendsService::friendsReset, this, &FriendsPage::updateEmptyState);
    connect(m_service, &FriendsService::loadedChanged, this, &FriendsPage::updateEmptyState);
    connect(m_model, &QAbstractItemModel::dataChanged, this, &FriendsPage::updateActions);
    updateRequests();
    updateSuggestions();
    updateEmptyState();
    updateActions();
}

void FriendsPage::addFriend()
{
    AddFriendDialog dlg(m_service, this);
    if (dlg.exec() != QDialog::Accepted)
        return;
    // Select the new friend once the list has it.
    m_selectAfterReset = dlg.addedId();
    selectPending();
}

void FriendsPage::selectPending()
{
    if (m_selectAfterReset.isEmpty())
        return;
    const int row = m_model->rowOf(m_selectAfterReset);
    if (row < 0)
        return;
    m_view->setCurrentIndex(m_proxy->mapFromSource(m_model->index(row, 0)));
    m_selectAfterReset.clear();
}

void FriendsPage::showMyCode()
{
    MyCodeDialog dlg(m_service, this);
    dlg.exec();
}

void FriendsPage::updateEmptyState()
{
    const bool empty = m_service->isLoaded() && m_service->friends().isEmpty();
    m_listStack->setCurrentWidget(empty ? m_empty : static_cast<QWidget *>(m_view));
    m_rename->setVisible(!empty);
    m_remove->setVisible(!empty);
    m_block->setVisible(!empty);
    selectPending();
}

void FriendsPage::updateRequests()
{
    const QStringList selected = selectedRequestIds();
    const QTreeWidgetItem *old = m_requests->currentItem();
    const QString current = old ? old->data(0, Qt::UserRole).toString() : QString();
    const QList<FriendRequest> &reqs = m_service->requests();
    m_requests->clear();
    for (const FriendRequest &r : reqs) {
        auto *item = new QTreeWidgetItem(m_requests);
        item->setData(0, Qt::UserRole, r.id);
        item->setText(0, r.displayName());
        item->setText(1, r.fingerprint);
        item->setFont(1, Ui::monospaceFont());
        const Friend *via = r.via.isEmpty() ? nullptr : m_service->findFriend(r.via);
        item->setText(2, FriendsModel::requestFromText(r, via));
        item->setToolTip(2, FriendsModel::requestFromToolTip(r, via));
        item->setText(3, QLocale().toString(r.receivedAt.toLocalTime(), QLocale::ShortFormat));
        if (r.id == current)
            m_requests->setCurrentItem(item, 0, QItemSelectionModel::NoUpdate);
        item->setSelected(selected.contains(r.id));
    }
    if (m_requests->selectedItems().isEmpty() && m_requests->topLevelItemCount() > 0)
        m_requests->setCurrentItem(m_requests->topLevelItem(0));
    m_requestsLabel->setText(
        tr("These people added you and want to connect. Only accept people you know, or "
           "whom a friend you trust introduced. If a name looks familiar but you're not sure, ask "
           "them for their fingerprint."));
    m_requestsBox->setTitle(tr("Friend requests (%1)").arg(reqs.size()));
    // Show up to four rows without wasting space on one.
    const int rowH = m_requests->sizeHintForRow(0) > 0 ? m_requests->sizeHintForRow(0)
                                                       : fontMetrics().height() + 8;
    const int rows = std::clamp(int(reqs.size()), 1, 4);
    m_requests->setFixedHeight(m_requests->header()->sizeHint().height() + rows * rowH
                               + 2 * m_requests->frameWidth() + 2);
    m_requestsBox->setVisible(!reqs.isEmpty());
    updateRequestTexts();
    sizeRequestTexts();
    updateActions();
}

QString FriendsPage::requestText(const FriendRequest &r) const
{
    QStringList lines;
    if (!r.message.isEmpty())
        lines.append(tr("%1 writes: %2").arg(r.displayName(), r.message));
    if (!r.note.isEmpty())
        lines.append(tr("%1 writes: %2").arg(m_service->nameOf(r.via), r.note));
    return lines.join(u'\n');
}

void FriendsPage::updateRequestTexts()
{
    QString text;
    // With several selected, those of the one clicked last.
    const QTreeWidgetItem *item = m_requests->currentItem();
    const QString id = item && item->isSelected() ? item->data(0, Qt::UserRole).toString() : QString();
    for (const FriendRequest &r : m_service->requests()) {
        if (r.id == id)
            text = requestText(r);
    }
    m_requestTexts->setPlaceholderText(id.isEmpty() ? QString() : tr("No message"));
    // Requests are repeated every minute: don't lose a selection or the
    // scroll position over it.
    if (m_requestTexts->toPlainText() != text)
        m_requestTexts->setPlainText(text);
}

// Makes the texts' area fit the longest of all requests, up to a few lines,
// so that nothing moves when another one is selected. It's hidden only if no
// request came with any.
void FriendsPage::sizeRequestTexts()
{
    constexpr int MaxLines = 5;
    QTextDocument doc;
    doc.setDocumentMargin(0);
    doc.setDefaultFont(m_requestTexts->font());
    QTextOption option;
    option.setWrapMode(QTextOption::WrapAtWordBoundaryOrAnywhere);
    doc.setDefaultTextOption(option);
    doc.setTextWidth(m_requestTexts->width());
    qreal height = 0;
    for (const FriendRequest &r : m_service->requests()) {
        const QString text = requestText(r);
        if (text.isEmpty())
            continue;
        doc.setPlainText(text);
        height = std::max(height, doc.size().height());
    }
    const int line = m_requestTexts->fontMetrics().lineSpacing();
    m_requestTexts->setFixedHeight(std::clamp(int(std::ceil(height)) + 2, line + 2, MaxLines * line + 2));
    m_requestTexts->setVisible(height > 0);
}

bool FriendsPage::eventFilter(QObject *watched, QEvent *event)
{
    if (watched == m_requestTexts
        && ((event->type() == QEvent::Resize
             && static_cast<QResizeEvent *>(event)->oldSize().width() != m_requestTexts->width())
            || event->type() == QEvent::FontChange))
        sizeRequestTexts();
    return QWidget::eventFilter(watched, event);
}

void FriendsPage::updateSuggestions()
{
    m_suggestionsLabel->setText(m_service->suggestionsText());
    m_suggestionsBox->setVisible(!m_service->suggestions().isEmpty());
}

void FriendsPage::reviewSuggestions()
{
    SuggestionsDialog(m_service, this).exec();
}

void FriendsPage::dismissSuggestions()
{
    QStringList ids;
    for (const Suggestion &s : m_service->suggestions())
        ids.append(s.id);
    m_service->dismissSuggestions(ids, this, [this](const RpcError *e) {
        if (e)
            showError(tr("Couldn't dismiss the introductions."), e->message);
    });
}

void FriendsPage::introduceSelected()
{
    const QString name = currentName();
    IntroduceDialog dlg(m_service, currentId(), this);
    if (dlg.exec() != QDialog::Accepted || !dlg.isQueued())
        return;
    QMessageBox box(QMessageBox::Information, tr("Introduce Friends"),
                    tr("%1 is offline.").arg(name), QMessageBox::Ok, this);
    box.setTextFormat(Qt::PlainText);
    box.setInformativeText(tr("They get your introduction when they next connect to you."));
    box.exec();
}

void FriendsPage::updateActions()
{
    const bool hasFriend = !currentId().isEmpty();
    for (QAction *a : {m_browseAction, m_renameAction, m_limitsAction, m_removeAction, m_blockAction,
                       m_copyFingerprintAction})
        a->setEnabled(hasFriend);
    const bool canIntroduce = m_service->canIntroduce();
    const bool hasOthers = canIntroduce && !m_service->introducible(currentId()).isEmpty();
    m_introduceAction->setEnabled(hasOthers);
    m_introduceAction->setToolTip(
        !canIntroduce ? tr("Needs a newer version of the Relvia daemon")
        : !hasOthers  ? tr("You can introduce friends to each other once you've been connected to both")
                      : tr("Suggest other friends of yours to them"));
    m_rename->setEnabled(hasFriend);
    m_remove->setEnabled(hasFriend);
    m_block->setEnabled(hasFriend);

    const bool hasRequest = !m_requests->selectedItems().isEmpty();
    m_accept->setEnabled(hasRequest);
    m_reject->setEnabled(hasRequest);
    m_blockRequest->setEnabled(hasRequest);

    const bool canRejectAll = m_service->canRejectAll();
    m_rejectAll->setEnabled(canRejectAll && !m_service->requests().isEmpty());
    m_rejectAll->setToolTip(canRejectAll ? tr("Discard every request in the list")
                                         : tr("Needs a newer version of the Relvia daemon"));
}

QString FriendsPage::currentId() const
{
    const QModelIndexList rows = m_view->selectionModel()->selectedRows();
    if (rows.isEmpty())
        return {};
    return rows.first().data(FriendsModel::IdRole).toString();
}

QString FriendsPage::currentName() const
{
    const Friend *f = m_service->findFriend(currentId());
    return f ? f->displayName() : QString();
}

void FriendsPage::renameSelected()
{
    const Friend *f = m_service->findFriend(currentId());
    if (!f)
        return;
    const QString id = f->id;
    bool ok = false;
    const QString nick = QInputDialog::getText(
        this, tr("Rename Friend"),
        tr("Your name for this friend (they call themselves \"%1\"). Leave empty to use "
           "theirs:")
            .arg(f->name),
        QLineEdit::Normal, f->nickname, &ok);
    if (!ok)
        return;
    m_service->renameFriend(id, nick, this, [this](const RpcError *e) {
        if (e)
            showError(tr("Couldn't rename the friend."), e->message);
    });
}

void FriendsPage::limitsSelected()
{
    const Friend *f = m_service->findFriend(currentId());
    if (!f)
        return;
    const QString id = f->id;
    QDialog dialog(this);
    dialog.setWindowTitle(tr("Speed Limits for %1").arg(f->displayName()));
    QSpinBox *up = Ui::limitSpinBox(&dialog);
    QSpinBox *down = Ui::limitSpinBox(&dialog);
    Ui::setLimitValue(up, f->uploadLimit);
    Ui::setLimitValue(down, f->downloadLimit);
    auto *help = new QLabel(tr("These apply to this friend only, on top of the overall limits in "
                               "Settings."),
                            &dialog);
    help->setWordWrap(true);
    Ui::makeSecondary(help);
    auto *form = new QFormLayout;
    auto *upLabel = new QLabel(tr("&Upload to them:"), &dialog);
    upLabel->setBuddy(up);
    auto *downLabel = new QLabel(tr("&Download from them:"), &dialog);
    downLabel->setBuddy(down);
    form->addRow(upLabel, up);
    form->addRow(downLabel, down);
    auto *buttons = new QDialogButtonBox(QDialogButtonBox::Ok | QDialogButtonBox::Cancel, &dialog);
    connect(buttons, &QDialogButtonBox::accepted, &dialog, &QDialog::accept);
    connect(buttons, &QDialogButtonBox::rejected, &dialog, &QDialog::reject);
    auto *layout = new QVBoxLayout(&dialog);
    layout->addLayout(form);
    layout->addWidget(help);
    layout->addWidget(buttons);
    if (dialog.exec() != QDialog::Accepted)
        return;
    m_service->setLimits(id, Ui::limitValue(up), Ui::limitValue(down), this, [this](const RpcError *e) {
        if (e)
            showError(tr("Couldn't change the speed limits."), e->message);
    });
}

void FriendsPage::removeSelected()
{
    const QString id = currentId();
    if (id.isEmpty())
        return;
    QMessageBox box(QMessageBox::Question, tr("Remove Friend"),
                    tr("Remove %1 from your friends?").arg(currentName()), QMessageBox::Cancel,
                    this);
    box.setInformativeText(
        tr("They are disconnected right away and can no longer see or download what you share. "
           "If they still have you as a friend, they may send you a friend request; block them "
           "to prevent that."));
    QPushButton *remove = box.addButton(tr("&Remove"), QMessageBox::DestructiveRole);
    box.setDefaultButton(QMessageBox::Cancel);
    box.exec();
    if (box.clickedButton() != remove)
        return;
    m_service->removeFriend(id, this, [this](const RpcError *e) {
        if (e)
            showError(tr("Couldn't remove the friend."), e->message);
    });
}

void FriendsPage::blockSelected()
{
    const QString id = currentId();
    if (id.isEmpty())
        return;
    QMessageBox box(QMessageBox::Warning, tr("Block"), tr("Block %1?").arg(currentName()),
                    QMessageBox::Cancel, this);
    box.setInformativeText(tr("They are removed from your friends and disconnected, and their "
                              "friend requests are ignored from now on. You can unblock them in "
                              "Settings ▸ Privacy."));
    QPushButton *block = box.addButton(tr("&Block"), QMessageBox::DestructiveRole);
    box.setDefaultButton(QMessageBox::Cancel);
    box.exec();
    if (box.clickedButton() != block)
        return;
    m_service->block(id, this, [this](const RpcError *e) {
        if (e)
            showError(tr("Couldn't block them."), e->message);
    });
}

void FriendsPage::copyFingerprint()
{
    if (const Friend *f = m_service->findFriend(currentId()))
        QApplication::clipboard()->setText(f->fingerprint);
}

QStringList FriendsPage::selectedRequestIds() const
{
    QStringList ids;
    for (const QTreeWidgetItem *item : m_requests->selectedItems())
        ids.append(item->data(0, Qt::UserRole).toString());
    return ids;
}

void FriendsPage::forSelectedRequests(RequestCall start, const QString &what)
{
    struct Progress
    {
        qsizetype left;
        QString error;
    };
    // The list is rebuilt while the calls run, so the IDs are taken first.
    const QStringList ids = selectedRequestIds();
    auto progress = std::make_shared<Progress>(Progress{ids.size(), {}});
    for (const QString &id : ids) {
        (m_service->*start)(id, this, [this, progress, what](const RpcError *e) {
            if (e && progress->error.isEmpty())
                progress->error = e->message;
            if (--progress->left == 0 && !progress->error.isEmpty())
                showError(what, progress->error);
        });
    }
}

void FriendsPage::acceptRequest()
{
    forSelectedRequests(&FriendsService::acceptRequest,
                        m_requests->selectedItems().size() == 1 ? tr("Couldn't accept the request.")
                                                                : tr("Couldn't accept every request."));
}

void FriendsPage::rejectRequest()
{
    forSelectedRequests(&FriendsService::rejectRequest,
                        m_requests->selectedItems().size() == 1 ? tr("Couldn't reject the request.")
                                                                : tr("Couldn't reject every request."));
}

void FriendsPage::rejectAllRequests()
{
    const qsizetype n = m_service->requests().size();
    if (n == 0)
        return;
    QMessageBox box(QMessageBox::Question, tr("Reject All Requests"),
                    n == 1 ? tr("Reject the friend request?")
                           : tr("Reject all %1 friend requests?").arg(n),
                    QMessageBox::Cancel, this);
    box.setInformativeText(tr("Someone who really added you keeps trying, so their request comes "
                              "back. Block a person to stop their requests for good."));
    QPushButton *reject = box.addButton(tr("Rejec&t All"), QMessageBox::DestructiveRole);
    box.setDefaultButton(QMessageBox::Cancel);
    box.exec();
    if (box.clickedButton() != reject)
        return;
    m_service->rejectAllRequests(this, [this](const RpcError *e) {
        if (e)
            showError(tr("Couldn't reject the requests."), e->message);
    });
}

void FriendsPage::blockRequest()
{
    forSelectedRequests(&FriendsService::block, tr("Couldn't block them."));
}

void FriendsPage::showError(const QString &what, const QString &message)
{
    QMessageBox box(QMessageBox::Warning, tr("Friends"), what, QMessageBox::Ok, this);
    box.setInformativeText(Ui::sentence(message));
    box.exec();
}
