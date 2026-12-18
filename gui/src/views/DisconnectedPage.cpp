// SPDX-License-Identifier: GPL-3.0-or-later
#include "views/DisconnectedPage.h"

#include "views/UiHelpers.h"

#include <QDir>
#include <QLabel>
#include <QProgressBar>
#include <QPushButton>
#include <QStyle>
#include <QTimer>
#include <QVBoxLayout>

DisconnectedPage::DisconnectedPage(DaemonClient *client, QWidget *parent)
    : QWidget(parent)
    , m_client(client)
    , m_icon(new QLabel(this))
    , m_busy(new QProgressBar(this))
    , m_title(new QLabel(this))
    , m_detail(new QLabel(this))
    , m_endpoint(new QLabel(this))
    , m_retry(new QPushButton(tr("&Retry Now"), this))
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
    connect(m_retry, &QPushButton::clicked, m_client, &DaemonClient::reconnectNow);

    auto *layout = new QVBoxLayout(this);
    layout->addStretch(2);
    layout->addWidget(m_icon);
    layout->addWidget(m_busy, 0, Qt::AlignHCenter);
    layout->addSpacing(8);
    layout->addWidget(m_title);
    layout->addWidget(m_detail, 0, Qt::AlignHCenter);
    layout->addSpacing(12);
    layout->addWidget(m_retry, 0, Qt::AlignHCenter);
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
    m_retry->setVisible(!busy);
    m_endpoint->setText(tr("Endpoint: %1").arg(QDir::toNativeSeparators(m_client->endpoint())));

    switch (state) {
    case State::Connecting:
        m_title->setText(tr("Connecting to the Relvia daemon…"));
        m_detail->clear();
        break;
    case State::StartingDaemon:
        m_title->setText(tr("Starting the Relvia daemon…"));
        m_detail->clear();
        break;
    case State::Disconnected: {
        m_title->setText(tr("Not connected to the Relvia daemon"));
        QString detail = m_client->lastError();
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
