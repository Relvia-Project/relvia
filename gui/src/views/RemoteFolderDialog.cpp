// SPDX-License-Identifier: GPL-3.0-or-later
#include "views/RemoteFolderDialog.h"

#include "client/DaemonClient.h"
#include "views/UiHelpers.h"

#include <QComboBox>
#include <QDialogButtonBox>
#include <QHBoxLayout>
#include <QJsonArray>
#include <QJsonObject>
#include <QLabel>
#include <QLineEdit>
#include <QListWidget>
#include <QPushButton>
#include <QVBoxLayout>

using namespace Qt::StringLiterals;

RemoteFolderDialog::RemoteFolderDialog(DaemonClient *client, const QString &start, QWidget *parent)
    : QDialog(parent)
    , m_client(client)
    , m_roots(new QComboBox(this))
    , m_pathEdit(new QLineEdit(this))
    , m_up(new QPushButton(tr("&Up"), this))
    , m_list(new QListWidget(this))
    , m_error(new QLabel(this))
    , m_buttons(new QDialogButtonBox(QDialogButtonBox::Ok | QDialogButtonBox::Cancel, this))
{
    setWindowTitle(tr("Choose a Folder on %1").arg(client->profile().name));
    resize(560, 440);

    auto *hint = new QLabel(tr("Folders on the machine running the daemon:"), this);
    m_roots->setSizeAdjustPolicy(QComboBox::AdjustToContents);
    m_roots->setAccessibleName(tr("Drive"));
    m_up->setIcon(QIcon::fromTheme(QIcon::ThemeIcon::GoUp));
    m_pathEdit->setPlaceholderText(tr("Type a path and press Enter"));
    m_pathEdit->setAccessibleName(tr("Folder path"));
    m_list->setAccessibleName(tr("Subfolders"));
    m_list->setUniformItemSizes(true);
    m_error->setWordWrap(true);
    m_error->hide();
    m_buttons->button(QDialogButtonBox::Ok)->setText(tr("&Select Folder"));
    m_buttons->button(QDialogButtonBox::Ok)->setEnabled(false);

    auto *top = new QHBoxLayout;
    top->addWidget(m_roots);
    top->addWidget(m_pathEdit, 1);
    top->addWidget(m_up);
    auto *layout = new QVBoxLayout(this);
    layout->addWidget(hint);
    layout->addLayout(top);
    layout->addWidget(m_list, 1);
    layout->addWidget(m_error);
    layout->addWidget(m_buttons);

    connect(m_roots, &QComboBox::activated, this,
            [this](int i) { open(m_roots->itemData(i).toString()); });
    connect(m_pathEdit, &QLineEdit::returnPressed, this, [this] { open(m_pathEdit->text().trimmed()); });
    connect(m_up, &QPushButton::clicked, this, [this] {
        if (!m_parent.isEmpty())
            open(m_parent);
    });
    connect(m_list, &QListWidget::itemActivated, this, &RemoteFolderDialog::openEntry);
    connect(m_buttons, &QDialogButtonBox::accepted, this, &QDialog::accept);
    connect(m_buttons, &QDialogButtonBox::rejected, this, &QDialog::reject);

    loadRoots(start);
}

QString RemoteFolderDialog::getFolder(DaemonClient *client, QWidget *parent, const QString &title,
                                      const QString &start)
{
    RemoteFolderDialog dlg(client, start, parent);
    if (!title.isEmpty())
        dlg.setWindowTitle(title);
    return dlg.exec() == QDialog::Accepted ? dlg.selectedPath() : QString();
}

void RemoteFolderDialog::loadRoots(const QString &start)
{
    m_client->rpc()->call(u"fs.roots"_s, QJsonValue(), this, [this, start](const QJsonValue &v) {
        m_roots->clear();
        for (const QJsonValue &r : v.toArray()) {
            const QJsonObject o = r.toObject();
            const QString path = o.value("path"_L1).toString();
            const QString name = o.value("name"_L1).toString();
            m_roots->addItem(QIcon::fromTheme(QIcon::ThemeIcon::DriveHarddisk),
                             name.isEmpty() || name == path ? path : u"%1 (%2)"_s.arg(name, path),
                             path);
        }
        if (!start.isEmpty())
            open(start);
        else if (m_roots->count() > 0)
            open(m_roots->itemData(0).toString());
    });
}

void RemoteFolderDialog::open(const QString &path)
{
    if (path.isEmpty())
        return;
    const quint64 req = ++m_request;
    m_client->rpc()->call(
        u"fs.listDirectory"_s, QJsonObject{{u"path"_s, path}, {u"dirsOnly"_s, true}}, this,
        [this, req](const QJsonValue &v) {
            if (req != m_request)
                return;
            const QJsonObject o = v.toObject();
            m_path = o.value("path"_L1).toString();
            m_parent = o.value("parent"_L1).toString();
            m_pathEdit->setText(m_path);
            m_up->setEnabled(!m_parent.isEmpty());
            m_list->clear();
            for (const QJsonValue &e : o.value("entries"_L1).toArray()) {
                const QJsonObject eo = e.toObject();
                if (!eo.value("isDir"_L1).toBool() || eo.value("hidden"_L1).toBool())
                    continue;
                m_list->addItem(new QListWidgetItem(QIcon::fromTheme(QIcon::ThemeIcon::FolderOpen),
                                                    eo.value("name"_L1).toString()));
            }
            m_error->hide();
            m_buttons->button(QDialogButtonBox::Ok)->setEnabled(true);
        },
        [this, req](const RpcError &e) {
            if (req != m_request)
                return;
            m_error->setText(Ui::sentence(e.message));
            m_error->show();
        });
}

void RemoteFolderDialog::openEntry()
{
    QListWidgetItem *item = m_list->currentItem();
    if (!item || m_path.isEmpty())
        return;
    QString sep = m_client->status().pathSeparator;
    if (sep.isEmpty())
        sep = u"/"_s;
    open(m_path.endsWith(sep) ? m_path + item->text() : m_path + sep + item->text());
}
