// SPDX-License-Identifier: GPL-3.0-or-later
#include "views/SuggestionsDialog.h"

#include "client/FriendsService.h"
#include "views/UiHelpers.h"

#include <QDialogButtonBox>
#include <QHeaderView>
#include <QLabel>
#include <QLineEdit>
#include <QPushButton>
#include <QTreeWidget>
#include <QVBoxLayout>

SuggestionsDialog::SuggestionsDialog(FriendsService *service, QWidget *parent)
    : QDialog(parent)
    , m_service(service)
    , m_list(new QTreeWidget(this))
    , m_message(new QLineEdit(this))
    , m_error(new QLabel(this))
    , m_buttons(new QDialogButtonBox(QDialogButtonBox::Ok | QDialogButtonBox::Cancel, this))
{
    setWindowTitle(tr("Introductions"));

    auto *heading = new QLabel(service->suggestionsText(), this);
    heading->setTextFormat(Qt::PlainText);
    heading->setWordWrap(true);

    m_list->setAccessibleName(tr("People to send a friend request"));
    m_list->setHeaderLabels({tr("Name"), tr("Fingerprint"), tr("Introduced By")});
    m_list->setRootIsDecorated(false);
    m_list->setUniformRowHeights(true);
    m_list->setAllColumnsShowFocus(true);
    m_list->header()->setStretchLastSection(false);
    m_list->header()->setSectionResizeMode(0, QHeaderView::Stretch);
    m_list->header()->resizeSection(1, 190);
    m_list->header()->resizeSection(2, 150);
    QStringList notes;
    for (const Suggestion &s : service->suggestions()) {
        QStringList by;
        for (const Suggestion::From &from : s.from) {
            const QString name = service->nameOf(from.by);
            by.append(name);
            const QString note = tr("%1 writes: %2").arg(name, from.note);
            if (!from.note.isEmpty() && !notes.contains(note))
                notes.append(note);
        }
        auto *item = new QTreeWidgetItem(m_list, {s.displayName(), s.fingerprint, by.join(u", ")});
        item->setData(0, Qt::UserRole, s.id);
        item->setFont(1, Ui::monospaceFont());
        item->setFlags(item->flags() | Qt::ItemIsUserCheckable);
        item->setCheckState(0, Qt::Checked);
    }
    auto *notesLabel = new QLabel(notes.join(u'\n'), this);
    notesLabel->setTextFormat(Qt::PlainText);
    notesLabel->setWordWrap(true);
    notesLabel->setTextInteractionFlags(Qt::TextSelectableByMouse);
    notesLabel->setVisible(!notes.isEmpty());

    auto *messageLabel = new QLabel(tr("&Message to them (optional):"), this);
    messageLabel->setBuddy(m_message);
    m_message->setMaxLength(FriendsService::MaxTextLength);
    m_message->setPlaceholderText(tr("Say who you are"));

    auto *info = new QLabel(tr("Everyone you tick gets a friend request from you, passed on by the friend "
                               "introducing you, who can read your message. If they accept, they can see what "
                               "you share with all friends. The people you don't tick are removed from this "
                               "list."),
                            this);
    info->setWordWrap(true);
    Ui::makeSecondary(info);

    m_error->setTextFormat(Qt::PlainText);
    m_error->setWordWrap(true);
    m_error->hide();
    m_buttons->button(QDialogButtonBox::Ok)->setText(tr("&Send Requests"));

    auto *layout = new QVBoxLayout(this);
    layout->addWidget(heading);
    layout->addWidget(notesLabel);
    layout->addWidget(m_list, 1);
    layout->addWidget(messageLabel);
    layout->addWidget(m_message);
    layout->addWidget(info);
    layout->addWidget(m_error);
    layout->addWidget(m_buttons);
    resize(580, 420);

    connect(m_list, &QTreeWidget::itemChanged, this, &SuggestionsDialog::updateState);
    connect(m_buttons, &QDialogButtonBox::accepted, this, &SuggestionsDialog::accept);
    connect(m_buttons, &QDialogButtonBox::rejected, this, &QDialog::reject);
    updateState();
}

// The people (un)ticked who are still suggested: the list may have changed
// since the dialog opened.
QStringList SuggestionsDialog::people(Qt::CheckState state) const
{
    QStringList ids;
    for (int i = 0; i < m_list->topLevelItemCount(); ++i) {
        const QTreeWidgetItem *item = m_list->topLevelItem(i);
        const QString id = item->data(0, Qt::UserRole).toString();
        if (item->checkState(0) == state && m_service->isSuggested(id))
            ids.append(id);
    }
    return ids;
}

void SuggestionsDialog::updateState()
{
    m_buttons->button(QDialogButtonBox::Ok)->setEnabled(!people(Qt::Checked).isEmpty());
}

void SuggestionsDialog::showError(const QString &message)
{
    m_buttons->setEnabled(true);
    m_error->setText(Ui::sentence(message));
    m_error->show();
}

void SuggestionsDialog::accept()
{
    m_buttons->setEnabled(false);
    m_error->hide();
    const QStringList others = people(Qt::Unchecked);
    m_service->acceptSuggestions(people(Qt::Checked), m_message->text(), this,
                                 [this, others](const RpcError *e) {
                                     if (e) {
                                         showError(e->message);
                                         return;
                                     }
                                     if (others.isEmpty()) {
                                         QDialog::accept();
                                         return;
                                     }
                                     m_service->dismissSuggestions(others, this, [this](const RpcError *err) {
                                         if (err)
                                             showError(err->message);
                                         else
                                             QDialog::accept();
                                     });
                                 });
}
