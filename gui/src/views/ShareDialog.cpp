// SPDX-License-Identifier: GPL-3.0-or-later
#include "views/ShareDialog.h"

#include "client/DaemonClient.h"
#include "client/FriendsService.h"
#include "client/SharesService.h"
#include "views/RemoteFolderDialog.h"
#include "views/UiHelpers.h"

#include <QCheckBox>
#include <QDialogButtonBox>
#include <QDir>
#include <QFileDialog>
#include <QFormLayout>
#include <QHBoxLayout>
#include <QLabel>
#include <QLineEdit>
#include <QListWidget>
#include <QMenu>
#include <QMessageBox>
#include <QPushButton>
#include <QRadioButton>
#include <QSpinBox>
#include <QVBoxLayout>

using namespace Qt::StringLiterals;

ShareDialog::ShareDialog(DaemonClient *client, SharesService *shares, FriendsService *friends,
                         const Share *existing, QWidget *parent)
    : QDialog(parent)
    , m_client(client)
    , m_shares(shares)
    , m_friends(friends)
    , m_path(new QLineEdit(this))
    , m_browse(new QPushButton(tr("&Browse…"), this))
    , m_name(new QLineEdit(this))
    , m_all(new QRadioButton(tr("&All friends"), this))
    , m_some(new QRadioButton(tr("&Only these friends:"), this))
    , m_friendList(new QListWidget(this))
    , m_watch(new QCheckBox(tr("&Watch for changes as they happen"), this))
    , m_rescanHours(new QSpinBox(this))
    , m_error(new QLabel(this))
    , m_buttons(new QDialogButtonBox(QDialogButtonBox::Ok | QDialogButtonBox::Cancel, this))
{
    setWindowTitle(existing ? tr("Edit Share") : tr("Share a Folder"));
    resize(520, 0);

    m_path->setAccessibleName(tr("Folder"));
    m_path->setPlaceholderText(client->profile().isLocal()
                                   ? tr("Folder to share")
                                   : tr("Folder on %1").arg(client->profile().name));
    m_name->setAccessibleName(tr("Name friends see"));
    m_name->setPlaceholderText(tr("Defaults to the folder name"));
    m_friendList->setAccessibleName(tr("Friends who can see this share"));
    m_friendList->setMaximumHeight(160);
    m_error->setWordWrap(true);
    m_error->hide();

    QStringList selected;
    if (existing) {
        m_id = existing->id;
        m_path->setText(existing->path);
        m_path->setReadOnly(true);
        m_browse->hide();
        m_name->setText(existing->name);
        m_nameEdited = true;
        selected = existing->friends;
        m_watch->setChecked(existing->watchEnabled);
        m_rescanHours->setValue((existing->rescanMinutes + 59) / 60);
    } else {
        m_watch->setChecked(true);
    }
    (existing && !existing->allFriends ? m_some : m_all)->setChecked(true);
    for (const Friend &f : friends->friends()) {
        auto *item = new QListWidgetItem(f.displayName(), m_friendList);
        item->setData(Qt::UserRole, f.id);
        item->setToolTip(f.fingerprint);
        item->setFlags(item->flags() | Qt::ItemIsUserCheckable);
        item->setCheckState(selected.contains(f.id) ? Qt::Checked : Qt::Unchecked);
    }
    if (friends->friends().isEmpty()) {
        auto *item = new QListWidgetItem(tr("(no friends yet)"), m_friendList);
        item->setFlags(Qt::NoItemFlags);
    }

    auto *pathRow = new QHBoxLayout;
    pathRow->addWidget(m_path, 1);
    pathRow->addWidget(m_browse);
    auto *form = new QFormLayout;
    form->addRow(tr("Folder:"), pathRow);
    form->addRow(tr("&Name:"), m_name);
    auto *visibility = new QVBoxLayout;
    visibility->addWidget(m_all);
    visibility->addWidget(m_some);
    visibility->addWidget(m_friendList);
    form->addRow(tr("Visible to:"), visibility);
    m_watch->setToolTip(tr("Turn off for large folders that rarely change; they're still "
                           "rescanned on the schedule below."));
    m_rescanHours->setRange(0, 24 * 30);
    m_rescanHours->setSuffix(tr(" h"));
    m_rescanHours->setSpecialValueText(tr("Default"));
    m_rescanHours->setAccessibleName(tr("Full rescan interval in hours"));
    m_rescanHours->setToolTip(tr("How often the whole folder is checked for changes the watcher "
                                 "may have missed. Default uses the daemon's setting."));
    auto *rescanRow = new QHBoxLayout;
    rescanRow->addWidget(m_rescanHours);
    rescanRow->addStretch();
    form->addRow(tr("Changes:"), m_watch);
    auto *rescanLabel = new QLabel(tr("&Rescan every:"), this);
    rescanLabel->setBuddy(m_rescanHours);
    form->addRow(rescanLabel, rescanRow);
    auto *note = new QLabel(tr("Friends only see shares they're allowed to, not even their names."), this);
    Ui::makeSecondary(note);
    note->setWordWrap(true);
    auto *layout = new QVBoxLayout(this);
    layout->addLayout(form);
    layout->addWidget(note);
    layout->addWidget(m_error);
    layout->addWidget(m_buttons);

    m_buttons->button(QDialogButtonBox::Ok)->setText(existing ? tr("&Save") : tr("&Share"));
    connect(m_browse, &QPushButton::clicked, this, &ShareDialog::browse);
    connect(m_path, &QLineEdit::textChanged, this, [this] {
        if (!m_nameEdited) {
            QString p = m_path->text().trimmed();
            while (p.size() > 1 && (p.endsWith(u'/') || p.endsWith(u'\\')))
                p.chop(1);
            const qsizetype i = std::max(p.lastIndexOf(u'/'), p.lastIndexOf(u'\\'));
            m_name->setPlaceholderText(i >= 0 && i + 1 < p.size() ? p.mid(i + 1)
                                                                  : tr("Defaults to the folder name"));
        }
        updateState();
    });
    connect(m_name, &QLineEdit::textEdited, this, [this] { m_nameEdited = true; });
    connect(m_all, &QRadioButton::toggled, this, &ShareDialog::updateState);
    connect(m_friendList, &QListWidget::itemChanged, this, &ShareDialog::updateState);
    connect(m_buttons, &QDialogButtonBox::accepted, this, &ShareDialog::accept);
    connect(m_buttons, &QDialogButtonBox::rejected, this, &QDialog::reject);
    updateState();
}

void ShareDialog::setPath(const QString &path) { m_path->setText(path); }

void ShareDialog::browse()
{
    const QString title = tr("Choose a Folder to Share");
    QString dir;
    if (m_client->profile().isLocal()) {
        dir = QDir::toNativeSeparators(
            QFileDialog::getExistingDirectory(this, title, m_path->text()));
        if (!dir.isEmpty())
            m_path->setText(dir);
        return;
    }
    // Remote daemon: browse its folders, or pick a mapped folder here.
    QMenu menu(this);
    QAction *onDaemon = menu.addAction(tr("On %1…").arg(m_client->profile().name));
    QAction *onLocal = menu.addAction(tr("On This Computer (Mapped Folders)…"));
    onLocal->setEnabled(!m_client->profile().mappings.isEmpty());
    if (!onLocal->isEnabled())
        onLocal->setToolTip(tr("Set up path mappings first (File → Path Mappings…)"));
    menu.setToolTipsVisible(true);
    QAction *chosen = menu.exec(m_browse->mapToGlobal(QPoint(0, m_browse->height())));
    if (chosen == onLocal) {
        QString start;
        if (const auto local = m_client->pathMapper().toLocal(m_path->text()))
            start = *local;
        else
            start = m_client->profile().mappings.first().localPath;
        const QString picked = QDir::toNativeSeparators(
            QFileDialog::getExistingDirectory(this, title, start));
        if (picked.isEmpty())
            return;
        if (const auto daemon = m_client->pathMapper().toDaemon(picked)) {
            m_path->setText(*daemon);
            return;
        }
        const auto answer = QMessageBox::question(
            this, title,
            tr("%1 isn't under any path mapping, so the daemon can't see it. Browse the daemon's "
               "folders instead?").arg(picked),
            QMessageBox::Yes | QMessageBox::Cancel, QMessageBox::Yes);
        if (answer != QMessageBox::Yes)
            return;
        chosen = onDaemon;
    }
    if (chosen == onDaemon) {
        dir = RemoteFolderDialog::getFolder(m_client, this, title, m_path->text());
        if (!dir.isEmpty())
            m_path->setText(dir);
    }
}

QStringList ShareDialog::checkedFriends() const
{
    QStringList ids;
    for (int i = 0; i < m_friendList->count(); ++i) {
        const QListWidgetItem *item = m_friendList->item(i);
        if (item->checkState() == Qt::Checked)
            ids.append(item->data(Qt::UserRole).toString());
    }
    return ids;
}

void ShareDialog::updateState()
{
    m_friendList->setEnabled(m_some->isChecked());
    m_buttons->button(QDialogButtonBox::Ok)->setEnabled(!m_path->text().trimmed().isEmpty());
}

void ShareDialog::accept()
{
    m_buttons->setEnabled(false);
    m_error->hide();
    auto done = [this](const RpcError *e) {
        m_buttons->setEnabled(true);
        if (e) {
            m_error->setText(Ui::sentence(e->message));
            m_error->show();
            return;
        }
        QDialog::accept();
    };
    const ShareSettings settings{m_name->text(), m_all->isChecked(), checkedFriends(),
                                 m_watch->isChecked(), m_rescanHours->value() * 60};
    if (m_id)
        m_shares->updateShare(m_id, settings, this, done);
    else
        m_shares->addShare(m_path->text().trimmed(), settings, this, done);
}
