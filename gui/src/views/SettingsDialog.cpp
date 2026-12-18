// SPDX-License-Identifier: GPL-3.0-or-later
#include "views/SettingsDialog.h"

#include "client/DaemonClient.h"
#include "views/UiHelpers.h"

#include <QApplication>
#include <QCheckBox>
#include <QClipboard>
#include <QDialogButtonBox>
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
#include <QStyle>
#include <QTabWidget>
#include <QTimer>
#include <QTreeWidget>
#include <QVBoxLayout>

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
            [this](const QString &method, const QJsonValue &) {
                if (method.startsWith("remote."_L1))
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
    m_fingerprint->setText(s.value("fingerprint"_L1).toString());
    updateCodeExpiry();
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
        item->setIcon(1, Ui::statusDot(c.value("connected"_L1).toBool()
                                           ? QColor(0x2e, 0x9d, 0x4e)
                                           : palette().color(QPalette::PlaceholderText)));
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

SettingsDialog::SettingsDialog(DaemonClient *client, QWidget *parent)
    : QDialog(parent)
{
    setWindowTitle(tr("Settings — %1").arg(client->profile().name));

    auto *tabs = new QTabWidget(this);
    tabs->addTab(new RemoteControlPage(client, tabs), tr("Remote Control"));

    auto *buttons = new QDialogButtonBox(QDialogButtonBox::Close, this);
    connect(buttons, &QDialogButtonBox::rejected, this, &QDialog::reject);

    auto *layout = new QVBoxLayout(this);
    layout->addWidget(tabs);
    layout->addWidget(buttons);
    resize(680, 620);
}
