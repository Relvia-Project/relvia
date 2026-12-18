// SPDX-License-Identifier: GPL-3.0-or-later
#include "views/PairDialog.h"

#include "client/Pairing.h"
#include "views/UiHelpers.h"

#include <QDialogButtonBox>
#include <QFormLayout>
#include <QHBoxLayout>
#include <QLabel>
#include <QLineEdit>
#include <QProgressBar>
#include <QPushButton>
#include <QSpinBox>
#include <QStyle>
#include <QSysInfo>
#include <QVBoxLayout>

PairDialog::PairDialog(QWidget *parent)
    : QDialog(parent)
    , m_session(new PairingSession(this))
    , m_host(new QLineEdit(this))
    , m_port(new QSpinBox(this))
    , m_code(new QLineEdit(this))
    , m_name(new QLineEdit(this))
    , m_busy(new QProgressBar(this))
    , m_errorIcon(new QLabel(this))
    , m_message(new QLabel(this))
    , m_buttons(new QDialogButtonBox(QDialogButtonBox::Cancel, this))
{
    setWindowTitle(tr("Add Remote Daemon"));

    auto *intro = new QLabel(
        tr("Connect to Relvia running on another computer, such as a NAS or server.<br><br>"
           "On that computer, create a pairing code with <b>relvia pair</b>, or in the Relvia app "
           "with <b>File ▸ Settings ▸ Remote Control ▸ Create Pairing Code</b>."),
        this);
    intro->setWordWrap(true);

    m_host->setPlaceholderText(tr("Host name or IP address"));
    m_port->setRange(1, 65535);
    m_port->setValue(ConnectionProfile::DefaultRemotePort);
    m_port->setGroupSeparatorShown(false);

    m_code->setPlaceholderText(QStringLiteral("XXXX-XXXX-XXXX"));
    m_code->setFont(Ui::monospaceFont());
    m_code->setMaxLength(20);

    m_name->setText(QSysInfo::machineHostName());
    m_name->setMaxLength(64);
    auto *nameHint = new QLabel(tr("Shown on the daemon so you can recognize this computer."), this);
    nameHint->setWordWrap(true);
    Ui::makeSecondary(nameHint);

    auto *form = new QFormLayout;
    form->addRow(tr("&Address:"), m_host);
    form->addRow(tr("&Port:"), m_port);
    form->addRow(tr("Pairing &code:"), m_code);
    form->addRow(tr("This computer's &name:"), m_name);
    form->addRow(QString(), nameHint);

    m_busy->setRange(0, 0);
    m_busy->setTextVisible(false);
    m_busy->setMaximumWidth(120);
    m_busy->hide();
    m_errorIcon->setPixmap(style()->standardIcon(QStyle::SP_MessageBoxWarning).pixmap(16, 16));
    m_errorIcon->hide();
    m_message->setWordWrap(true);
    m_message->setTextInteractionFlags(Qt::TextSelectableByMouse);

    auto *statusRow = new QHBoxLayout;
    statusRow->addWidget(m_busy, 0, Qt::AlignTop);
    statusRow->addWidget(m_errorIcon, 0, Qt::AlignTop);
    statusRow->addWidget(m_message, 1);

    m_pairButton = m_buttons->addButton(tr("&Pair"), QDialogButtonBox::AcceptRole);
    m_pairButton->setDefault(true);
    connect(m_buttons, &QDialogButtonBox::accepted, this, &PairDialog::startPairing);
    connect(m_buttons, &QDialogButtonBox::rejected, this, [this] {
        m_session->cancel();
        reject();
    });

    auto *layout = new QVBoxLayout(this);
    layout->addWidget(intro);
    layout->addSpacing(6);
    layout->addLayout(form);
    layout->addLayout(statusRow);
    layout->addStretch();
    layout->addWidget(m_buttons);
    setMinimumWidth(460);

    for (QLineEdit *e : {m_host, m_code, m_name})
        connect(e, &QLineEdit::textChanged, this, &PairDialog::updateButtons);

    connect(m_session, &PairingSession::succeeded, this,
            [this](const ConnectionProfile &p, const DaemonStatus &) {
                m_result = p;
                if (!m_existing.id.isEmpty()) {
                    m_result.id = m_existing.id;
                    m_result.name = m_existing.name;
                }
                setBusy(false);
                accept();
            });
    connect(m_session, &PairingSession::failed, this, [this](const QString &msg) {
        setBusy(false);
        showError(msg);
    });
    updateButtons();
}

void PairDialog::setExistingProfile(const ConnectionProfile &profile)
{
    m_existing = profile;
    setWindowTitle(tr("Pair Again with %1").arg(profile.name));
    m_host->setText(profile.host);
    m_port->setValue(profile.port);
    m_code->setFocus();
}

void PairDialog::updateButtons()
{
    m_pairButton->setEnabled(!m_host->text().trimmed().isEmpty()
                             && !Pairing::normalizeCode(m_code->text()).isEmpty()
                             && !m_busy->isVisible());
}

void PairDialog::startPairing()
{
    setBusy(true);
    m_message->setText(tr("Connecting to %1…").arg(m_host->text().trimmed()));
    m_session->start(m_host->text().trimmed(), quint16(m_port->value()), m_code->text(),
                     m_name->text());
}

void PairDialog::setBusy(bool busy)
{
    m_busy->setVisible(busy);
    m_errorIcon->hide();
    for (QWidget *w : {static_cast<QWidget *>(m_host), static_cast<QWidget *>(m_port),
                       static_cast<QWidget *>(m_code), static_cast<QWidget *>(m_name)})
        w->setEnabled(!busy);
    if (!busy)
        m_message->clear();
    updateButtons();
}

void PairDialog::showError(const QString &message)
{
    m_errorIcon->show();
    m_message->setText(message);
}
