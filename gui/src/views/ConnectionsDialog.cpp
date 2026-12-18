// SPDX-License-Identifier: GPL-3.0-or-later
#include "views/ConnectionsDialog.h"

#include "client/ConnectionProfile.h"
#include "views/PairDialog.h"

#include <QDialogButtonBox>
#include <QHBoxLayout>
#include <QHeaderView>
#include <QInputDialog>
#include <QMessageBox>
#include <QPushButton>
#include <QTreeWidget>
#include <QVBoxLayout>

ConnectionsDialog::ConnectionsDialog(ProfileStore *store, const QString &currentId,
                                     bool localDaemonAvailable, QWidget *parent)
    : QDialog(parent)
    , m_store(store)
    , m_currentId(currentId)
    , m_localAvailable(localDaemonAvailable)
    , m_list(new QTreeWidget(this))
    , m_connect(new QPushButton(tr("&Connect"), this))
    , m_addRemote(new QPushButton(tr("Add &Remote Daemon…"), this))
    , m_addLocal(new QPushButton(tr("Add &This Computer"), this))
    , m_rename(new QPushButton(tr("Re&name…"), this))
    , m_remove(new QPushButton(tr("Re&move"), this))
    , m_mappings(new QPushButton(tr("Path &Mappings…"), this))
{
    setWindowTitle(tr("Manage Connections"));

    m_list->setHeaderLabels({tr("Name"), tr("Address")});
    m_list->setRootIsDecorated(false);
    m_list->setUniformRowHeights(true);
    m_list->setAllColumnsShowFocus(true);
    m_list->header()->setStretchLastSection(true);
    m_list->header()->resizeSection(0, 200);
    connect(m_list, &QTreeWidget::itemSelectionChanged, this, &ConnectionsDialog::updateButtons);
    connect(m_list, &QTreeWidget::itemActivated, this, &ConnectionsDialog::connectSelected);

    connect(m_connect, &QPushButton::clicked, this, &ConnectionsDialog::connectSelected);
    connect(m_addRemote, &QPushButton::clicked, this, &ConnectionsDialog::addRemote);
    connect(m_addLocal, &QPushButton::clicked, this, &ConnectionsDialog::addLocal);
    connect(m_rename, &QPushButton::clicked, this, &ConnectionsDialog::renameSelected);
    connect(m_remove, &QPushButton::clicked, this, &ConnectionsDialog::removeSelected);

    auto *side = new QVBoxLayout;
    side->addWidget(m_connect);
    side->addSpacing(12);
    side->addWidget(m_addRemote);
    side->addWidget(m_addLocal);
    side->addSpacing(12);
    side->addWidget(m_rename);
    side->addWidget(m_remove);
    side->addWidget(m_mappings);
    m_mappings->hide();
    m_mappings->setToolTip(tr("Where this daemon's folders are mounted on this computer"));
    connect(m_mappings, &QPushButton::clicked, this, [this] {
        if (m_editMappings && !selectedId().isEmpty())
            m_editMappings(selectedId());
    });
    side->addStretch();

    auto *body = new QHBoxLayout;
    body->addWidget(m_list, 1);
    body->addLayout(side);

    auto *buttons = new QDialogButtonBox(QDialogButtonBox::Close, this);
    connect(buttons, &QDialogButtonBox::rejected, this, &QDialog::reject);

    auto *layout = new QVBoxLayout(this);
    layout->addLayout(body, 1);
    layout->addWidget(buttons);
    resize(620, 340);

    reload(currentId);
}

void ConnectionsDialog::reload(const QString &selectId)
{
    m_list->clear();
    QTreeWidgetItem *select = nullptr;
    for (const ConnectionProfile &p : m_store->profiles()) {
        auto *item = new QTreeWidgetItem(m_list);
        item->setData(0, Qt::UserRole, p.id);
        item->setText(0, p.name);
        item->setText(1, p.isLocal() ? tr("This computer") : p.target());
        item->setIcon(0, QIcon::fromTheme(p.isLocal() ? QIcon::ThemeIcon::Computer
                                                      : QIcon::ThemeIcon::NetworkWired));
        if (p.id == m_currentId) {
            QFont f = item->font(0);
            f.setBold(true);
            item->setFont(0, f);
            item->setToolTip(0, tr("Currently connected"));
        }
        if (p.id == selectId)
            select = item;
    }
    if (!select)
        select = m_list->topLevelItem(0);
    if (select)
        m_list->setCurrentItem(select);
    updateButtons();
}

QString ConnectionsDialog::selectedId() const
{
    const QTreeWidgetItem *item = m_list->currentItem();
    return item && item->isSelected() ? item->data(0, Qt::UserRole).toString() : QString();
}

void ConnectionsDialog::updateButtons()
{
    const QString id = selectedId();
    m_connect->setEnabled(!id.isEmpty() && id != m_currentId);
    m_rename->setEnabled(!id.isEmpty());
    m_remove->setEnabled(!id.isEmpty() && id != m_currentId);
    m_remove->setToolTip(id == m_currentId && !id.isEmpty()
                             ? tr("Connect to another daemon before removing this one.")
                             : QString());
    m_addLocal->setVisible(m_localAvailable && !m_store->hasLocal());
    const ConnectionProfile *p = id.isEmpty() ? nullptr : m_store->find(id);
    m_mappings->setEnabled(p && !p->isLocal());
}

void ConnectionsDialog::setEditMappings(std::function<void(const QString &)> fn)
{
    m_editMappings = std::move(fn);
    m_mappings->setVisible(bool(m_editMappings));
}

void ConnectionsDialog::addRemote()
{
    PairDialog dlg(this);
    if (dlg.exec() != QDialog::Accepted)
        return;
    const ConnectionProfile p = dlg.profile();
    m_store->upsert(p);
    m_store->save();
    reload(p.id);
    Q_EMIT profilesChanged();
}

void ConnectionsDialog::addLocal()
{
    ConnectionProfile p = ConnectionProfile::makeLocal();
    p.name = tr("This Computer");
    m_store->upsert(p);
    m_store->setLocalOffered(true);
    m_store->save();
    reload(p.id);
    Q_EMIT profilesChanged();
}

void ConnectionsDialog::renameSelected()
{
    const ConnectionProfile *p = m_store->find(selectedId());
    if (!p)
        return;
    bool ok = false;
    const QString name = QInputDialog::getText(this, tr("Rename Connection"), tr("Name:"),
                                               QLineEdit::Normal, p->name, &ok)
                             .trimmed();
    if (!ok || name.isEmpty() || name == p->name)
        return;
    ConnectionProfile copy = *p;
    copy.name = name;
    m_store->upsert(copy);
    m_store->save();
    reload(copy.id);
    Q_EMIT profilesChanged();
}

void ConnectionsDialog::removeSelected()
{
    const ConnectionProfile *p = m_store->find(selectedId());
    if (!p || p->id == m_currentId)
        return;

    QString text = tr("Remove the connection \"%1\"?").arg(p->name);
    QString info;
    if (!p->isLocal())
        info = tr("This computer stays paired with the daemon until you revoke it there, in "
                  "Settings ▸ Remote Control or with \"relvia controllers revoke\".");
    QMessageBox box(QMessageBox::Question, tr("Remove Connection"), text,
                    QMessageBox::Cancel, this);
    box.setInformativeText(info);
    QPushButton *removeBtn = box.addButton(tr("&Remove"), QMessageBox::DestructiveRole);
    box.setDefaultButton(QMessageBox::Cancel);
    box.exec();
    if (box.clickedButton() != removeBtn)
        return;

    m_store->remove(p->id);
    m_store->save();
    reload(m_currentId);
    Q_EMIT profilesChanged();
}

void ConnectionsDialog::connectSelected()
{
    const QString id = selectedId();
    if (id.isEmpty() || id == m_currentId)
        return;
    m_connectTo = id;
    accept();
}
