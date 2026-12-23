// SPDX-License-Identifier: GPL-3.0-or-later
#include "views/MyCodeDialog.h"

#include "client/FriendsService.h"
#include "views/UiHelpers.h"

#include <QApplication>
#include <QClipboard>
#include <QDialogButtonBox>
#include <QFormLayout>
#include <QHBoxLayout>
#include <QInputDialog>
#include <QLabel>
#include <QMessageBox>
#include <QPlainTextEdit>
#include <QPushButton>
#include <QStyle>
#include <QTimer>
#include <QVBoxLayout>

MyCodeDialog::MyCodeDialog(FriendsService *service, QWidget *parent)
    : QDialog(parent)
    , m_service(service)
    , m_name(new QLabel(this))
    , m_fingerprint(new QLabel(this))
    , m_code(new QPlainTextEdit(this))
    , m_addresses(new QLabel(this))
    , m_warningIcon(new QLabel(this))
    , m_warning(new QLabel(this))
    , m_copy(new QPushButton(tr("&Copy Code"), this))
    , m_copiedTimer(new QTimer(this))
{
    setWindowTitle(tr("My Friend Code"));

    auto *intro = new QLabel(tr("Send this code to friends you want to share with, by chat or "
                                "email, and add theirs. It isn't secret: it only lets them ask "
                                "to connect, and you choose who to add."),
                             this);
    intro->setWordWrap(true);

    m_name->setTextFormat(Qt::PlainText);
    Ui::makeHeading(m_name, 1.1);
    auto *changeName = new QPushButton(tr("C&hange…"), this);
    connect(changeName, &QPushButton::clicked, this, &MyCodeDialog::changeName);
    auto *nameRow = new QHBoxLayout;
    nameRow->addWidget(m_name);
    nameRow->addWidget(changeName);
    nameRow->addStretch();

    QFont fpFont = Ui::monospaceFont();
    fpFont.setPointSizeF(fpFont.pointSizeF() * 1.3);
    fpFont.setBold(true);
    m_fingerprint->setFont(fpFont);
    m_fingerprint->setTextInteractionFlags(Qt::TextSelectableByMouse);
    auto *fpHint = new QLabel(tr("Friends can compare this with what they see when adding your "
                                 "code, to be sure it came from you."),
                              this);
    fpHint->setWordWrap(true);
    Ui::makeSecondary(fpHint);

    m_code->setReadOnly(true);
    m_code->setFont(Ui::monospaceFont());
    m_code->setFixedHeight(m_code->fontMetrics().lineSpacing() * 5 + 12);
    m_code->setAccessibleName(tr("Your friend code"));

    m_addresses->setWordWrap(true);
    m_addresses->setTextFormat(Qt::PlainText);
    m_addresses->setTextInteractionFlags(Qt::TextSelectableByMouse);
    Ui::makeSecondary(m_addresses);

    m_warning->setObjectName(QStringLiteral("warning"));
    m_warning->setWordWrap(true);
    auto *warningRow = new QHBoxLayout;
    warningRow->addWidget(m_warningIcon, 0, Qt::AlignTop);
    warningRow->addWidget(m_warning, 1);

    auto *form = new QFormLayout;
    form->addRow(tr("Your name:"), nameRow);
    form->addRow(tr("Fingerprint:"), m_fingerprint);
    form->addRow(QString(), fpHint);

    m_copiedTimer->setSingleShot(true);
    m_copiedTimer->setInterval(2000);
    connect(m_copiedTimer, &QTimer::timeout, this, [this] { m_copy->setText(tr("&Copy Code")); });
    connect(m_copy, &QPushButton::clicked, this, &MyCodeDialog::copy);

    auto *buttons = new QDialogButtonBox(QDialogButtonBox::Close, this);
    buttons->addButton(m_copy, QDialogButtonBox::ActionRole);
    m_copy->setDefault(true);
    connect(buttons, &QDialogButtonBox::rejected, this, &QDialog::reject);

    auto *layout = new QVBoxLayout(this);
    layout->addWidget(intro);
    layout->addSpacing(4);
    layout->addLayout(form);
    layout->addWidget(new QLabel(tr("Friend code:"), this));
    layout->addWidget(m_code);
    layout->addWidget(m_addresses);
    layout->addLayout(warningRow);
    layout->addStretch();
    layout->addWidget(buttons);
    resize(560, 400);

    connect(m_service, &FriendsService::identityChanged, this, &MyCodeDialog::update);
    update();
}

void MyCodeDialog::update()
{
    const Identity &id = m_service->identity();
    m_name->setText(id.name);
    m_fingerprint->setText(id.fingerprint);
    m_code->setPlainText(id.friendCode);
    m_copy->setEnabled(!id.friendCode.isEmpty());
    m_addresses->setText(
        id.addresses.isEmpty()
            ? tr("The code contains no address, so friends can't connect to you until you "
                 "connect to them.")
            : tr("Friends will try to reach you at: %1").arg(id.addresses.join(QStringLiteral(", "))));
    const bool portProblem = !id.listenError.isEmpty();
    const QString warning = portProblem
        ? tr("The peer port couldn't be opened, so friends can't connect: %1").arg(id.listenError)
        : FriendCodes::reachNote(id);
    const bool waiting = !portProblem && id.isFindingAddress();
    m_warningIcon->setPixmap(
        style()->standardIcon(waiting ? QStyle::SP_MessageBoxInformation : QStyle::SP_MessageBoxWarning)
            .pixmap(16, 16));
    m_warning->setText(warning);
    m_warning->setVisible(!warning.isEmpty());
    m_warningIcon->setVisible(!warning.isEmpty());
}

void MyCodeDialog::copy()
{
    QApplication::clipboard()->setText(m_service->identity().friendCode);
    m_copy->setText(tr("Copied"));
    m_copiedTimer->start();
}

void MyCodeDialog::changeName()
{
    bool ok = false;
    const QString name = QInputDialog::getText(this, tr("Your Name"),
                                               tr("The name your friends see:"), QLineEdit::Normal,
                                               m_service->identity().name, &ok)
                             .trimmed();
    if (!ok || name.isEmpty() || name == m_service->identity().name)
        return;
    m_service->setName(name, this, [this](const RpcError *e) {
        if (e)
            QMessageBox::warning(this, tr("Your Name"), Ui::sentence(e->message));
    });
}
