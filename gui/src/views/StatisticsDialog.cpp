// SPDX-License-Identifier: GPL-3.0-or-later
#include "views/StatisticsDialog.h"

#include "client/DaemonClient.h"
#include "client/Statistics.h"
#include "client/Transfers.h"
#include "views/UiHelpers.h"

#include <QDialogButtonBox>
#include <QFormLayout>
#include <QLabel>
#include <QLocale>
#include <QTimer>
#include <QVBoxLayout>

using namespace Qt::StringLiterals;

namespace {
constexpr int RefreshMs = 2000;

// Two decimals, so that totals in TiB still visibly grow.
QString total(qint64 bytes)
{
    return QLocale().formattedDataSize(bytes, 2, QLocale::DataSizeIecFormat);
}

QString peak(qint64 bytesPerSec)
{
    return bytesPerSec > 0 ? TransferFormat::rate(double(bytesPerSec)) : u"–"_s;
}
} // namespace

StatisticsDialog::StatisticsDialog(DaemonClient *client, QWidget *parent)
    : QDialog(parent)
    , m_client(client)
    , m_network(new QLabel(this))
    , m_files(new QLabel(this))
    , m_onlyCopies(new QLabel(this))
    , m_showOnlyCopies(new QLabel(u"<a href=\"show\">%1</a>"_s.arg(tr("Show")), this))
    , m_sent(new QLabel(this))
    , m_received(new QLabel(this))
    , m_relayed(new QLabel(this))
    , m_peakSent(new QLabel(this))
    , m_peakReceived(new QLabel(this))
    , m_note(new QLabel(this))
{
    setWindowTitle(tr("Statistics"));
    m_network->setObjectName("network"_L1);
    m_files->setObjectName("files"_L1);
    m_onlyCopies->setObjectName("onlyCopies"_L1);
    m_showOnlyCopies->setObjectName("showOnlyCopies"_L1);
    m_sent->setObjectName("sent"_L1);
    m_received->setObjectName("received"_L1);
    m_relayed->setObjectName("relayed"_L1);
    m_peakSent->setObjectName("peakSent"_L1);
    m_peakReceived->setObjectName("peakReceived"_L1);
    m_note->setObjectName("note"_L1);

    auto *form = new QFormLayout;
    form->setHorizontalSpacing(24);
    const auto addRow = [this, form](const QString &name, QLabel *value) {
        value->setTextInteractionFlags(Qt::TextSelectableByMouse);
        value->setAlignment(Qt::AlignRight | Qt::AlignVCenter);
        value->setMinimumWidth(value->fontMetrics().horizontalAdvance(u"0,000.00 MiB/s"_s));
        form->addRow(new QLabel(name, this), value);
    };
    addRow(tr("Unique network size:"), m_network);
    addRow(tr("Unique files:"), m_files);
    const QString networkHelp = tr("Everything you and your friends share. Identical files are counted once. "
                                   "It includes what your friends share with you, even while they're offline. "
                                   "Calculated when you open this window.");
    const bool hasNetwork = m_client->state() == DaemonClient::State::Connected
        && m_client->status().has("stats.network"_L1);
    for (QLabel *l : {m_network, m_files}) {
        l->setToolTip(networkHelp);
        form->labelForField(l)->setToolTip(networkHelp);
        form->setRowVisible(l, hasNetwork);
    }
    // With a link to them.
    const bool hasOnlyCopies = m_client->state() == DaemonClient::State::Connected
        && m_client->status().has("onlyCopies"_L1);
    addRow(tr("Not shared by any friend:"), m_onlyCopies);
    // Room for what comes later: the dialog doesn't grow for it.
    m_onlyCopies->setMinimumWidth(m_onlyCopies->fontMetrics().horizontalAdvance(
        tr("%1 in %2 files").arg(u"0,000.00 GiB"_s, u"00,000,000"_s)));
    form->addRow(QString(), m_showOnlyCopies);
    m_showOnlyCopies->setAlignment(Qt::AlignRight | Qt::AlignVCenter);
    m_showOnlyCopies->setTextInteractionFlags(Qt::LinksAccessibleByMouse | Qt::LinksAccessibleByKeyboard);
    m_showOnlyCopies->setAccessibleName(tr("Show the files no friend shares"));
    connect(m_showOnlyCopies, &QLabel::linkActivated, this, &StatisticsDialog::showOnlyCopies);
    const QString onlyHelp = tr("Files in your shares that no friend shares a copy of with you. Friends may have "
                                "copies in folders they don't share, and changed files count as different ones.");
    m_onlyCopies->setToolTip(onlyHelp);
    form->labelForField(m_onlyCopies)->setToolTip(onlyHelp);
    form->setRowVisible(m_onlyCopies, hasOnlyCopies);
    form->setRowVisible(m_showOnlyCopies, hasOnlyCopies);
    addRow(tr("Sent to friends:"), m_sent);
    addRow(tr("Received from friends:"), m_received);
    addRow(tr("Relayed between friends:"), m_relayed);
    const QString relayHelp = tr("What you passed on between friends who can't reach each other. "
                                 "It crosses your connection twice, in and out, but is counted once.");
    m_relayed->setToolTip(relayHelp);
    form->labelForField(m_relayed)->setToolTip(relayHelp);
    addRow(tr("Highest upload speed:"), m_peakSent);
    addRow(tr("Highest download speed:"), m_peakReceived);
    form->setFieldGrowthPolicy(QFormLayout::AllNonFixedFieldsGrow);

    Ui::makeSecondary(m_note);

    auto *buttons = new QDialogButtonBox(QDialogButtonBox::Close, this);
    connect(buttons, &QDialogButtonBox::rejected, this, &QDialog::reject);

    auto *layout = new QVBoxLayout(this);
    layout->addLayout(form);
    layout->addSpacing(4);
    layout->addWidget(m_note);
    layout->addStretch();
    layout->addWidget(buttons);

    auto *timer = new QTimer(this);
    timer->setInterval(RefreshMs);
    connect(timer, &QTimer::timeout, this, &StatisticsDialog::refresh);
    timer->start();
    connect(m_client, &DaemonClient::stateChanged, this, &StatisticsDialog::refresh);
    clear({});
    refresh();
    fetchNetworkSize();
    if (hasOnlyCopies) {
        m_onlyCopies->setText(tr("Calculating…"));
        fetchOnlyCopies();
    }
}

bool StatisticsDialog::isSupported(const DaemonClient *client)
{
    return client->state() == DaemonClient::State::Connected && client->status().has("stats"_L1);
}

void StatisticsDialog::clear(const QString &note)
{
    for (QLabel *l : {m_network, m_files, m_onlyCopies, m_sent, m_received, m_relayed, m_peakSent, m_peakReceived})
        l->setText(u"–"_s);
    m_note->setText(note);
}

void StatisticsDialog::refresh()
{
    if (m_client->state() != DaemonClient::State::Connected) {
        clear(tr("Not connected to a daemon."));
        return;
    }
    if (!isSupported(m_client)) {
        clear(tr("The daemon needs an update for this."));
        return;
    }
    m_client->rpc()->call(u"stats.get"_s, QJsonValue(), this, [this](const QJsonValue &v) {
        const Statistics s = Statistics::fromJson(v.toObject());
        m_sent->setText(total(s.sentBytes));
        m_received->setText(total(s.receivedBytes));
        m_relayed->setText(total(s.relayedBytes));
        m_peakSent->setText(peak(s.peakSentPerSec));
        m_peakReceived->setText(peak(s.peakReceivedPerSec));
        m_note->setText(s.since.isValid()
                            ? tr("Transfers counted since %1.")
                                  .arg(QLocale().toString(s.since.toLocalTime().date(), QLocale::LongFormat))
                            : QString());
    });
}

// Called once, not from refresh(): see the class comment.
void StatisticsDialog::fetchNetworkSize()
{
    if (m_client->state() != DaemonClient::State::Connected || !m_client->status().has("stats.network"_L1))
        return;
    m_network->setText(tr("Calculating…"));
    m_client->rpc()->call(
        u"stats.network"_s, QJsonValue(), this,
        [this](const QJsonValue &v) {
            const NetworkSize n = NetworkSize::fromJson(v.toObject());
            m_network->setText(total(n.bytes));
            m_files->setText(QLocale().toString(n.files));
        },
        [this](const RpcError &) { m_network->setText(tr("Not available")); });
}

// Called once too, but again while the daemon says it isn't done.
void StatisticsDialog::fetchOnlyCopies()
{
    if (m_client->state() != DaemonClient::State::Connected)
        return;
    m_client->rpc()->call(
        u"stats.onlyCopies"_s, QJsonValue(), this,
        [this](const QJsonValue &v) {
            const OnlyCopies n = OnlyCopies::fromJson(v.toObject());
            m_onlyCopies->setText(n.files == 1
                                      ? tr("%1 in 1 file").arg(total(n.bytes))
                                      : tr("%1 in %2 files").arg(total(n.bytes), QLocale().toString(n.files)));
        },
        [this](const RpcError &e) {
            if (e.code == RpcError::NotReady)
                QTimer::singleShot(250, this, &StatisticsDialog::fetchOnlyCopies);
            else
                m_onlyCopies->setText(tr("Not available"));
        });
}
