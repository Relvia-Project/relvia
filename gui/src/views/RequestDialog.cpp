// SPDX-License-Identifier: GPL-3.0-or-later
#include "views/RequestDialog.h"

#include "models/FriendsModel.h"
#include "views/UiHelpers.h"

#include <QDialogButtonBox>
#include <QFormLayout>
#include <QLabel>
#include <QLocale>
#include <QPushButton>
#include <QVBoxLayout>

RequestDialog::RequestDialog(FriendsService *service, const FriendRequest &request, QWidget *parent)
    : QDialog(parent)
    , m_service(service)
    , m_id(request.id)
    , m_error(new QLabel(this))
{
    setWindowTitle(tr("Friend Request"));

    // Everything here is what others wrote: plain text, and selectable.
    const auto text = [this](const QString &s) {
        auto *l = new QLabel(s, this);
        l->setTextFormat(Qt::PlainText);
        l->setWordWrap(true);
        l->setTextInteractionFlags(Qt::TextSelectableByMouse | Qt::TextSelectableByKeyboard);
        return l;
    };
    auto *heading = text(tr("%1 wants to be your friend").arg(request.displayName()));
    Ui::makeHeading(heading);

    const Friend *via = request.via.isEmpty() ? nullptr : service->findFriend(request.via);
    auto *form = new QFormLayout;
    form->setFieldGrowthPolicy(QFormLayout::AllNonFixedFieldsGrow);
    auto *fingerprint = text(request.fingerprint);
    fingerprint->setFont(Ui::monospaceFont());
    form->addRow(tr("Fingerprint:"), fingerprint);
    form->addRow(tr("From:"), text(FriendsModel::requestFromText(request, via)));
    form->addRow(tr("Received:"),
                 text(QLocale().toString(request.receivedAt.toLocalTime(), QLocale::ShortFormat)));
    if (!request.message.isEmpty())
        form->addRow(tr("Message:"), text(request.message));
    if (!request.note.isEmpty())
        form->addRow(tr("Note from %1:").arg(service->nameOf(request.via)), text(request.note));

    auto *info = text(tr("If you accept, they can see what you share with all friends. If you're not sure "
                         "who this is, ask them for their fingerprint."));
    Ui::makeSecondary(info);

    m_error->setTextFormat(Qt::PlainText);
    m_error->setWordWrap(true);
    m_error->hide();

    auto *buttons = new QDialogButtonBox(QDialogButtonBox::Close, this);
    // Opened with Enter, so a second Enter mustn't accept.
    buttons->button(QDialogButtonBox::Close)->setDefault(true);
    connect(buttons, &QDialogButtonBox::rejected, this, &QDialog::reject);
    auto *row = new QHBoxLayout;
    const auto add = [&](const QString &label, Call call) {
        auto *b = new QPushButton(label, this);
        b->setAutoDefault(false);
        connect(b, &QPushButton::clicked, this, [this, call] { answer(call); });
        row->addWidget(b);
        m_answers.append(b);
    };
    add(tr("&Accept"), &FriendsService::acceptRequest);
    add(tr("&Reject"), &FriendsService::rejectRequest);
    add(tr("&Block"), &FriendsService::block);
    row->addStretch();
    row->addWidget(buttons);

    auto *layout = new QVBoxLayout(this);
    layout->setSpacing(12);
    layout->addWidget(heading);
    layout->addLayout(form);
    layout->addWidget(info);
    layout->addWidget(m_error);
    layout->addStretch();
    layout->addLayout(row);
    setMinimumWidth(460);
    resize(520, 0);
    buttons->button(QDialogButtonBox::Close)->setFocus();
}

void RequestDialog::answer(Call call)
{
    for (QPushButton *b : std::as_const(m_answers))
        b->setEnabled(false);
    (m_service->*call)(m_id, this, [this](const RpcError *e) {
        if (!e) {
            accept();
            return;
        }
        for (QPushButton *b : std::as_const(m_answers))
            b->setEnabled(true);
        m_error->setText(Ui::sentence(e->message));
        m_error->show();
    });
}
