// SPDX-License-Identifier: GPL-3.0-or-later
// Settings ▸ Network (declared in SettingsDialog.h).
#include "views/SettingsDialog.h"

#include "client/DaemonClient.h"
#include "models/StatusIcon.h"
#include "views/UiHelpers.h"

#include <QCheckBox>
#include <QFormLayout>
#include <QGroupBox>
#include <QHBoxLayout>
#include <QJsonArray>
#include <QLabel>
#include <QLineEdit>
#include <QLocale>
#include <QMessageBox>
#include <QPlainTextEdit>
#include <QTextDocument>
#include <QPushButton>
#include <QScopedValueRollback>
#include <QSpinBox>
#include <QVBoxLayout>

#include <algorithm>

using namespace Qt::StringLiterals;

namespace {

QStringList stringList(const QJsonValue &v)
{
    QStringList out;
    for (const QJsonValue &x : v.toArray())
        out << x.toString();
    return out;
}

QString mappingProtocol(const QString &p)
{
    if (p == "upnp"_L1)
        return u"UPnP"_s;
    if (p == "pcp"_L1)
        return u"PCP"_s;
    if (p == "natpmp"_L1)
        return u"NAT-PMP"_s;
    return p;
}

QString shortTime(const QJsonValue &v)
{
    const QDateTime t = QDateTime::fromString(v.toString(), Qt::ISODateWithMs);
    return t.isValid() ? QLocale().toString(t.toLocalTime().time(), QLocale::ShortFormat) : QString();
}

QLabel *wrapping(QWidget *parent)
{
    auto *l = new QLabel(parent);
    l->setWordWrap(true);
    l->setTextInteractionFlags(Qt::TextSelectableByMouse);
    return l;
}

} // namespace

NetworkSettingsPage::NetworkSettingsPage(DaemonClient *client, QWidget *parent)
    : QWidget(parent)
    , m_client(client)
    , m_icon(new QLabel(this))
    , m_summary(wrapping(this))
    , m_explanation(wrapping(this))
    , m_suggestions(wrapping(this))
    , m_portTest(wrapping(this))
    , m_check(new QPushButton(tr("&Test Again"), this))
    , m_mapping(wrapping(this))
    , m_observed(wrapping(this))
    , m_stunStatus(wrapping(this))
    , m_addresses(new QPlainTextEdit(this))
    , m_unreachable(wrapping(this))
    , m_port(new QSpinBox(this))
    , m_portNote(wrapping(this))
    , m_extra(new QLineEdit(this))
    , m_apply(new QPushButton(tr("A&pply"), this))
    , m_portMapping(new QCheckBox(tr("Open the port on my &router automatically (UPnP, NAT-PMP, PCP)"), this))
    , m_lan(new QCheckBox(tr("Find friends on my &local network"), this))
    , m_intros(new QCheckBox(tr("Let friends we both have &introduce us when we can't connect directly"), this))
    , m_stun(new QCheckBox(tr("Ask public &STUN servers for my internet address"), this))
    , m_stunNote(wrapping(this))
    , m_relay(new QCheckBox(tr("&Relay connections between friends who can't reach each other"), this))
    , m_relayLimit(Ui::limitSpinBox(this))
    , m_relayStatus(wrapping(this))
{
    // --- Diagnosis ----------------------------------------------------
    auto *reachBox = new QGroupBox(tr("How friends reach you"), this);
    QFont bold = m_summary->font();
    bold.setBold(true);
    m_summary->setFont(bold);
    m_suggestions->setTextFormat(Qt::RichText);
    m_check->setToolTip(tr("Ask a friend outside your network to test your port again"));
    connect(m_check, &QPushButton::clicked, this, &NetworkSettingsPage::check);

    auto *headRow = new QHBoxLayout;
    headRow->addWidget(m_icon, 0, Qt::AlignTop);
    auto *headText = new QVBoxLayout;
    headText->addWidget(m_summary);
    headText->addWidget(m_explanation);
    headText->addWidget(m_suggestions);
    headRow->addLayout(headText, 1);

    auto *testRow = new QHBoxLayout;
    testRow->addWidget(m_portTest, 1);
    testRow->addWidget(m_check, 0, Qt::AlignTop);
    auto *details = new QFormLayout;
    details->addRow(tr("Port test:"), testRow);
    details->addRow(tr("Port mapping:"), m_mapping);
    details->addRow(tr("Seen at:"), m_observed);
    details->addRow(tr("STUN:"), m_stunStatus);
    details->addRow(tr("Your friend code lists:"), m_addresses);
    details->addRow(QString(), m_unreachable);
    m_addresses->setFont(Ui::monospaceFont());
    m_addresses->setReadOnly(true);
    m_addresses->setLineWrapMode(QPlainTextEdit::NoWrap);
    m_addresses->setAccessibleName(tr("Addresses in your friend code"));
    // One line per entry: QFormLayout cuts multi-line wrapping labels short.
    m_observed->setWordWrap(false);
    m_stunStatus->setWordWrap(false);

    auto *reachLayout = new QVBoxLayout(reachBox);
    reachLayout->addLayout(headRow);
    reachLayout->addSpacing(6);
    reachLayout->addLayout(details);

    // --- Settings -----------------------------------------------------
    auto *setBox = new QGroupBox(tr("Connections"), this);
    m_port->setRange(1, 65535);
    m_port->setToolTip(tr("The UDP port friends connect to. If you forward a port on your router "
                          "by hand, use the same one here."));
    m_extra->setPlaceholderText(u"myhost.ddns.net:47530"_s);
    m_extra->setToolTip(tr("Addresses put first in your friend code, separated by commas: a "
                           "dynamic DNS name, or your public address if you forwarded the port "
                           "by hand. Relvia adds the addresses it detects after these."));
    Ui::makeSecondary(m_portNote);
    auto *portRow = new QHBoxLayout;
    portRow->addWidget(m_port);
    portRow->addWidget(new QLabel(tr("UDP"), this));
    portRow->addSpacing(12);
    // In the row, not a form row of its own: QFormLayout gives a wrapping
    // label the height of its narrowest layout, leaving a gap.
    portRow->addWidget(m_portNote, 1);
    portRow->addStretch();
    auto *extraRow = new QHBoxLayout;
    extraRow->addWidget(m_extra, 1);
    extraRow->addWidget(m_apply);

    auto *form = new QFormLayout;
    auto *portLabel = new QLabel(tr("P&ort:"), this);
    portLabel->setBuddy(m_port);
    form->addRow(portLabel, portRow);
    auto *extraLabel = new QLabel(tr("E&xtra addresses:"), this);
    extraLabel->setBuddy(m_extra);
    form->addRow(extraLabel, extraRow);

    auto *introHelp = new QLabel(
        tr("An introduction lets two friends who are both behind routers connect: a friend you "
           "both have passes on where each of you is, and both connect at once. Nobody learns "
           "your address unless you agree to connect to them."),
        this);
    introHelp->setWordWrap(true);
    Ui::makeSecondary(introHelp);
    auto *setLayout = new QVBoxLayout(setBox);
    setLayout->addLayout(form);
    setLayout->addWidget(m_portMapping);
    setLayout->addWidget(m_lan);
    setLayout->addWidget(m_intros);
    setLayout->addWidget(introHelp);
    setLayout->addWidget(m_stun);
    Ui::makeSecondary(m_stunNote);
    setLayout->addWidget(m_stunNote);

    // --- Relaying ----------------------------------------------------
    auto *relayBox = new QGroupBox(tr("Relaying for friends"), this);
    auto *relayHelp = new QLabel(
        tr("When two of your friends can't connect to each other in any other way (for example "
           "when both are behind carrier-grade NAT), Relvia can pass their connection through "
           "you. It stays encrypted between them: you only see how much passes. It uses your "
           "internet connection, up to the limit below."),
        this);
    relayHelp->setWordWrap(true);
    Ui::makeSecondary(relayHelp);
    m_relayLimit->setToolTip(tr("Most speed for everything you relay, both ways together"));
    auto *relayForm = new QFormLayout;
    auto *relayLimitLabel = new QLabel(tr("Relay &limit:"), this);
    relayLimitLabel->setBuddy(m_relayLimit);
    auto *limitRow = new QHBoxLayout;
    limitRow->addWidget(m_relayLimit);
    limitRow->addStretch();
    relayForm->addRow(relayLimitLabel, limitRow);
    relayForm->addRow(tr("Now:"), m_relayStatus);
    m_relayStatus->setWordWrap(false);
    auto *relayLayout = new QVBoxLayout(relayBox);
    relayLayout->addWidget(m_relay);
    relayLayout->addWidget(relayHelp);
    relayLayout->addLayout(relayForm);

    auto *layout = new QVBoxLayout(this);
    layout->addWidget(reachBox);
    layout->addWidget(setBox);
    layout->addWidget(relayBox);
    layout->addStretch();

    m_apply->setEnabled(false);
    auto edited = [this] {
        if (!m_updating) {
            m_edited = true;
            m_apply->setEnabled(true);
        }
    };
    connect(m_port, &QSpinBox::valueChanged, this, edited);
    connect(m_extra, &QLineEdit::textEdited, this, edited);
    connect(m_extra, &QLineEdit::returnPressed, this, &NetworkSettingsPage::applyEdits);
    connect(m_apply, &QPushButton::clicked, this, &NetworkSettingsPage::applyEdits);
    connect(m_portMapping, &QCheckBox::toggled, this,
            [this](bool on) { setFlag(u"portMapping"_s, on); });
    connect(m_lan, &QCheckBox::toggled, this, [this](bool on) { setFlag(u"lanDiscovery"_s, on); });
    connect(m_intros, &QCheckBox::toggled, this, [this](bool on) { setFlag(u"introductions"_s, on); });
    connect(m_stun, &QCheckBox::toggled, this, [this](bool on) { setFlag(u"stun"_s, on); });
    connect(m_relay, &QCheckBox::toggled, this, [this](bool on) {
        m_relayLimit->setEnabled(on);
        setFlag(u"relay"_s, on);
    });
    connect(m_relayLimit, &QSpinBox::editingFinished, this, &NetworkSettingsPage::applyRelayLimit);

    connect(m_client, &DaemonClient::stateChanged, this, &NetworkSettingsPage::onClientState);
    connect(m_client->rpc(), &JsonRpcConnection::notificationReceived, this,
            [this](const QString &method, const QJsonValue &params) {
                if (method == "net.reachability"_L1)
                    applyStatus(params.toObject());
                else if (method == "net.settingsChanged"_L1
                         || DaemonClient::eventsDropped(method, params, {"net"_L1}))
                    refresh();
            });
    onClientState();
}

NetworkSettingsPage::~NetworkSettingsPage()
{
    if (m_subscribed && m_client->state() == DaemonClient::State::Connected)
        m_client->rpc()->call(u"daemon.unsubscribe"_s,
                              QJsonObject{{u"topics"_s, QJsonArray{u"net"_s}}}, nullptr,
                              [](const QJsonValue &) {});
}

void NetworkSettingsPage::onClientState()
{
    const bool connected = m_client->state() == DaemonClient::State::Connected;
    setEnabled(connected);
    if (!connected) {
        m_subscribed = false;
        return;
    }
    m_client->rpc()->call(u"daemon.subscribe"_s, QJsonObject{{u"topics"_s, QJsonArray{u"net"_s}}},
                          this, [this](const QJsonValue &) { m_subscribed = true; });
    refresh();
}

void NetworkSettingsPage::refresh()
{
    if (m_client->state() != DaemonClient::State::Connected)
        return;
    m_client->rpc()->call(u"net.status"_s, QJsonValue(), this,
                          [this](const QJsonValue &v) { applyStatus(v.toObject()); });
}

void NetworkSettingsPage::applyStatus(const QJsonObject &s)
{
    const QString cls = s.value("class"_L1).toString();
    const QString port = s.value("port"_L1).toString();

    // Green when friends can reach us, amber when only some can, red when
    // hardly anyone can.
    QColor colour = StatusIcon::pending();
    if (port == "closed"_L1 || cls == "symmetric"_L1 || cls == "cgnat"_L1)
        colour = QColor(0xd0, 0x45, 0x3a);
    else if (cls == "public"_L1 || cls == "mapped"_L1 || port == "open"_L1 || port == "mapped"_L1)
        colour = StatusIcon::online();
    m_icon->setPixmap(StatusIcon::dot(colour, 14).pixmap(14, 14));
    m_summary->setText(s.value("summary"_L1).toString());
    m_explanation->setText(s.value("explanation"_L1).toString());
    const QStringList tips = stringList(s.value("suggestions"_L1));
    QString html;
    for (const QString &t : tips)
        html += u"<li>"_s + t.toHtmlEscaped() + u"</li>"_s;
    m_suggestions->setText(html.isEmpty() ? QString() : u"<ul style=\"margin-left:-20px\">"_s + html + u"</ul>"_s);
    m_suggestions->setVisible(!html.isEmpty());

    // Port test.
    const QJsonObject test = s.value("portTest"_L1).toObject();
    QString testText;
    const QString state = test.value("state"_L1).toString();
    if (test.value("running"_L1).toBool()) {
        testText = tr("Testing…");
    } else if (state == "open"_L1 || state == "mapped"_L1) {
        testText = tr("Open: %1 reached you at %2 (%3).")
                       .arg(test.value("friendName"_L1).toString(), test.value("address"_L1).toString(),
                            shortTime(test.value("at"_L1)));
    } else if (state == "closed"_L1) {
        testText = tr("Closed: %1 couldn't reach you at %2 (%3).")
                       .arg(test.value("friendName"_L1).toString(), test.value("address"_L1).toString(),
                            shortTime(test.value("at"_L1)));
    } else if (!test.value("error"_L1).toString().isEmpty()) {
        testText = tr("Not tested: %1").arg(Ui::sentence(test.value("error"_L1).toString()));
    } else {
        testText = tr("Not tested yet. A friend outside your network tests it when one is online.");
    }
    m_portTest->setText(testText);
    m_check->setEnabled(!test.value("running"_L1).toBool());

    // Port mapping.
    const QJsonObject pm = s.value("portMapping"_L1).toObject();
    const QString pmState = pm.value("state"_L1).toString();
    QString pmText;
    if (pmState == "mapped"_L1) {
        pmText = tr("Done by %1").arg(mappingProtocol(pm.value("protocol"_L1).toString()));
        if (const QString ext = pm.value("external"_L1).toString(); !ext.isEmpty())
            pmText = tr("%1, as %2").arg(pmText, ext);
    } else if (pmState == "probing"_L1) {
        pmText = tr("Asking the router…");
    } else if (pmState == "unavailable"_L1) {
        pmText = tr("No router answered. UPnP and NAT-PMP may be off in its settings.");
    } else if (pmState == "failed"_L1) {
        pmText = tr("The router refused: %1").arg(pm.value("error"_L1).toString());
    } else if (!s.value("settings"_L1).toObject().value("portMapping"_L1).toBool()) {
        pmText = tr("Off");
    } else if (!s.value("listenError"_L1).toString().isEmpty()) {
        pmText = tr("Not running, because Relvia isn't listening.");
    } else {
        pmText = tr("Not used: Relvia only listens on this computer (%1).")
                     .arg(s.value("listenAddress"_L1).toString());
    }
    // The router's own internet address tells CGNAT and double NAT apart.
    const QString routerIp = pm.value("routerExternalIp"_L1).toString();
    if (!routerIp.isEmpty() && !pm.value("external"_L1).toString().startsWith(routerIp + u':'))
        pmText += u' ' + tr("(The router's internet address is %1.)").arg(routerIp);
    m_mapping->setText(pmText);

    // What friends and STUN servers see.
    QStringList seen;
    for (const QJsonValue &v : s.value("observations"_L1).toArray()) {
        const QJsonObject o = v.toObject();
        const QString by = o.value("source"_L1).toString() == "stun"_L1
                               ? tr("STUN server %1").arg(o.value("server"_L1).toString())
                               : o.value("name"_L1).toString();
        seen << (o.value("outside"_L1).toBool() ? tr("%1, seen by %2")
                                                : tr("%1, seen by %2 on your network"))
                    .arg(o.value("address"_L1).toString(), by);
    }
    m_observed->setText(seen.isEmpty() ? tr("Nobody yet: no friend is connected and no STUN server answered.")
                                       : seen.join(u'\n'));

    // STUN.
    const QJsonObject stun = s.value("stun"_L1).toObject();
    const QString stunState = stun.value("state"_L1).toString();
    QString stunText;
    if (stunState == "off"_L1) {
        stunText = tr("Off");
    } else if (stunState == "pending"_L1 || (stun.value("running"_L1).toBool() && stunState != "ok"_L1)) {
        stunText = tr("Asking…");
    } else if (stunState == "unavailable"_L1) {
        stunText = tr("Not asked: %1").arg(Ui::sentence(stun.value("error"_L1).toString()));
    } else {
        int answered = 0;
        QStringList failed;
        for (const QJsonValue &v : stun.value("answers"_L1).toArray()) {
            const QJsonObject a = v.toObject();
            if (!a.value("mapped"_L1).toString().isEmpty())
                ++answered;
            else
                failed << tr("%1: %2").arg(a.value("server"_L1).toString(), a.value("error"_L1).toString());
        }
        stunText = stunState == "ok"_L1
                       ? (answered == 1 ? tr("1 server answered at %1.")
                                         : tr("%n servers answered at %1.", nullptr, answered))
                             .arg(shortTime(stun.value("at"_L1)))
                       : tr("No server answered (%1).").arg(shortTime(stun.value("at"_L1)));
        if (!failed.isEmpty())
            stunText += u'\n' + failed.join(u'\n');
    }
    m_stunStatus->setText(stunText);
    const QStringList addresses = stringList(s.value("addresses"_L1));
    m_addresses->setPlainText(addresses.join(u'\n'));
    // As tall as the list, up to a few lines; it scrolls past that.
    constexpr qsizetype MaxLines = 4;
    const qsizetype lines = std::clamp<qsizetype>(addresses.size(), 1, MaxLines);
    m_addresses->setVerticalScrollBarPolicy(addresses.size() > MaxLines ? Qt::ScrollBarAsNeeded
                                                                        : Qt::ScrollBarAlwaysOff);
    m_addresses->setFixedHeight(int(QFontMetrics(m_addresses->font()).lineSpacing() * lines
                                    + 2 * (m_addresses->frameWidth()
                                           + m_addresses->document()->documentMargin()))
                                + 2);
    const int unreachable = s.value("unreachableFriends"_L1).toInt();
    m_unreachable->setText(unreachable == 0 ? QString()
                                            : unreachable == 1 ? tr("1 friend couldn't be reached by any method lately. "
                                                                       "The Friends page says why.")
                                                                  : tr("%n friends couldn't be reached by any method "
                                                                       "lately. The Friends page says why.",
                                                                       nullptr, unreachable));
    m_unreachable->setVisible(unreachable > 0);

    // Settings, unless the user is editing them.
    const QJsonObject set = s.value("settings"_L1).toObject();
    QScopedValueRollback guard(m_updating, true);
    const bool managed = set.value("listenManaged"_L1).toBool();
    if (!m_edited) {
        // A port set on the command line may be 0 (any): show the real one.
        m_port->setValue(managed ? s.value("listenPort"_L1).toInt()
                                 : set.value("listenPort"_L1).toInt(47530));
        m_extra->setText(stringList(set.value("addresses"_L1)).join(u", "_s));
        m_apply->setEnabled(false);
    }
    m_port->setEnabled(!managed);
    QString note;
    if (managed)
        note = tr("Set by the daemon's --peer-listen option, so it can't be changed here.");
    else if (const QString err = s.value("listenError"_L1).toString(); !err.isEmpty())
        note = tr("Not listening: %1").arg(err);
    m_portNote->setText(note);
    m_portNote->setVisible(!note.isEmpty());
    m_portMapping->setChecked(set.value("portMapping"_L1).toBool());
    m_lan->setChecked(set.value("lanDiscovery"_L1).toBool());
    m_intros->setChecked(set.value("introductions"_L1).toBool());
    m_stun->setChecked(set.value("stun"_L1).toBool());
    m_stunNote->setText(
        tr("Tells you your internet address and the type of router you're behind before any "
           "friend is online, and puts that address in your friend code. The servers (%1) learn "
           "your IP address, nothing else.")
            .arg(stringList(set.value("stunServers"_L1)).join(u", "_s)));

    // Relaying.
    const QJsonObject relay = s.value("relay"_L1).toObject();
    const bool relayOn = set.value("relay"_L1).toBool();
    m_relay->setChecked(relayOn);
    m_relayLimit->setEnabled(relayOn);
    const qint64 limit = set.value("relayLimit"_L1).toInteger();
    if (limit != m_relayLimitValue && !m_relayLimit->hasFocus()) {
        m_relayLimitValue = limit;
        Ui::setLimitValue(m_relayLimit, limit);
    }
    QStringList circuits;
    for (const QJsonValue &v : relay.value("circuits"_L1).toArray()) {
        const QJsonObject c = v.toObject();
        circuits << tr("%1 and %2, %3 since %4")
                        .arg(c.value("fromName"_L1).toString(), c.value("toName"_L1).toString(),
                             QLocale().formattedDataSize(c.value("bytes"_L1).toInteger(), 1,
                                                         QLocale::DataSizeIecFormat),
                             shortTime(c.value("since"_L1)));
    }
    if (!relayOn)
        m_relayStatus->setText(tr("Off"));
    else if (circuits.isEmpty())
        m_relayStatus->setText(tr("Not relaying for anyone right now."));
    else
        m_relayStatus->setText((circuits.size() == 1 ? tr("Relaying 1 connection:")
                                                      : tr("Relaying %n connections:", nullptr, int(circuits.size()))) +
                               u'\n' + circuits.join(u'\n'));
}

void NetworkSettingsPage::applyRelayLimit()
{
    const qint64 limit = Ui::limitValue(m_relayLimit);
    if (m_updating || limit == m_relayLimitValue)
        return;
    m_client->rpc()->call(
        u"net.setSettings"_s, QJsonObject{{u"relayLimit"_s, limit}}, this,
        [this](const QJsonValue &) { refresh(); },
        [this](const RpcError &e) {
            m_relayLimitValue = -1;
            refresh();
            showError(tr("Couldn't change the network settings."), Ui::sentence(e.message));
        });
}

void NetworkSettingsPage::applyEdits()
{
    QJsonArray addrs;
    for (const QString &part : m_extra->text().split(u',', Qt::SkipEmptyParts)) {
        if (const QString a = part.trimmed(); !a.isEmpty())
            addrs.append(a);
    }
    QJsonObject params{{u"addresses"_s, addrs}};
    if (m_port->isEnabled())
        params.insert(u"listenPort"_s, m_port->value());
    m_apply->setEnabled(false);
    m_client->rpc()->call(
        u"net.setSettings"_s, params, this,
        [this](const QJsonValue &) {
            m_edited = false;
            refresh();
        },
        [this](const RpcError &e) {
            m_apply->setEnabled(true);
            showError(tr("Couldn't change the network settings."), Ui::sentence(e.message));
        });
}

void NetworkSettingsPage::setFlag(const QString &key, bool on)
{
    if (m_updating)
        return;
    m_client->rpc()->call(
        u"net.setSettings"_s, QJsonObject{{key, on}}, this, [this](const QJsonValue &) { refresh(); },
        [this](const RpcError &e) {
            refresh();
            showError(tr("Couldn't change the network settings."), Ui::sentence(e.message));
        });
}

void NetworkSettingsPage::check()
{
    m_check->setEnabled(false);
    m_client->rpc()->call(
        u"net.check"_s, QJsonValue(), this,
        [this](const QJsonValue &v) {
            const QJsonObject s = v.toObject();
            applyStatus(s);
            if (!s.value("portTest"_L1).toObject().value("running"_L1).toBool())
                QMessageBox::information(
                    this, tr("Network"),
                    tr("No friend outside your network is online to test your port right now."));
        },
        [this](const RpcError &e) {
            m_check->setEnabled(true);
            showError(tr("Couldn't start the test."), Ui::sentence(e.message));
        });
}

void NetworkSettingsPage::showError(const QString &what, const QString &message)
{
    QMessageBox box(QMessageBox::Warning, tr("Network"), what, QMessageBox::Ok, this);
    box.setInformativeText(message);
    box.exec();
}
