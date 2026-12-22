// SPDX-License-Identifier: GPL-3.0-or-later
#include "views/SettingsDialog.h"

#include "client/DaemonClient.h"
#include "client/JsonRpcConnection.h"
#include "client/RpcError.h"
#include "views/UiHelpers.h"

#include <QFormLayout>
#include <QGroupBox>
#include <QHBoxLayout>
#include <QJsonArray>
#include <QJsonObject>
#include <QLabel>
#include <QMessageBox>
#include <QPlainTextEdit>
#include <QPushButton>
#include <QScopedValueRollback>
#include <QSpinBox>
#include <QVBoxLayout>

using namespace Qt::StringLiterals;

namespace {

QStringList patternsFrom(const QString &text)
{
    QStringList out;
    for (const QString &line : text.split(u'\n')) {
        const QString p = line.trimmed();
        if (!p.isEmpty())
            out << p;
    }
    return out;
}

} // namespace

SharingSettingsPage::SharingSettingsPage(DaemonClient *client, QWidget *parent)
    : QWidget(parent)
    , m_client(client)
    , m_ignore(new QPlainTextEdit(this))
    , m_applyIgnore(new QPushButton(tr("&Apply"), this))
    , m_defaults(new QLabel(this))
    , m_rescan(new QSpinBox(this))
{
    auto *ignoreBox = new QGroupBox(tr("Never Share"), this);
    auto *intro = new QLabel(tr("Files and folders with these names are left out of every shared folder, "
                                "one name per line. Use * for any text and ? for any one character, "
                                "for example <b>*.iso</b> or <b>Private</b>."),
                             this);
    intro->setWordWrap(true);
    m_ignore->setPlaceholderText(tr("*.nfo\nSample"));
    m_ignore->setTabChangesFocus(true);
    m_ignore->setFixedHeight(m_ignore->fontMetrics().lineSpacing() * 6 + 12);
    m_defaults->setWordWrap(true);
    Ui::makeSecondary(m_defaults);
    m_applyIgnore->setEnabled(false);
    auto *applyRow = new QHBoxLayout;
    applyRow->addWidget(m_defaults, 1);
    applyRow->addWidget(m_applyIgnore, 0, Qt::AlignTop);
    auto *ignoreLayout = new QVBoxLayout(ignoreBox);
    ignoreLayout->addWidget(intro);
    ignoreLayout->addWidget(m_ignore);
    ignoreLayout->addLayout(applyRow);

    auto *rescanBox = new QGroupBox(tr("Checking for Changes"), this);
    auto *rescanForm = new QFormLayout(rescanBox);
    m_rescan->setRange(0, 720);
    m_rescan->setSpecialValueText(tr("Never"));
    m_rescan->setSuffix(tr(" hours"));
    m_rescan->setKeyboardTracking(false);
    rescanForm->addRow(tr("Check all shared folders every:"), m_rescan);
    auto *rescanNote = new QLabel(tr("Changes are normally noticed as they happen. This full check catches "
                                     "any that were missed, for example on network drives. A shared folder "
                                     "can set its own interval on the My Shares page."),
                                  this);
    rescanNote->setWordWrap(true);
    Ui::makeSecondary(rescanNote);
    rescanForm->addRow(rescanNote);

    auto *layout = new QVBoxLayout(this);
    layout->addWidget(ignoreBox);
    layout->addWidget(rescanBox);
    layout->addStretch(1);

    connect(m_ignore, &QPlainTextEdit::textChanged, this, [this] {
        if (!m_updating)
            m_applyIgnore->setEnabled(patternsFrom(m_ignore->toPlainText()) != m_savedIgnore);
    });
    connect(m_applyIgnore, &QPushButton::clicked, this, [this] {
        apply(QJsonObject{{u"ignore"_s, QJsonArray::fromStringList(patternsFrom(m_ignore->toPlainText()))}});
    });
    connect(m_rescan, &QSpinBox::valueChanged, this, [this](int hours) {
        if (!m_updating)
            apply(QJsonObject{{u"rescanMinutes"_s, hours * 60}});
    });
    connect(m_client, &DaemonClient::stateChanged, this, &SharingSettingsPage::refresh);
    connect(m_client->rpc(), &JsonRpcConnection::notificationReceived, this,
            [this](const QString &method, const QJsonValue &params) {
                if (method == "index.settingsChanged"_L1)
                    showSettings(params.toObject());
            });
    refresh();
}

void SharingSettingsPage::refresh()
{
    const bool connected = m_client->state() == DaemonClient::State::Connected;
    setEnabled(connected);
    if (!connected)
        return;
    m_client->rpc()->call(u"index.getSettings"_s, QJsonValue(), this,
                          [this](const QJsonValue &v) { showSettings(v.toObject()); });
}

void SharingSettingsPage::showSettings(const QJsonObject &s)
{
    QScopedValueRollback guard(m_updating, true);
    m_savedIgnore.clear();
    for (const QJsonValue &p : s.value("ignore"_L1).toArray())
        m_savedIgnore << p.toString();
    m_ignore->setPlainText(m_savedIgnore.join(u'\n'));
    m_applyIgnore->setEnabled(false);
    QStringList defaults;
    for (const QJsonValue &p : s.value("defaultIgnore"_L1).toArray())
        defaults << p.toString();
    m_defaults->setText(tr("Always left out: hidden files and folders, and %1.").arg(defaults.join(u", "_s)));
    const int minutes = s.value("rescanMinutes"_L1).toInt();
    m_rescan->setValue(minutes == 0 ? 0 : qMax(1, (minutes + 30) / 60));
}

void SharingSettingsPage::apply(const QJsonObject &change)
{
    m_client->rpc()->call(
        u"index.setSettings"_s, change, this, [this](const QJsonValue &v) { showSettings(v.toObject()); },
        [this](const RpcError &e) {
            QMessageBox::warning(this, tr("Sharing"), Ui::sentence(e.message));
            if (e.code != RpcError::InvalidParams)
                refresh();
        });
}
