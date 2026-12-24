// SPDX-License-Identifier: GPL-3.0-or-later
#include "views/IntroduceDialog.h"

#include "client/FriendsService.h"
#include "views/UiHelpers.h"

#include <QDialogButtonBox>
#include <QLabel>
#include <QLineEdit>
#include <QListWidget>
#include <QPushButton>
#include <QVBoxLayout>

#include <algorithm>

IntroduceDialog::IntroduceDialog(FriendsService *service, const QString &friendId, QWidget *parent)
    : QDialog(parent)
    , m_service(service)
    , m_friendId(friendId)
    , m_list(new QListWidget(this))
    , m_all(new QPushButton(this))
    , m_note(new QLineEdit(this))
    , m_error(new QLabel(this))
    , m_buttons(new QDialogButtonBox(QDialogButtonBox::Ok | QDialogButtonBox::Cancel, this))
{
    const Friend *who = service->findFriend(friendId);
    const QString name = who ? who->displayName() : QString();
    setWindowTitle(tr("Introduce %1").arg(name));

    auto *heading = new QLabel(tr("&Introduce %1 to:").arg(QString(name).replace(u'&', QStringLiteral("&&"))), this);
    heading->setTextFormat(Qt::PlainText);
    heading->setBuddy(m_list);

    m_list->setAccessibleName(tr("Friends to introduce them to"));
    QList<Friend> friends = service->introducible(friendId);
    std::sort(friends.begin(), friends.end(), [](const Friend &a, const Friend &b) {
        return a.fullName().localeAwareCompare(b.fullName()) < 0;
    });
    for (const Friend &f : std::as_const(friends)) {
        auto *item = new QListWidgetItem(f.fullName(), m_list);
        item->setData(Qt::UserRole, f.id);
        item->setToolTip(f.fingerprint);
        item->setFlags(item->flags() | Qt::ItemIsUserCheckable);
        item->setCheckState(Qt::Unchecked);
    }

    auto *noteLabel = new QLabel(tr("&Note (optional):"), this);
    noteLabel->setBuddy(m_note);
    m_note->setMaxLength(FriendsService::MaxTextLength);
    m_note->setPlaceholderText(tr("Why they should meet"));

    auto *info = new QLabel(tr("%1 will see the names of the people you tick, and chooses whom to send a "
                               "friend request. The others hear of it only then. Everyone involved can read "
                               "your note.")
                                .arg(name),
                            this);
    info->setTextFormat(Qt::PlainText);
    info->setWordWrap(true);
    Ui::makeSecondary(info);

    m_error->setTextFormat(Qt::PlainText);
    m_error->setWordWrap(true);
    m_error->hide();
    m_buttons->button(QDialogButtonBox::Ok)->setText(tr("In&troduce"));

    auto *allRow = new QHBoxLayout;
    allRow->addWidget(m_all);
    allRow->addStretch();
    auto *layout = new QVBoxLayout(this);
    layout->addWidget(heading);
    layout->addWidget(m_list, 1);
    layout->addLayout(allRow);
    layout->addWidget(noteLabel);
    layout->addWidget(m_note);
    layout->addWidget(info);
    layout->addWidget(m_error);
    layout->addWidget(m_buttons);
    resize(440, 420);

    connect(m_all, &QPushButton::clicked, this, &IntroduceDialog::toggleAll);
    connect(m_list, &QListWidget::itemChanged, this, &IntroduceDialog::updateState);
    connect(m_buttons, &QDialogButtonBox::accepted, this, &IntroduceDialog::accept);
    connect(m_buttons, &QDialogButtonBox::rejected, this, &QDialog::reject);
    updateState();
}

QStringList IntroduceDialog::checkedFriends() const
{
    QStringList ids;
    for (int i = 0; i < m_list->count(); ++i) {
        const QListWidgetItem *item = m_list->item(i);
        if (item->checkState() == Qt::Checked)
            ids.append(item->data(Qt::UserRole).toString());
    }
    return ids;
}

void IntroduceDialog::toggleAll()
{
    const Qt::CheckState to = checkedFriends().size() == m_list->count() ? Qt::Unchecked : Qt::Checked;
    for (int i = 0; i < m_list->count(); ++i)
        m_list->item(i)->setCheckState(to);
}

void IntroduceDialog::updateState()
{
    const qsizetype checked = checkedFriends().size();
    const bool all = checked > 0 && checked == m_list->count();
    m_all->setText(all ? tr("Select N&one") : tr("Select &All"));
    m_all->setEnabled(m_list->count() > 0);
    m_buttons->button(QDialogButtonBox::Ok)->setEnabled(checked > 0);
}

void IntroduceDialog::accept()
{
    m_buttons->setEnabled(false);
    m_error->hide();
    m_service->introduce(m_friendId, checkedFriends(), m_note->text(), this,
                         [this](bool queued, const RpcError *e) {
                             m_buttons->setEnabled(true);
                             if (e) {
                                 m_error->setText(Ui::sentence(e->message));
                                 m_error->show();
                                 return;
                             }
                             m_queued = queued;
                             QDialog::accept();
                         });
}
