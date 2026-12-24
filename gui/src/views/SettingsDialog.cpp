// SPDX-License-Identifier: GPL-3.0-or-later
#include "views/SettingsDialog.h"

#include "client/DaemonClient.h"
#include "client/FriendsService.h"
#include "client/TransfersService.h"
#include "views/FileActions.h"
#include "models/StatusIcon.h"
#include "views/UiHelpers.h"

#include <QApplication>
#include <QCheckBox>
#include <QClipboard>
#include <QDialogButtonBox>
#include <QEvent>
#include <QFormLayout>
#include <QGroupBox>
#include <QHBoxLayout>
#include <QHeaderView>
#include <QInputDialog>
#include <QJsonArray>
#include <QLabel>
#include <QLineEdit>
#include <QLocale>
#include <QMessageBox>
#include <QPushButton>
#include <QScopedValueRollback>
#include <QScreen>
#include <QScrollArea>
#include <QSpinBox>
#include <QStyle>
#include <QTabWidget>
#include <QTimeEdit>
#include <QTimer>
#include <QTreeWidget>
#include <QVBoxLayout>

#include <algorithm>

using namespace Qt::StringLiterals;

namespace {

QDateTime parseTime(const QJsonValue &v)
{
    return QDateTime::fromString(v.toString(), Qt::ISODateWithMs);
}

QString formatTime(const QDateTime &t)
{
    return t.isValid() ? QLocale().toString(t.toLocalTime(), QLocale::ShortFormat) : QString();
}

} // namespace

RemoteControlPage::RemoteControlPage(DaemonClient *client, QWidget *parent)
    : QWidget(parent)
    , m_client(client)
    , m_enabled(new QCheckBox(tr("&Allow other computers to control this daemon"), this))
    , m_listen(new QLineEdit(this))
    , m_apply(new QPushButton(tr("A&pply"), this))
    , m_statusIcon(new QLabel(this))
    , m_status(new QLabel(this))
    , m_fingerprint(new QLabel(this))
    , m_createCode(new QPushButton(tr("&Create Pairing Code"), this))
    , m_code(new QLabel(this))
    , m_codeInfo(new QLabel(this))
    , m_copyCode(new QPushButton(tr("C&opy"), this))
    , m_codeTimer(new QTimer(this))
    , m_controllers(new QTreeWidget(this))
    , m_rename(new QPushButton(tr("Re&name…"), this))
    , m_revoke(new QPushButton(tr("&Revoke"), this))
{
    // --- Listener -----------------------------------------------------
    auto *listenerBox = new QGroupBox(tr("Remote control"), this);
    m_listen->setPlaceholderText(u":47531"_s);
    m_listen->setToolTip(tr("Address and port to listen on. \":47531\" listens on every network "
                            "interface; \"192.168.1.10:47531\" on one only."));
    m_status->setWordWrap(true);
    m_status->setTextInteractionFlags(Qt::TextSelectableByMouse);
    m_fingerprint->setFont(Ui::monospaceFont());
    m_fingerprint->setTextInteractionFlags(Qt::TextSelectableByMouse);
    m_fingerprint->setWordWrap(true);
    m_fingerprint->setToolTip(tr("Identifies this daemon. Computers that pair with it check it "
                                 "on every connection."));

    auto *listenRow = new QHBoxLayout;
    listenRow->addWidget(m_listen, 1);
    listenRow->addWidget(m_apply);
    auto *statusRow = new QHBoxLayout;
    statusRow->addWidget(m_statusIcon, 0, Qt::AlignTop);
    statusRow->addWidget(m_status, 1);

    auto *listenerForm = new QFormLayout;
    listenerForm->addRow(m_enabled);
    auto *listenLabel = new QLabel(tr("&Listen on:"), this);
    listenLabel->setBuddy(m_listen);
    listenerForm->addRow(listenLabel, listenRow);
    listenerForm->addRow(tr("Status:"), statusRow);
    listenerForm->addRow(tr("Fingerprint:"), m_fingerprint);
    listenerBox->setLayout(listenerForm);

    connect(m_apply, &QPushButton::clicked, this, &RemoteControlPage::applyConfig);
    connect(m_enabled, &QCheckBox::toggled, this, [this] { m_apply->setEnabled(true); });
    connect(m_listen, &QLineEdit::textEdited, this, [this] { m_apply->setEnabled(true); });
    connect(m_listen, &QLineEdit::returnPressed, this, &RemoteControlPage::applyConfig);

    // --- Pairing ------------------------------------------------------
    auto *pairBox = new QGroupBox(tr("Pair a computer"), this);
    auto *pairHelp = new QLabel(
        tr("To control this daemon from another computer, create a pairing code and enter it "
           "there in File ▸ Connect To ▸ Add Remote Daemon. A code works once, for 10 minutes."),
        this);
    pairHelp->setWordWrap(true);

    QFont codeFont = Ui::monospaceFont();
    codeFont.setPointSizeF(codeFont.pointSizeF() * 1.8);
    codeFont.setBold(true);
    m_code->setFont(codeFont);
    m_code->setTextInteractionFlags(Qt::TextSelectableByMouse);
    m_code->hide();
    m_codeInfo->setWordWrap(true);
    Ui::makeSecondary(m_codeInfo);
    m_copyCode->hide();
    m_codeTimer->setInterval(1000);
    connect(m_codeTimer, &QTimer::timeout, this, &RemoteControlPage::updateCodeExpiry);
    connect(m_createCode, &QPushButton::clicked, this, &RemoteControlPage::createCode);
    connect(m_copyCode, &QPushButton::clicked, this,
            [this] { QApplication::clipboard()->setText(m_code->text()); });

    auto *codeRow = new QHBoxLayout;
    codeRow->addWidget(m_createCode);
    codeRow->addSpacing(12);
    codeRow->addWidget(m_code);
    codeRow->addWidget(m_copyCode);
    codeRow->addStretch();
    auto *pairLayout = new QVBoxLayout(pairBox);
    pairLayout->addWidget(pairHelp);
    pairLayout->addLayout(codeRow);
    pairLayout->addWidget(m_codeInfo);

    // --- Paired computers ---------------------------------------------
    auto *pairedBox = new QGroupBox(tr("Paired computers"), this);
    m_controllers->setHeaderLabels({tr("Name"), tr("Status"), tr("Last seen"), tr("Address")});
    m_controllers->setRootIsDecorated(false);
    m_controllers->setUniformRowHeights(true);
    m_controllers->setAllColumnsShowFocus(true);
    m_controllers->header()->resizeSection(0, 180);
    m_controllers->header()->resizeSection(1, 110);
    m_controllers->header()->resizeSection(2, 140);
    m_controllers->setMinimumHeight(120);
    connect(m_controllers, &QTreeWidget::itemSelectionChanged, this,
            &RemoteControlPage::updateControllerButtons);
    connect(m_rename, &QPushButton::clicked, this, &RemoteControlPage::renameController);
    connect(m_revoke, &QPushButton::clicked, this, &RemoteControlPage::revokeController);

    auto *pairedButtons = new QVBoxLayout;
    pairedButtons->addWidget(m_rename);
    pairedButtons->addWidget(m_revoke);
    pairedButtons->addStretch();
    auto *pairedLayout = new QHBoxLayout(pairedBox);
    pairedLayout->addWidget(m_controllers, 1);
    pairedLayout->addLayout(pairedButtons);

    auto *layout = new QVBoxLayout(this);
    layout->addWidget(listenerBox);
    layout->addWidget(pairBox);
    layout->addWidget(pairedBox, 1);

    connect(m_client, &DaemonClient::stateChanged, this, &RemoteControlPage::onClientState);
    connect(m_client->rpc(), &JsonRpcConnection::notificationReceived, this,
            [this](const QString &method, const QJsonValue &params) {
                if (method.startsWith("remote."_L1)
                    || DaemonClient::eventsDropped(method, params, {"remote"_L1}))
                    refresh();
            });
    onClientState();
}

RemoteControlPage::~RemoteControlPage()
{
    if (m_subscribed && m_client->state() == DaemonClient::State::Connected)
        m_client->rpc()->call(u"daemon.unsubscribe"_s,
                              QJsonObject{{u"topics"_s, QJsonArray{u"remote"_s}}}, nullptr,
                              [](const QJsonValue &) {});
}

void RemoteControlPage::onClientState()
{
    const bool connected = m_client->state() == DaemonClient::State::Connected;
    setEnabled(connected);
    if (!connected) {
        m_subscribed = false;
        m_codeTimer->stop();
        m_code->hide();
        m_copyCode->hide();
        m_codeInfo->clear();
        return;
    }
    m_client->rpc()->call(u"daemon.subscribe"_s,
                          QJsonObject{{u"topics"_s, QJsonArray{u"remote"_s}}}, this,
                          [this](const QJsonValue &) { m_subscribed = true; });
    refresh();
}

void RemoteControlPage::refresh()
{
    if (m_client->state() != DaemonClient::State::Connected)
        return;
    JsonRpcConnection *rpc = m_client->rpc();
    rpc->call(u"remote.status"_s, QJsonValue(), this,
              [this](const QJsonValue &v) { applyStatus(v.toObject()); });
    rpc->call(u"controllers.list"_s, QJsonValue(), this,
              [this](const QJsonValue &v) { applyControllers(v.toArray()); });
}

void RemoteControlPage::applyStatus(const QJsonObject &s)
{
    const bool firstOrUnchanged = m_lastStatus.isEmpty() || !m_apply->isEnabled();
    m_lastStatus = s;
    const bool managed = s.value("managedByCommandLine"_L1).toBool();
    m_listening = s.value("listening"_L1).toBool();

    // Don't overwrite the user's unapplied edits.
    if (firstOrUnchanged) {
        const QSignalBlocker block(m_enabled);
        m_enabled->setChecked(s.value("enabled"_L1).toBool());
        m_listen->setText(s.value("listen"_L1).toString());
        m_apply->setEnabled(false);
    }
    m_enabled->setEnabled(!managed);
    m_listen->setEnabled(!managed);
    m_apply->setVisible(!managed);

    QString text;
    QStyle::StandardPixmap icon = QStyle::SP_MessageBoxInformation;
    if (m_listening) {
        text = tr("Listening on %1.").arg(s.value("address"_L1).toString());
    } else if (const QString err = s.value("error"_L1).toString(); !err.isEmpty()) {
        text = tr("Not listening: %1").arg(err);
        icon = QStyle::SP_MessageBoxWarning;
    } else {
        text = tr("Off. Other computers can't connect.");
    }
    if (managed)
        text += u' ' + tr("Set by the daemon's --remote-listen option, so it can't be changed here.");
    m_statusIcon->setPixmap(style()->standardIcon(icon).pixmap(16, 16));
    m_status->setText(text);
    // On two lines, split at the middle colon: as one it's wider than the
    // dialog, and has no spaces to wrap at.
    QString fingerprint = s.value("fingerprint"_L1).toString();
    const QStringList groups = fingerprint.split(u':');
    if (groups.size() > 1) {
        const qsizetype half = (groups.size() + 1) / 2;
        fingerprint = groups.mid(0, half).join(u':') + u":\n"_s + groups.mid(half).join(u':');
    }
    m_fingerprint->setText(fingerprint);
    updateCodeExpiry();
}

void RemoteControlPage::changeEvent(QEvent *event)
{
    QWidget::changeEvent(event);
    if (event->type() != QEvent::PaletteChange)
        return;
    for (int i = 0; i < m_controllers->topLevelItemCount(); ++i)
        showConnected(m_controllers->topLevelItem(i));
}

// The dot for whether a controller is connected.
void RemoteControlPage::showConnected(QTreeWidgetItem *item)
{
    item->setIcon(1, StatusIcon::dot(item->data(1, Qt::UserRole).toBool() ? StatusIcon::online()
                                                                          : StatusIcon::offline()));
}

void RemoteControlPage::applyControllers(const QJsonArray &list)
{
    const QTreeWidgetItem *cur = m_controllers->currentItem();
    const QString selected = cur ? cur->data(0, Qt::UserRole).toString() : QString();
    m_controllers->clear();
    for (const QJsonValue &v : list) {
        const QJsonObject c = v.toObject();
        auto *item = new QTreeWidgetItem(m_controllers);
        const QString id = c.value("id"_L1).toString();
        item->setData(0, Qt::UserRole, id);
        item->setData(0, Qt::UserRole + 1, c.value("current"_L1).toBool());
        item->setText(0, c.value("name"_L1).toString());
        QString status = c.value("connected"_L1).toBool() ? tr("Connected") : tr("Not connected");
        if (c.value("current"_L1).toBool())
            status = tr("This computer");
        item->setText(1, status);
        item->setData(1, Qt::UserRole, c.value("connected"_L1).toBool());
        showConnected(item);
        const QDateTime seen = parseTime(c.value("lastSeenAt"_L1));
        item->setText(2, seen.isValid() ? formatTime(seen) : tr("Never"));
        item->setText(3, c.value("lastAddr"_L1).toString());
        item->setToolTip(0, tr("Paired %1").arg(formatTime(parseTime(c.value("createdAt"_L1)))));
        if (id == selected)
            m_controllers->setCurrentItem(item);
    }
    updateControllerButtons();
}

void RemoteControlPage::applyConfig()
{
    const QJsonObject params{{u"enabled"_s, m_enabled->isChecked()},
                             {u"listen"_s, m_listen->text().trimmed()}};
    m_apply->setEnabled(false);
    m_client->rpc()->call(
        u"remote.configure"_s, params, this,
        [this](const QJsonValue &v) {
            m_lastStatus = {};
            applyStatus(v.toObject());
        },
        [this](const RpcError &e) {
            m_apply->setEnabled(true);
            showError(tr("Couldn't change the remote control settings."), e.message);
        });
}

void RemoteControlPage::createCode()
{
    m_createCode->setEnabled(false);
    m_client->rpc()->call(
        u"remote.createPairingCode"_s, QJsonValue(), this,
        [this](const QJsonValue &v) {
            const QJsonObject o = v.toObject();
            m_createCode->setEnabled(true);
            m_code->setText(o.value("code"_L1).toString());
            m_codeExpires = parseTime(o.value("expiresAt"_L1));
            m_listening = o.value("listening"_L1).toBool();
            m_code->show();
            m_copyCode->show();
            m_codeTimer->start();
            updateCodeExpiry();
        },
        [this](const RpcError &e) {
            m_createCode->setEnabled(true);
            showError(tr("Couldn't create a pairing code."), e.message);
        });
}

void RemoteControlPage::updateCodeExpiry()
{
    if (!m_code->isVisible())
        return;
    const qint64 secs = QDateTime::currentDateTimeUtc().secsTo(m_codeExpires);
    if (secs <= 0) {
        m_codeTimer->stop();
        m_code->hide();
        m_copyCode->hide();
        m_codeInfo->setText(tr("The pairing code expired."));
        return;
    }
    QString text = tr("Expires in %1:%2.")
                       .arg(secs / 60)
                       .arg(secs % 60, 2, 10, QLatin1Char('0'));
    if (!m_listening)
        text += u' ' + tr("Remote control is off, so the code can't be used until you turn it on.");
    m_codeInfo->setText(text);
}

void RemoteControlPage::updateControllerButtons()
{
    const QTreeWidgetItem *item = m_controllers->currentItem();
    const bool has = item && item->isSelected();
    m_rename->setEnabled(has);
    m_revoke->setEnabled(has);
}

void RemoteControlPage::renameController()
{
    const QTreeWidgetItem *item = m_controllers->currentItem();
    if (!item)
        return;
    const QString id = item->data(0, Qt::UserRole).toString();
    bool ok = false;
    const QString name = QInputDialog::getText(this, tr("Rename Paired Computer"), tr("Name:"),
                                               QLineEdit::Normal, item->text(0), &ok)
                             .trimmed();
    if (!ok || name.isEmpty() || name == item->text(0))
        return;
    m_client->rpc()->call(
        u"controllers.rename"_s, QJsonObject{{u"id"_s, id}, {u"name"_s, name}}, this,
        [this](const QJsonValue &) { refresh(); },
        [this](const RpcError &e) { showError(tr("Couldn't rename the computer."), e.message); });
}

void RemoteControlPage::revokeController()
{
    const QTreeWidgetItem *item = m_controllers->currentItem();
    if (!item)
        return;
    const QString id = item->data(0, Qt::UserRole).toString();
    const bool self = item->data(0, Qt::UserRole + 1).toBool();

    QMessageBox box(QMessageBox::Warning, tr("Revoke Access"),
                    tr("Revoke access for \"%1\"?").arg(item->text(0)), QMessageBox::Cancel,
                    this);
    box.setInformativeText(self ? tr("This is the computer you're using. It will be disconnected "
                                     "and must be paired again to control this daemon.")
                                : tr("It will be disconnected and must be paired again to "
                                     "control this daemon."));
    QPushButton *revokeBtn = box.addButton(tr("&Revoke"), QMessageBox::DestructiveRole);
    box.setDefaultButton(QMessageBox::Cancel);
    box.exec();
    if (box.clickedButton() != revokeBtn)
        return;

    m_client->rpc()->call(
        u"controllers.revoke"_s, QJsonObject{{u"id"_s, id}}, this,
        [this](const QJsonValue &) { refresh(); },
        [this](const RpcError &e) { showError(tr("Couldn't revoke access."), e.message); });
}

void RemoteControlPage::showError(const QString &what, const QString &message)
{
    QMessageBox box(QMessageBox::Warning, tr("Remote Control"), what, QMessageBox::Ok, this);
    box.setInformativeText(message);
    box.exec();
}

PrivacyPage::PrivacyPage(FriendsService *friends, QWidget *parent)
    : QWidget(parent)
    , m_friends(friends)
    , m_acceptRequests(new QCheckBox(tr("&Accept friend requests"), this))
    , m_blocked(new QTreeWidget(this))
    , m_unblock(new QPushButton(tr("&Unblock"), this))
{
    auto *requestsBox = new QGroupBox(tr("Friend requests"), this);
    auto *requestsHelp = new QLabel(
        tr("When someone adds your friend code and can reach you, you get a request you can "
           "accept with one click, even if you haven't added theirs. When this is off, you only "
           "connect if both of you add the other's code, and your friends can't introduce you to "
           "others."),
        this);
    requestsHelp->setWordWrap(true);
    Ui::makeSecondary(requestsHelp);
    auto *requestsLayout = new QVBoxLayout(requestsBox);
    requestsLayout->addWidget(m_acceptRequests);
    requestsLayout->addWidget(requestsHelp);

    auto *blockedBox = new QGroupBox(tr("Blocked people"), this);
    auto *blockedHelp = new QLabel(tr("Friend requests from these people are ignored."), this);
    blockedHelp->setWordWrap(true);
    m_blocked->setHeaderLabels({tr("Name"), tr("Fingerprint"), tr("Blocked")});
    m_blocked->setRootIsDecorated(false);
    m_blocked->setUniformRowHeights(true);
    m_blocked->setAllColumnsShowFocus(true);
    m_blocked->header()->resizeSection(0, 180);
    m_blocked->header()->resizeSection(1, 180);
    m_unblock->setEnabled(false);
    connect(m_blocked, &QTreeWidget::itemSelectionChanged, this, [this] {
        const QTreeWidgetItem *item = m_blocked->currentItem();
        m_unblock->setEnabled(item && item->isSelected());
    });
    connect(m_unblock, &QPushButton::clicked, this, &PrivacyPage::unblock);
    auto *blockedButtons = new QVBoxLayout;
    blockedButtons->addWidget(m_unblock);
    blockedButtons->addStretch();
    auto *blockedRow = new QHBoxLayout;
    blockedRow->addWidget(m_blocked, 1);
    blockedRow->addLayout(blockedButtons);
    auto *blockedLayout = new QVBoxLayout(blockedBox);
    blockedLayout->addWidget(blockedHelp);
    blockedLayout->addLayout(blockedRow);

    auto *layout = new QVBoxLayout(this);
    layout->addWidget(requestsBox);
    layout->addWidget(blockedBox, 1);

    auto syncCheck = [this] {
        const QSignalBlocker block(m_acceptRequests);
        m_acceptRequests->setChecked(m_friends->acceptRequests());
    };
    syncCheck();
    connect(m_friends, &FriendsService::settingsChanged, this, syncCheck);
    connect(m_acceptRequests, &QCheckBox::toggled, this, [this, syncCheck](bool on) {
        m_friends->setAcceptRequests(on, this, [this, syncCheck](const RpcError *e) {
            if (!e)
                return;
            syncCheck();
            QMessageBox::warning(this, tr("Privacy"), Ui::sentence(e->message));
        });
    });
    connect(m_friends, &FriendsService::blockedChanged, this, &PrivacyPage::refreshBlocked);
    connect(m_friends, &FriendsService::loadedChanged, this, &PrivacyPage::refreshBlocked);
    refreshBlocked();
}

void PrivacyPage::refreshBlocked()
{
    m_friends->fetchBlocked(this, [this](const QList<BlockedPeer> &list) {
        m_blocked->clear();
        for (const BlockedPeer &b : list) {
            auto *item = new QTreeWidgetItem(m_blocked);
            item->setData(0, Qt::UserRole, b.id);
            item->setText(0, b.name.isEmpty() ? tr("(no name)") : b.name);
            item->setText(1, b.fingerprint);
            item->setFont(1, Ui::monospaceFont());
            item->setText(2, formatTime(b.blockedAt));
        }
        m_unblock->setEnabled(false);
    });
}

void PrivacyPage::unblock()
{
    const QTreeWidgetItem *item = m_blocked->currentItem();
    if (!item)
        return;
    m_friends->unblock(item->data(0, Qt::UserRole).toString(), this, [this](const RpcError *e) {
        if (e)
            QMessageBox::warning(this, tr("Privacy"), Ui::sentence(e->message));
    });
}

DownloadsSettingsPage::DownloadsSettingsPage(DaemonClient *client, TransfersService *transfers,
                                             QWidget *parent)
    : QWidget(parent)
    , m_client(client)
    , m_transfers(transfers)
    , m_dir(new QLineEdit(this))
    , m_change(new QPushButton(tr("C&hange…"), this))
    , m_share(new QCheckBox(tr("&Let friends see the download folder"), this))
    , m_shareNote(new QLabel(this))
    , m_maxActive(new QSpinBox(this))
    , m_uploadLimit(Ui::limitSpinBox(this))
    , m_downloadLimit(Ui::limitSpinBox(this))
    , m_uploadSlots(new QSpinBox(this))
    , m_scheduled(new QCheckBox(tr("Use &alternate limits at these times:"), this))
    , m_altUpload(Ui::limitSpinBox(this))
    , m_altDownload(Ui::limitSpinBox(this))
    , m_from(new QTimeEdit(this))
    , m_to(new QTimeEdit(this))
    , m_altState(new QLabel(this))
{
    auto *box = new QGroupBox(tr("Downloads"), this);
    m_dir->setReadOnly(true);
    m_dir->setToolTip(tr("Where downloads are saved, on the daemon's machine"));
    auto *dirRow = new QHBoxLayout;
    dirRow->addWidget(m_dir, 1);
    dirRow->addWidget(m_change);
    auto *dirHelp = new QLabel(
        tr("Relvia always indexes this folder, so it knows which files you already have. Partly "
           "downloaded files wait in a .relvia-incomplete folder inside it."),
        this);
    dirHelp->setWordWrap(true);
    Ui::makeSecondary(dirHelp);
    m_shareNote->setWordWrap(true);
    Ui::makeSecondary(m_shareNote);
    m_maxActive->setRange(1, 100);
    m_maxActive->setToolTip(tr("Downloads beyond this wait in the queue"));

    auto *form = new QFormLayout(box);
    auto *dirLabel = new QLabel(tr("Download &folder:"), this);
    dirLabel->setBuddy(m_change);
    form->addRow(dirLabel, dirRow);
    form->addRow(QString(), dirHelp);
    form->addRow(QString(), m_share);
    form->addRow(QString(), m_shareNote);
    auto *maxLabel = new QLabel(tr("Downloads &at once:"), this);
    maxLabel->setBuddy(m_maxActive);
    auto *maxRow = new QHBoxLayout;
    maxRow->addWidget(m_maxActive);
    maxRow->addStretch();
    form->addRow(maxLabel, maxRow);

    auto *speedBox = new QGroupBox(tr("Speed"), this);
    m_uploadLimit->setToolTip(tr("Most upload speed, to all friends together"));
    m_downloadLimit->setToolTip(tr("Most download speed, from all friends together"));
    m_uploadSlots->setRange(1, 256);
    m_uploadSlots->setToolTip(
        tr("How many pieces of files are sent at once. Friends downloading at the same time share "
           "them equally."));
    auto *speedForm = new QFormLayout(speedBox);
    auto addRow = [&](const QString &text, QSpinBox *spin) {
        auto *label = new QLabel(text, this);
        label->setBuddy(spin);
        auto *row = new QHBoxLayout;
        row->addWidget(spin);
        row->addStretch();
        speedForm->addRow(label, row);
    };
    addRow(tr("&Upload limit:"), m_uploadLimit);
    addRow(tr("Down&load limit:"), m_downloadLimit);
    addRow(tr("Upload &slots:"), m_uploadSlots);
    auto *speedHelp = new QLabel(
        tr("Limits for single friends are set on the Friends page (Speed Limits…)."), this);
    speedHelp->setWordWrap(true);
    Ui::makeSecondary(speedHelp);
    speedForm->addRow(QString(), speedHelp);

    // Alternate limits: e.g. slower while working, or overnight only.
    auto *altBox = new QGroupBox(tr("Alternate Limits"), this);
    m_altUpload->setToolTip(tr("Upload limit while the alternate limits apply"));
    m_altDownload->setToolTip(tr("Download limit while the alternate limits apply"));
    m_from->setDisplayFormat(QLocale().timeFormat(QLocale::ShortFormat));
    m_to->setDisplayFormat(QLocale().timeFormat(QLocale::ShortFormat));
    m_from->setAccessibleName(tr("From"));
    m_to->setAccessibleName(tr("Until"));
    auto *timeRow = new QHBoxLayout;
    auto *fromLabel = new QLabel(tr("&From"), this);
    fromLabel->setBuddy(m_from);
    auto *toLabel = new QLabel(tr("unti&l"), this);
    toLabel->setBuddy(m_to);
    timeRow->addWidget(fromLabel);
    timeRow->addWidget(m_from);
    timeRow->addWidget(toLabel);
    timeRow->addWidget(m_to);
    timeRow->addStretch();
    // Days in the locale's order, starting at its first day of the week.
    auto *dayRow = new QHBoxLayout;
    for (int n = 0; n < 7; ++n)
        m_days.append(nullptr);
    const int first = QLocale().firstDayOfWeek() % 7; // Qt: Monday = 1 … Sunday = 7
    for (int k = 0; k < 7; ++k) {
        const int n = (first + k) % 7;
        auto *day = new QCheckBox(QLocale().dayName(n == 0 ? 7 : n, QLocale::ShortFormat), this);
        day->setToolTip(QLocale().dayName(n == 0 ? 7 : n));
        m_days[n] = day;
        dayRow->addWidget(day);
    }
    dayRow->addStretch();
    auto *altForm = new QFormLayout(altBox);
    altForm->addRow(m_scheduled);
    altForm->addRow(QString(), timeRow);
    altForm->addRow(QString(), dayRow);
    auto addAltRow = [&](const QString &text, QSpinBox *spin) {
        auto *label = new QLabel(text, this);
        label->setBuddy(spin);
        auto *row = new QHBoxLayout;
        row->addWidget(spin);
        row->addStretch();
        altForm->addRow(label, row);
    };
    addAltRow(tr("U&pload limit:"), m_altUpload);
    addAltRow(tr("Do&wnload limit:"), m_altDownload);
    m_altState->setWordWrap(true);
    Ui::makeSecondary(m_altState);
    altForm->addRow(QString(), m_altState);

    auto *layout = new QVBoxLayout(this);
    layout->addWidget(box);
    layout->addWidget(speedBox);
    layout->addWidget(altBox);
    layout->addStretch();

    connect(m_scheduled, &QCheckBox::toggled, this, &DownloadsSettingsPage::applySchedule);
    connect(m_from, &QTimeEdit::editingFinished, this, &DownloadsSettingsPage::applySchedule);
    connect(m_to, &QTimeEdit::editingFinished, this, &DownloadsSettingsPage::applySchedule);
    for (QCheckBox *day : std::as_const(m_days))
        connect(day, &QCheckBox::toggled, this, &DownloadsSettingsPage::applySchedule);
    connect(m_altUpload, &QSpinBox::editingFinished, this, [this] {
        if (!m_updating && Ui::limitValue(m_altUpload) != m_transfers->settings().altUploadLimit)
            apply({.altUploadLimit = Ui::limitValue(m_altUpload)});
    });
    connect(m_altDownload, &QSpinBox::editingFinished, this, [this] {
        if (!m_updating && Ui::limitValue(m_altDownload) != m_transfers->settings().altDownloadLimit)
            apply({.altDownloadLimit = Ui::limitValue(m_altDownload)});
    });

    connect(m_change, &QPushButton::clicked, this, &DownloadsSettingsPage::chooseFolder);
    connect(m_share, &QCheckBox::toggled, this, [this](bool on) {
        if (!m_updating)
            apply({.shareDownloads = on});
    });
    connect(m_maxActive, &QSpinBox::editingFinished, this, [this] {
        if (!m_updating && m_maxActive->value() != m_transfers->settings().maxActive)
            apply({.maxActive = m_maxActive->value()});
    });
    connect(m_uploadSlots, &QSpinBox::editingFinished, this, [this] {
        if (!m_updating && m_uploadSlots->value() != m_transfers->settings().uploadSlots)
            apply({.uploadSlots = m_uploadSlots->value()});
    });
    connect(m_uploadLimit, &QSpinBox::editingFinished, this, [this] {
        if (!m_updating && Ui::limitValue(m_uploadLimit) != m_transfers->settings().uploadLimit)
            apply({.uploadLimit = Ui::limitValue(m_uploadLimit)});
    });
    connect(m_downloadLimit, &QSpinBox::editingFinished, this, [this] {
        if (!m_updating && Ui::limitValue(m_downloadLimit) != m_transfers->settings().downloadLimit)
            apply({.downloadLimit = Ui::limitValue(m_downloadLimit)});
    });
    connect(m_transfers, &TransfersService::settingsChanged, this, &DownloadsSettingsPage::refresh);
    connect(m_client, &DaemonClient::stateChanged, this, &DownloadsSettingsPage::refresh);
    refresh();
}

void DownloadsSettingsPage::refresh()
{
    const bool ready = m_client->state() == DaemonClient::State::Connected && m_transfers->hasSettings();
    setEnabled(ready);
    const DownloadSettings &s = m_transfers->settings();
    QScopedValueRollback guard(m_updating, true);
    m_dir->setText(s.dir);
    m_share->setChecked(s.shareDownloads);
    m_maxActive->setValue(s.maxActive);
    Ui::setLimitValue(m_uploadLimit, s.uploadLimit);
    Ui::setLimitValue(m_downloadLimit, s.downloadLimit);
    m_uploadSlots->setValue(s.uploadSlots);
    m_scheduled->setChecked(s.schedule.enabled);
    m_from->setTime(QTime(s.schedule.from / 60, s.schedule.from % 60));
    m_to->setTime(QTime(s.schedule.to / 60, s.schedule.to % 60));
    for (int n = 0; n < 7; ++n)
        m_days[n]->setChecked(s.schedule.days & (1 << n));
    Ui::setLimitValue(m_altUpload, s.altUploadLimit);
    Ui::setLimitValue(m_altDownload, s.altDownloadLimit);
    for (QWidget *w : {static_cast<QWidget *>(m_from), static_cast<QWidget *>(m_to)})
        w->setEnabled(s.schedule.enabled);
    for (QCheckBox *day : std::as_const(m_days))
        day->setEnabled(s.schedule.enabled);
    QString state;
    if (s.schedule.enabled) {
        state = s.altActive ? tr("The alternate limits apply now.")
                            : tr("The normal limits apply now.");
        if (s.schedule.from == s.schedule.to)
            state += u' ' + tr("The same start and end time means all day.");
        else if (s.schedule.to < s.schedule.from)
            state += u' ' + tr("The times run past midnight, into the next day.");
        if (!m_client->profile().isLocal())
            state += u' ' + tr("Times are in the time zone of the computer the daemon runs on.");
    }
    m_altState->setText(state);
    m_altState->setVisible(!state.isEmpty());
    QString note;
    if (!s.shareError.isEmpty())
        note = tr("Couldn't index the folder: %1").arg(Ui::sentence(s.shareError));
    else if (!s.sharePath.isEmpty() && s.sharePath != s.dir)
        note = tr("The folder is inside your share %1, so that share's visibility applies.")
                   .arg(s.sharePath);
    else if (s.shareId == 0)
        note = tr("It becomes a share when the first download starts.");
    m_shareNote->setText(note);
    m_shareNote->setVisible(!note.isEmpty());
    m_share->setEnabled(s.sharePath.isEmpty() || s.sharePath == s.dir);
}

LimitSchedule DownloadsSettingsPage::scheduleFromUi() const
{
    LimitSchedule s;
    s.enabled = m_scheduled->isChecked();
    s.from = m_from->time().hour() * 60 + m_from->time().minute();
    s.to = m_to->time().hour() * 60 + m_to->time().minute();
    s.days = 0;
    for (int n = 0; n < 7; ++n) {
        if (m_days[n]->isChecked())
            s.days |= 1 << n;
    }
    return s;
}

void DownloadsSettingsPage::applySchedule()
{
    if (m_updating)
        return;
    const LimitSchedule s = scheduleFromUi();
    if (s != m_transfers->settings().schedule)
        apply({.schedule = s});
}

void DownloadsSettingsPage::chooseFolder()
{
    const QString dir = FileActions::chooseDaemonFolder(m_client, this, m_change,
                                                        tr("Choose the Download Folder"), m_dir->text());
    if (!dir.isEmpty() && dir != m_dir->text())
        apply({.dir = dir});
}

void DownloadsSettingsPage::apply(const DownloadSettingsChange &change)
{
    m_transfers->setSettings(change, this, [this](const RpcError *e) {
        if (e) {
            QMessageBox::warning(this, tr("Downloads"), Ui::sentence(e->message));
            refresh();
        }
    });
}

SettingsDialog::SettingsDialog(DaemonClient *client, FriendsService *friends,
                               TransfersService *transfers, UpdateService *updates, QWidget *parent)
    : QDialog(parent)
{
    setWindowTitle(tr("Settings — %1").arg(client->profile().name));

    auto *tabs = new QTabWidget(this);
    tabs->setDocumentMode(true); // tabs over a line, like the main window's
    // Each page scrolls when it's taller than the dialog, rather than
    // having its fields squeezed to fit.
    auto add = [tabs](QWidget *page, const QString &name) {
        auto *scroll = new QScrollArea(tabs);
        scroll->setWidgetResizable(true);
        scroll->setFrameShape(QFrame::NoFrame);
        scroll->setHorizontalScrollBarPolicy(Qt::ScrollBarAlwaysOff);
        scroll->viewport()->setAutoFillBackground(false);
        page->setAutoFillBackground(false);
        scroll->setWidget(page);
        tabs->addTab(scroll, name);
    };
    auto *transfersPage = new DownloadsSettingsPage(client, transfers, tabs);
    add(new GeneralSettingsPage(client, friends, updates, tabs), tr("General"));
    add(transfersPage, tr("Transfers"));
    add(new SharingSettingsPage(client, tabs), tr("Sharing"));
    add(new NetworkSettingsPage(client, tabs), tr("Network"));
    add(new PrivacyPage(friends, tabs), tr("Privacy"));
    add(new RemoteControlPage(client, tabs), tr("Remote Control"));
    add(new AdvancedSettingsPage(client, tabs), tr("Advanced"));

    auto *buttons = new QDialogButtonBox(QDialogButtonBox::Close, this);
    connect(buttons, &QDialogButtonBox::rejected, this, &QDialog::reject);

    auto *layout = new QVBoxLayout(this);
    layout->addWidget(tabs);
    layout->addWidget(buttons);

    // Tall enough for the Transfers page without scrolling (Network, the
    // tallest, scrolls), where the screen has the room. The page is
    // measured at the width it gets: its wrapped text is taller when
    // narrower.
    const int width = 720;
    const QMargins m = layout->contentsMargins();
    const int pageWidth = width - m.left() - m.right();
    const int pageHeight = transfersPage->hasHeightForWidth() ? transfersPage->heightForWidth(pageWidth)
                                                              : transfersPage->sizeHint().height();
    int height = m.top() + tabs->tabBar()->sizeHint().height() + pageHeight + layout->spacing()
                 + buttons->sizeHint().height() + m.bottom();
    if (const QScreen *s = screen())
        height = std::min(height, s->availableGeometry().height() * 9 / 10);
    resize(width, std::max(height, 480));
}
