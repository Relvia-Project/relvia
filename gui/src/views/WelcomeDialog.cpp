// SPDX-License-Identifier: GPL-3.0-or-later
#include "views/WelcomeDialog.h"

#include "views/ChoiceButton.h"
#include "views/UiHelpers.h"

#include <QCommandLinkButton>
#include <QDialogButtonBox>
#include <QLabel>
#include <QVBoxLayout>

#ifdef Q_OS_MACOS
using LinkButton = ChoiceButton;
#else
using LinkButton = QCommandLinkButton; // looks native on Windows
#endif

WelcomeDialog::WelcomeDialog(bool localDaemonAvailable, QWidget *parent)
    : QDialog(parent)
{
    setWindowTitle(tr("Welcome to Relvia"));

    auto *heading = new QLabel(tr("Welcome to Relvia"), this);
    Ui::makeHeading(heading, 1.5);

    auto *intro = new QLabel(
        tr("Relvia shares files with your friends. The sharing is done by the Relvia daemon, "
           "which can run on this computer or on another one, such as a NAS, that you control "
           "from here."),
        this);
    intro->setWordWrap(true);

    auto *local = new LinkButton(tr("Run Relvia on this computer"),
                                 tr("Share and download files on this computer."), this);
    connect(local, &QCommandLinkButton::clicked, this, [this] {
        m_choice = Choice::ThisComputer;
        accept();
    });
    local->setVisible(localDaemonAvailable);

    auto *remote = new LinkButton(
        tr("Connect to a daemon on another computer"),
        tr("Control Relvia running on a NAS or server. You'll need a pairing code from it."), this);
    connect(remote, &QCommandLinkButton::clicked, this, [this] {
        m_choice = Choice::RemoteDaemon;
        accept();
    });

    auto *notInstalled = new QLabel(
        tr("The Relvia daemon isn't installed on this computer, so Relvia can only control a "
           "daemon running elsewhere."),
        this);
    notInstalled->setWordWrap(true);
    Ui::makeSecondary(notInstalled);
    notInstalled->setVisible(!localDaemonAvailable);

    auto *buttons = new QDialogButtonBox(QDialogButtonBox::Close, this);
    buttons->button(QDialogButtonBox::Close)->setText(tr("&Quit"));
    connect(buttons, &QDialogButtonBox::rejected, this, &QDialog::reject);

    auto *layout = new QVBoxLayout(this);
    layout->addWidget(heading);
    layout->addWidget(intro);
    layout->addSpacing(8);
    layout->addWidget(local);
    layout->addWidget(remote);
    layout->addWidget(notInstalled);
    layout->addStretch();
    layout->addWidget(buttons);
    setMinimumWidth(480);
}
