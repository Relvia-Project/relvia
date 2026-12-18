// SPDX-License-Identifier: GPL-3.0-or-later
#include "views/SharesPage.h"

#include "client/DaemonClient.h"
#include "client/FriendsService.h"
#include "client/SharesService.h"
#include "views/ShareDialog.h"
#include "views/UiHelpers.h"

#include <QDesktopServices>
#include <QHBoxLayout>
#include <QHeaderView>
#include <QLabel>
#include <QLocale>
#include <QMessageBox>
#include <QProgressBar>
#include <QPushButton>
#include <QStackedWidget>
#include <QTreeWidget>
#include <QUrl>
#include <QVBoxLayout>

using namespace Qt::StringLiterals;

QString formatBytes(qint64 bytes)
{
    return QLocale().formattedDataSize(bytes, 1, QLocale::DataSizeIecFormat);
}

QString indexSummary(const IndexStatus &st)
{
    if (st.isIdle())
        return {};
    if (st.state == "scanning"_L1 && st.filesTotal == 0)
        return SharesPage::tr("Scanning shared folders…");
    QString s = SharesPage::tr("Indexing %1 of %2 files (%3 of %4)")
                    .arg(QLocale().toString(st.filesDone), QLocale().toString(st.filesTotal),
                         formatBytes(st.bytesDone), formatBytes(st.bytesTotal));
    if (st.isPaused())
        return SharesPage::tr("Paused: %1").arg(s);
    if (st.bytesPerSec > 0)
        s += u", %1/s"_s.arg(formatBytes(qint64(st.bytesPerSec)));
    if (st.etaSeconds > 0) {
        const qint64 m = (st.etaSeconds + 59) / 60;
        s += m < 60 ? SharesPage::tr(", about %n min left", nullptr, int(m))
                    : SharesPage::tr(", about %1 h %2 min left").arg(m / 60).arg(m % 60);
    }
    return s;
}

SharesPage::SharesPage(DaemonClient *client, SharesService *shares, FriendsService *friends,
                       QWidget *parent)
    : QWidget(parent)
    , m_client(client)
    , m_shares(shares)
    , m_friends(friends)
    , m_progressText(new QLabel(this))
    , m_progress(new QProgressBar(this))
    , m_pause(new QPushButton(this))
    , m_stack(new QStackedWidget(this))
    , m_list(new QTreeWidget(this))
    , m_add(new QPushButton(tr("&Share a Folder…"), this))
    , m_edit(new QPushButton(tr("&Edit…"), this))
    , m_remove(new QPushButton(tr("&Remove…"), this))
    , m_rescan(new QPushButton(tr("Re&scan"), this))
    , m_browseLocal(new QPushButton(tr("&Browse Locally"), this))
    , m_setupMapping(new QPushButton(tr("Set Up Path &Mapping…"), this))
{
    auto *heading = new QLabel(tr("My Shares"), this);
    Ui::makeHeading(heading);

    m_progressText->setWordWrap(true);
    m_progress->setTextVisible(false);
    m_progress->setMaximumHeight(10);
    m_progress->setAccessibleName(tr("Indexing progress"));
    connect(m_pause, &QPushButton::clicked, this, [this] {
        m_shares->setPaused(!m_shares->indexStatus().isPaused(), this, nullptr);
    });
    auto *progressRow = new QHBoxLayout;
    auto *progressCol = new QVBoxLayout;
    progressCol->addWidget(m_progressText);
    progressCol->addWidget(m_progress);
    progressRow->addLayout(progressCol, 1);
    progressRow->addWidget(m_pause);

    m_list->setHeaderLabels({tr("Name"), tr("Files"), tr("Size"), tr("Visible to"), tr("Folder")});
    m_list->setRootIsDecorated(false);
    m_list->setUniformRowHeights(true);
    m_list->setAllColumnsShowFocus(true);
    m_list->setAccessibleName(tr("Shared folders"));
    m_list->setObjectName(u"shares"_s);
    m_list->header()->setStretchLastSection(true);
    m_list->header()->resizeSection(0, 180);
    m_list->header()->resizeSection(1, 80);
    m_list->header()->resizeSection(2, 90);
    m_list->header()->resizeSection(3, 130);
    connect(m_list, &QTreeWidget::itemSelectionChanged, this, &SharesPage::updateActions);
    connect(m_list, &QTreeWidget::itemActivated, this, &SharesPage::editShare);

    auto *empty = new QWidget(this);
    auto *emptyLayout = new QVBoxLayout(empty);
    auto *emptyText = new QLabel(tr("You aren't sharing anything yet. Choose a folder to share "
                                    "with your friends; Relvia indexes it in the background."),
                                 empty);
    emptyText->setWordWrap(true);
    emptyText->setAlignment(Qt::AlignCenter);
    Ui::makeSecondary(emptyText);
    emptyLayout->addStretch();
    emptyLayout->addWidget(emptyText);
    emptyLayout->addStretch();
    m_stack->addWidget(m_list);
    m_stack->addWidget(empty);

    m_add->setIcon(QIcon::fromTheme(QIcon::ThemeIcon::ListAdd));
    m_edit->setToolTip(tr("Change the name friends see and who can see it"));
    m_remove->setToolTip(tr("Stop sharing this folder. Nothing on disk is deleted."));
    m_rescan->setToolTip(tr("Look for changes now instead of waiting for the next check"));
    connect(m_add, &QPushButton::clicked, this, &SharesPage::addShare);
    connect(m_edit, &QPushButton::clicked, this, &SharesPage::editShare);
    connect(m_remove, &QPushButton::clicked, this, &SharesPage::removeShare);
    connect(m_rescan, &QPushButton::clicked, this, &SharesPage::rescan);
    connect(m_browseLocal, &QPushButton::clicked, this, &SharesPage::browseLocally);
    connect(m_setupMapping, &QPushButton::clicked, this,
            [this] { Q_EMIT pathMappingRequested(selectedPath()); });
    m_setupMapping->setToolTip(tr("Tell Relvia where this daemon folder is mounted on this computer"));
    connect(m_client, &DaemonClient::pathMappingsChanged, this, &SharesPage::updateActions);
    connect(m_client, &DaemonClient::statusChanged, this, &SharesPage::updateActions);
    auto *buttons = new QHBoxLayout;
    buttons->addWidget(m_add);
    buttons->addStretch();
    buttons->addWidget(m_setupMapping);
    buttons->addWidget(m_browseLocal);
    buttons->addWidget(m_rescan);
    buttons->addWidget(m_edit);
    buttons->addWidget(m_remove);

    auto *layout = new QVBoxLayout(this);
    layout->addWidget(heading);
    layout->addLayout(progressRow);
    layout->addWidget(m_stack, 1);
    layout->addLayout(buttons);

    connect(m_shares, &SharesService::sharesReset, this, &SharesPage::reload);
    connect(m_shares, &SharesService::indexStatusChanged, this, &SharesPage::updateProgress);
    connect(m_friends, &FriendsService::friendsReset, this, &SharesPage::reload);
    reload();
    updateProgress();
}

void SharesPage::reload()
{
    const qint64 keep = selectedId();
    m_list->clear();
    for (const Share &s : m_shares->shares()) {
        QString vis = tr("All friends");
        if (!s.allFriends) {
            QStringList names;
            for (const QString &id : s.friends) {
                if (const Friend *f = m_friends->findFriend(id))
                    names.append(f->displayName());
            }
            vis = names.isEmpty() ? tr("Nobody") : names.join(u", "_s);
        }
        auto *item = new QTreeWidgetItem(m_list, {s.name, QLocale().toString(s.files),
                                                  formatBytes(s.bytes), vis, s.path});
        item->setData(0, Qt::UserRole, s.id);
        item->setIcon(0, QIcon::fromTheme(s.error.isEmpty() ? QIcon::ThemeIcon::FolderOpen
                                                            : QIcon::ThemeIcon::DialogWarning));
        item->setTextAlignment(1, Qt::AlignRight | Qt::AlignVCenter);
        item->setTextAlignment(2, Qt::AlignRight | Qt::AlignVCenter);
        if (!s.error.isEmpty()) {
            item->setText(4, tr("%1 (%2)").arg(s.path, s.error));
            item->setToolTip(4, tr("Can't read this folder: %1. Friends still see the files "
                                   "indexed before.").arg(s.error));
        } else if (s.watch == "tooManyFolders"_L1) {
            item->setText(4, tr("%1 (not watched: too many folders)").arg(s.path));
            item->setToolTip(4, tr("This share has more folders than the daemon may watch, so "
                                   "changes are found by periodic rescans instead of right away."));
        } else if (s.watch == "off"_L1) {
            item->setText(4, tr("%1 (watching off)").arg(s.path));
            item->setToolTip(4, tr("Changes are found by periodic rescans."));
        } else if (s.watch == "unavailable"_L1) {
            item->setText(4, tr("%1 (not watched)").arg(s.path));
            item->setToolTip(4, tr("The daemon can't watch this folder for changes; they're found "
                                   "by periodic rescans."));
        } else {
            item->setToolTip(4, s.path);
        }
        if (s.id == keep)
            item->setSelected(true);
    }
    m_stack->setCurrentIndex(m_shares->shares().isEmpty() ? 1 : 0);
    updateActions();
}

void SharesPage::updateProgress()
{
    const IndexStatus &st = m_shares->indexStatus();
    const QString text = indexSummary(st);
    const bool busy = !text.isEmpty();
    m_progressText->setText(busy ? text : tr("All shared files are indexed."));
    m_progressText->setToolTip(st.currentPath);
    m_progress->setVisible(busy);
    if (st.bytesTotal > 0) {
        m_progress->setRange(0, 1000);
        m_progress->setValue(int(1000.0 * double(st.bytesDone) / double(st.bytesTotal)));
    } else {
        m_progress->setRange(0, 0);
    }
    m_pause->setText(st.isPaused() ? tr("Res&ume") : tr("&Pause"));
    m_pause->setVisible(busy);
}

qint64 SharesPage::selectedId() const
{
    const QList<QTreeWidgetItem *> sel = m_list->selectedItems();
    return sel.isEmpty() ? 0 : sel.first()->data(0, Qt::UserRole).toLongLong();
}

void SharesPage::updateActions()
{
    const bool connected = m_client->state() == DaemonClient::State::Connected;
    const bool sel = selectedId() != 0;
    m_add->setEnabled(connected);
    m_edit->setEnabled(connected && sel);
    m_remove->setEnabled(connected && sel);
    m_rescan->setEnabled(connected && !m_shares->shares().isEmpty());

    const QString path = selectedPath();
    const bool mapped = !path.isEmpty() && m_client->pathMapper().toLocal(path).has_value();
    m_browseLocal->setEnabled(mapped);
    if (path.isEmpty())
        m_browseLocal->setToolTip(tr("Open the selected share in your file manager"));
    else if (mapped)
        m_browseLocal->setToolTip(tr("Open %1 in your file manager").arg(*m_client->pathMapper().toLocal(path)));
    else
        m_browseLocal->setToolTip(tr("No path mapping covers %1").arg(path));
    m_setupMapping->setVisible(!path.isEmpty() && !mapped && !m_client->profile().isLocal());
}

QString SharesPage::selectedPath() const
{
    const qint64 id = selectedId();
    for (const Share &s : m_shares->shares()) {
        if (s.id == id)
            return s.path;
    }
    return {};
}

void SharesPage::browseLocally()
{
    const std::optional<QString> local = m_client->pathMapper().toLocal(selectedPath());
    if (!local)
        return;
    if (!QDesktopServices::openUrl(QUrl::fromLocalFile(*local))) {
        QMessageBox::warning(this, tr("Browse Locally"),
                             tr("Couldn't open %1. Is the drive or share available?").arg(*local));
    }
}

void SharesPage::addShare()
{
    ShareDialog dlg(m_client, m_shares, m_friends, nullptr, this);
    dlg.exec();
}

void SharesPage::editShare()
{
    const qint64 id = selectedId();
    for (const Share &s : m_shares->shares()) {
        if (s.id == id) {
            ShareDialog dlg(m_client, m_shares, m_friends, &s, this);
            dlg.exec();
            return;
        }
    }
}

void SharesPage::removeShare()
{
    const qint64 id = selectedId();
    QString name;
    for (const Share &s : m_shares->shares()) {
        if (s.id == id)
            name = s.name;
    }
    if (!id)
        return;
    const auto answer = QMessageBox::question(
        this, tr("Stop Sharing"),
        tr("Stop sharing \"%1\"? Friends will no longer see its files. Nothing on disk is "
           "deleted.").arg(name),
        QMessageBox::Yes | QMessageBox::Cancel, QMessageBox::Cancel);
    if (answer != QMessageBox::Yes)
        return;
    m_shares->removeShare(id, this, [this](const RpcError *e) {
        if (e)
            QMessageBox::warning(this, tr("Stop Sharing"), Ui::sentence(e->message));
    });
}

void SharesPage::rescan()
{
    m_shares->rescan(selectedId(), this, nullptr);
}
