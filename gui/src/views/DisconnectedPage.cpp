// SPDX-License-Identifier: GPL-3.0-or-later
#include "views/DisconnectedPage.h"

#include "client/ConnectionProfile.h"
#include "client/Endpoint.h"
#include "views/UiHelpers.h"

#include <QDir>
#include <QHBoxLayout>
#include <QLabel>
#include <QProgressBar>
#include <QPushButton>
#include <QStyle>
#include <QTimer>
#include <QVBoxLayout>

DisconnectedPage::DisconnectedPage(DaemonClient *client, ProfileStore *profiles, QWidget *parent)
    : QWidget(parent)
    , m_client(client)
    , m_profiles(profiles)
    , m_icon(new QLabel(this))
    , m_busy(new QProgressBar(this))
    , m_title(new QLabel(this))
    , m_detail(new QLabel(this))
    , m_endpoint(new QLabel(this))
    , m_retry(new QPushButton(tr("&Retry Now"), this))
    , m_pairAgain(new QPushButton(tr("&Pair Again…"), this))
    , m_manage(new QPushButton(tr("&Manage Connections…"), this))
    , m_countdown(new QTimer(this))
{
    m_icon->setPixmap(style()->standardIcon(QStyle::SP_MessageBoxWarning).pixmap(48, 48));
    m_icon->setAlignment(Qt::AlignHCenter);

    m_busy->setRange(0, 0); // indeterminate
    m_busy->setTextVisible(false);
    m_busy->setFixedWidth(220);

    Ui::makeHeading(m_title);
    m_title->setAlignment(Qt::AlignHCenter);

    m_detail->setWordWrap(true);
    m_detail->setAlignment(Qt::AlignHCenter);

    m_endpoint->setAlignment(Qt::AlignHCenter);
    m_endpoint->setTextInteractionFlags(Qt::TextSelectableByMouse);
    Ui::makeSecondary(m_endpoint);

    m_retry->setDefault(true);
    connect(m_retry, &QPushButton::clicked, this, [this] {
        if (m_client->problem() == DaemonClient::Problem::NoToken) {
            Q_EMIT readTokenRequested();
            refresh(); // still no key: the reason may have changed
        } else {
            m_client->reconnectNow();
        }
    });
    connect(m_pairAgain, &QPushButton::clicked, this, &DisconnectedPage::pairAgainRequested);
    connect(m_manage, &QPushButton::clicked, this, &DisconnectedPage::manageConnectionsRequested);

    auto *buttons = new QHBoxLayout;
    buttons->addStretch();
    buttons->addWidget(m_pairAgain);
    buttons->addWidget(m_retry);
    buttons->addWidget(m_manage);
    buttons->addStretch();

    auto *layout = new QVBoxLayout(this);
    layout->addStretch(2);
    layout->addWidget(m_icon);
    layout->addWidget(m_busy, 0, Qt::AlignHCenter);
    layout->addSpacing(8);
    layout->addWidget(m_title);
    layout->addWidget(m_detail, 0, Qt::AlignHCenter);
    layout->addSpacing(12);
    layout->addLayout(buttons);
    layout->addSpacing(12);
    layout->addWidget(m_endpoint);
    layout->addStretch(3);

    // Updates the "retrying in N s" text.
    m_countdown->setInterval(1000);
    connect(m_countdown, &QTimer::timeout, this, &DisconnectedPage::refresh);
    connect(m_client, &DaemonClient::stateChanged, this, &DisconnectedPage::refresh);
    refresh();
}

void DisconnectedPage::refresh()
{
    using State = DaemonClient::State;
    const State state = m_client->state();
    const bool busy = state == State::Connecting || state == State::StartingDaemon;

    m_icon->setVisible(!busy);
    m_busy->setVisible(busy);
    const ConnectionProfile &profile = m_client->profile();
    const DaemonClient::Problem problem = m_client->problem();
    using TokenStatus = SecretStore::Secret::Status;
    const TokenStatus tokenStatus = problem == DaemonClient::Problem::NoToken
                                        ? m_profiles->tokenStatus(profile.id)
                                        : TokenStatus::Found;
    const QString keychain = m_profiles->secretStoreName();
    const bool canLaunch = !m_client->daemonExecutable().isEmpty();
    m_retry->setVisible(!busy);
    if (problem == DaemonClient::Problem::Stopped)
        m_retry->setText(canLaunch ? tr("&Start Daemon") : tr("&Retry Now"));
    else if (problem == DaemonClient::Problem::NoToken
             || problem == DaemonClient::Problem::ServiceDenied
             || problem == DaemonClient::Problem::ServiceSignIn)
        m_retry->setText(tr("&Try Again"));
    else
        m_retry->setText(tr("&Retry Now"));
    m_pairAgain->setVisible(!busy && !profile.isLocal()
                            && (problem == DaemonClient::Problem::NotAuthorized
                                || problem == DaemonClient::Problem::IdentityChanged
                                || problem == DaemonClient::Problem::NoToken));
    // Pairing again won't help while the keychain is merely locked.
    m_pairAgain->setDefault(m_pairAgain->isVisible() && tokenStatus != TokenStatus::Unavailable);
    m_retry->setDefault(!m_pairAgain->isDefault());
    m_manage->setVisible(!busy);
    if (!profile.isLocal())
        m_endpoint->setText(tr("Daemon: %1").arg(profile.target()));
    else if (m_client->viaService())
        m_endpoint->setText(tr("Endpoint: %1 (the Relvia service)").arg(Endpoint::serviceLocal()));
    else
        m_endpoint->setText(tr("Endpoint: %1").arg(QDir::toNativeSeparators(profile.target())));

    switch (state) {
    case State::Connecting:
        m_title->setText(profile.isLocal() ? tr("Connecting to the Relvia daemon…")
                                           : tr("Connecting to %1…").arg(profile.name));
        m_detail->clear();
        break;
    case State::StartingDaemon:
        m_title->setText(tr("Starting the Relvia daemon…"));
        m_detail->clear();
        break;
    case State::Disconnected: {
        QString detail = m_client->lastError();
        switch (problem) {
        case DaemonClient::Problem::NotAuthorized:
            m_title->setText(tr("%1 no longer accepts this computer").arg(profile.name));
            detail = tr("Its access was probably revoked on the daemon. Pair again with a new "
                        "pairing code to reconnect.");
            break;
        case DaemonClient::Problem::IdentityChanged:
            m_title->setText(tr("%1 isn't the daemon this computer paired with").arg(profile.name));
            detail = tr("The daemon at %1 presented a different identity than when you paired. "
                        "If its settings were reset or it was reinstalled, pair again. Otherwise "
                        "something else may be answering at that address.")
                         .arg(profile.target());
            break;
        case DaemonClient::Problem::NoToken:
            if (tokenStatus == TokenStatus::NotFound) {
                m_title->setText(tr("The key for %1 is missing").arg(profile.name));
                detail = tr("%1 no longer has this connection's key. Pair again with a new "
                            "pairing code to reconnect.")
                             .arg(keychain);
            } else {
                m_title->setText(tr("Relvia can't read the key for %1").arg(profile.name));
                detail = keychain.isEmpty()
                             ? tr("No keychain is running yet to read this connection's key "
                                  "from. Try again once you're fully signed in.")
                             : tr("%1 is locked, or didn't let Relvia read this connection's "
                                  "key. Unlock it, then try again.")
                                   .arg(keychain);
            }
            break;
        case DaemonClient::Problem::ServiceDenied:
            m_title->setText(tr("Your account can't use the Relvia service"));
            break; // lastError says how to get access
        case DaemonClient::Problem::ServiceSignIn:
            m_title->setText(tr("Sign in again to use the Relvia service"));
            break;
        case DaemonClient::Problem::IncompatibleVersion:
            m_title->setText(profile.isLocal()
                                 ? tr("The Relvia daemon doesn't match this version of Relvia")
                                 : tr("%1 doesn't match this version of Relvia").arg(profile.name));
            break; // lastError says which side to update
        case DaemonClient::Problem::Stopped:
            m_title->setText(tr("The Relvia daemon is stopped"));
            detail = canLaunch ? tr("Friends can't download from you until it runs again. Click "
                                    "Start Daemon to start it.")
                               : tr("Friends can't download from you until it runs again. Start "
                                    "it the way it was started before, then click Retry Now.");
            break;
        case DaemonClient::Problem::None:
            m_title->setText(profile.isLocal() ? tr("Not connected to the Relvia daemon")
                                               : tr("Not connected to %1").arg(profile.name));
            break;
        }
        if (const int secs = m_client->secondsUntilRetry(); secs > 0) {
            if (!detail.isEmpty())
                detail += u'\n';
            // Explicit forms until translations (with numerus rules) exist.
            detail += secs == 1 ? tr("Retrying in 1 second.")
                                : tr("Retrying in %1 seconds.").arg(secs);
        }
        m_detail->setText(detail);
        Ui::fixWrappedLabelWidth(m_detail, 460);
        break;
    }
    case State::Connected:
        break;
    }

    if (state == State::Disconnected) {
        if (!m_countdown->isActive())
            m_countdown->start();
    } else {
        m_countdown->stop();
    }
}
