// SPDX-License-Identifier: GPL-3.0-or-later
#include "views/AddFriendDialog.h"

#include "client/FriendsService.h"
#include "views/UiHelpers.h"

#include <QApplication>
#include <QClipboard>
#include <QDialogButtonBox>
#include <QFormLayout>
#include <QHBoxLayout>
#include <QLabel>
#include <QLineEdit>
#include <QMessageBox>
#include <QPlainTextEdit>
#include <QPushButton>
#include <QStyle>
#include <QTimer>
#include <QVBoxLayout>

AddFriendDialog::AddFriendDialog(FriendsService *service, QWidget *parent)
    : QDialog(parent)
    , m_service(service)
    , m_code(new QPlainTextEdit(this))
    , m_debounce(new QTimer(this))
    , m_statusIcon(new QLabel(this))
    , m_status(new QLabel(this))
    , m_details(new QWidget(this))
    , m_name(new QLabel(this))
    , m_fingerprint(new QLabel(this))
    , m_addresses(new QLabel(this))
    , m_note(new QLabel(this))
    , m_nickname(new QLineEdit(this))
    , m_buttons(new QDialogButtonBox(QDialogButtonBox::Cancel, this))
{
    setWindowTitle(tr("Add Friend"));

    auto *intro = new QLabel(tr("Paste the friend code your friend sent you. It starts with "
                                "<b>relvia1:</b>"),
                             this);
    intro->setWordWrap(true);
    auto *codeLabel = new QLabel(tr("Friend &code:"), this);
    codeLabel->setBuddy(m_code);

    m_code->setFont(Ui::monospaceFont());
    m_code->setTabChangesFocus(true);
    m_code->setPlaceholderText(QStringLiteral("relvia1:…"));
    m_code->setFixedHeight(m_code->fontMetrics().lineSpacing() * 5 + 12);
    m_code->setAccessibleName(tr("Friend code"));

    m_statusIcon->setFixedSize(16, 16);
    m_status->setWordWrap(true);
    m_status->setTextInteractionFlags(Qt::TextSelectableByMouse);
    auto *statusRow = new QHBoxLayout;
    statusRow->addWidget(m_statusIcon, 0, Qt::AlignTop);
    statusRow->addWidget(m_status, 1);

    // What the code contains.
    Ui::makeHeading(m_name, 1.2);
    m_name->setTextFormat(Qt::PlainText);
    m_name->setTextInteractionFlags(Qt::TextSelectableByMouse);
    QFont fpFont = Ui::monospaceFont();
    fpFont.setPointSizeF(fpFont.pointSizeF() * 1.15);
    m_fingerprint->setFont(fpFont);
    m_fingerprint->setTextInteractionFlags(Qt::TextSelectableByMouse);
    m_fingerprint->setToolTip(tr("Ask your friend to read out the fingerprint shown in their "
                                 "Relvia (Friends ▸ My Friend Code). If it matches, the code "
                                 "really came from them."));
    m_addresses->setWordWrap(true);
    m_addresses->setTextFormat(Qt::PlainText);
    m_addresses->setTextInteractionFlags(Qt::TextSelectableByMouse);
    Ui::makeSecondary(m_addresses);
    m_note->setWordWrap(true);
    m_nickname->setMaxLength(64);
    m_nickname->setPlaceholderText(tr("Optional: your own name for them"));

    auto *form = new QFormLayout(m_details);
    form->setContentsMargins(0, 0, 0, 0);
    form->addRow(tr("Name:"), m_name);
    form->addRow(tr("Fingerprint:"), m_fingerprint);
    form->addRow(tr("Addresses:"), m_addresses);
    auto *nickLabel = new QLabel(tr("&Nickname:"), this);
    nickLabel->setBuddy(m_nickname);
    form->addRow(nickLabel, m_nickname);
    form->addRow(m_note);
    m_details->hide();

    auto *trust = new QLabel(tr("Friends can see what you share with them. Only add codes you got "
                                "from the person themselves, through a channel you trust."),
                             this);
    trust->setWordWrap(true);
    Ui::makeSecondary(trust);

    m_addButton = m_buttons->addButton(tr("&Add Friend"), QDialogButtonBox::AcceptRole);
    m_addButton->setEnabled(false);
    m_addButton->setDefault(true);
    QPushButton *paste = m_buttons->addButton(tr("&Paste"), QDialogButtonBox::ActionRole);
    connect(paste, &QPushButton::clicked, this,
            [this] { setCode(QApplication::clipboard()->text()); });
    connect(m_buttons, &QDialogButtonBox::accepted, this, &AddFriendDialog::add);
    connect(m_buttons, &QDialogButtonBox::rejected, this, &QDialog::reject);

    m_debounce->setSingleShot(true);
    m_debounce->setInterval(250);
    connect(m_debounce, &QTimer::timeout, this, &AddFriendDialog::validate);
    connect(m_code, &QPlainTextEdit::textChanged, this, [this] {
        m_valid = false;
        m_addButton->setEnabled(false);
        m_debounce->start();
    });

    auto *layout = new QVBoxLayout(this);
    layout->addWidget(intro);
    layout->addWidget(codeLabel);
    layout->addWidget(m_code);
    layout->addLayout(statusRow);
    layout->addWidget(m_details);
    layout->addStretch();
    layout->addWidget(trust);
    layout->addWidget(m_buttons);
    resize(560, 420);

    // Offer a code that's already on the clipboard.
    const QString clip = QApplication::clipboard()->text();
    if (FriendCodes::looksLikeCode(clip) && clip.size() < 8192)
        setCode(clip);
    else
        validate();
}

void AddFriendDialog::setCode(const QString &code)
{
    m_code->setPlainText(code.trimmed());
    m_debounce->stop();
    validate();
}

void AddFriendDialog::showProblem(const QString &text, bool warning)
{
    m_details->hide();
    m_valid = false;
    m_addButton->setEnabled(false);
    m_status->setText(text);
    if (warning)
        m_statusIcon->setPixmap(style()->standardIcon(QStyle::SP_MessageBoxWarning).pixmap(16, 16));
    else
        m_statusIcon->clear();
}

void AddFriendDialog::validate()
{
    const QString text = m_code->toPlainText().trimmed();
    const int seq = ++m_requestSeq;
    if (text.isEmpty()) {
        showProblem(tr("Waiting for a code…"), false);
        return;
    }
    if (!FriendCodes::looksLikeCode(text)) {
        showProblem(tr("That isn't a Relvia friend code. Friend codes start with \"relvia1:\"."));
        return;
    }
    m_service->parseCode(
        text, this,
        [this, seq](const FriendCodeInfo &info) {
            if (seq == m_requestSeq)
                showInfo(info);
        },
        [this, seq](const RpcError &e) {
            if (seq == m_requestSeq)
                showProblem(e.message.isEmpty() ? tr("The code can't be read.") : Ui::sentence(e.message));
        });
}

void AddFriendDialog::showInfo(const FriendCodeInfo &info)
{
    m_info = info;
    m_name->setText(info.name.isEmpty() ? tr("(no name)") : info.name);
    m_fingerprint->setText(info.fingerprint);
    m_addresses->setText(info.addresses.isEmpty() ? tr("None. They'll have to connect to you.")
                                                  : info.addresses.join(QStringLiteral(", ")));
    m_details->show();

    QStyle::StandardPixmap icon = QStyle::SP_DialogApplyButton;
    QString status = tr("Valid friend code.");
    QString note;
    bool canAdd = true;
    if (info.isSelf) {
        status = tr("This is your own friend code. Send it to your friends instead.");
        icon = QStyle::SP_MessageBoxWarning;
        canAdd = false;
    } else if (info.isFriend) {
        status = tr("%1 is already your friend.").arg(info.name);
        icon = QStyle::SP_MessageBoxInformation;
        canAdd = false;
    } else if (info.isBlocked) {
        note = tr("You blocked this person. Adding them lifts the block.");
    } else if (info.hasRequest) {
        note = tr("They already sent you a friend request. Adding them accepts it.");
    } else {
        note = tr("If they haven't added you yet, they'll get a friend request when you connect.");
    }
    m_statusIcon->setPixmap(style()->standardIcon(icon).pixmap(16, 16));
    m_status->setText(status);
    m_note->setText(note);
    m_note->setVisible(!note.isEmpty());
    m_nickname->setEnabled(canAdd);
    m_valid = canAdd;
    m_addButton->setEnabled(canAdd);
}

void AddFriendDialog::add()
{
    if (!m_valid)
        return;
    m_addButton->setEnabled(false);
    m_service->addFriend(m_code->toPlainText().trimmed(), m_nickname->text(), this,
                         [this](const RpcError *e) {
                             if (!e) {
                                 accept();
                                 return;
                             }
                             m_addButton->setEnabled(true);
                             QMessageBox box(QMessageBox::Warning, tr("Add Friend"),
                                             tr("Couldn't add the friend."), QMessageBox::Ok, this);
                             box.setInformativeText(Ui::sentence(e->message));
                             box.exec();
                         });
}
