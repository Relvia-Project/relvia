// SPDX-License-Identifier: GPL-3.0-or-later
#include "views/SettingsDialog.h"

#include "client/DaemonClient.h"
#include "client/FriendsService.h"
#include "client/Updates.h"
#include "views/AppSettings.h"
#include "views/UiHelpers.h"

#include <QApplication>
#include <QCheckBox>
#include <QDialog>
#include <QDialogButtonBox>
#include <QDir>
#include <QFile>
#include <QFileDialog>
#include <QFormLayout>
#include <QGroupBox>
#include <QHBoxLayout>
#include <QInputDialog>
#include <QLabel>
#include <QLineEdit>
#include <QLocale>
#include <QMessageBox>
#include <QPushButton>
#include <QSaveFile>
#include <QSignalBlocker>
#include <QSpinBox>
#include <QStandardPaths>
#include <QVBoxLayout>

using namespace Qt::StringLiterals;

namespace {

// Asks whether to protect a backup with a passphrase, and for the
// passphrase (twice).
class ExportIdentityDialog : public QDialog
{
public:
    explicit ExportIdentityDialog(QWidget *parent)
        : QDialog(parent)
        , m_protect(new QCheckBox(tr("&Protect the backup with a passphrase (recommended)"), this))
        , m_pass(new QLineEdit(this))
        , m_again(new QLineEdit(this))
        , m_problem(new QLabel(this))
        , m_buttons(new QDialogButtonBox(QDialogButtonBox::Ok | QDialogButtonBox::Cancel, this))
    {
        setWindowTitle(tr("Export Identity"));
        auto *intro = new QLabel(
            tr("The backup holds your identity key, your name, your friends and the people you "
               "blocked. Whoever has it can act as you towards your friends, so keep it "
               "somewhere private."),
            this);
        intro->setWordWrap(true);
        m_protect->setChecked(true);
        m_pass->setEchoMode(QLineEdit::Password);
        m_again->setEchoMode(QLineEdit::Password);
        m_pass->setAccessibleName(tr("Passphrase"));
        m_again->setAccessibleName(tr("Passphrase again"));
        Ui::makeSecondary(m_problem);
        m_buttons->button(QDialogButtonBox::Ok)->setText(tr("&Save Backup…"));

        auto *form = new QFormLayout;
        auto *passLabel = new QLabel(tr("Pass&phrase:"), this);
        passLabel->setBuddy(m_pass);
        auto *againLabel = new QLabel(tr("&Again:"), this);
        againLabel->setBuddy(m_again);
        form->addRow(passLabel, m_pass);
        form->addRow(againLabel, m_again);
        auto *layout = new QVBoxLayout(this);
        layout->addWidget(intro);
        layout->addSpacing(6);
        layout->addWidget(m_protect);
        layout->addLayout(form);
        layout->addWidget(m_problem);
        layout->addWidget(m_buttons);
        setMinimumWidth(460);

        connect(m_protect, &QCheckBox::toggled, this, &ExportIdentityDialog::validate);
        connect(m_pass, &QLineEdit::textChanged, this, &ExportIdentityDialog::validate);
        connect(m_again, &QLineEdit::textChanged, this, &ExportIdentityDialog::validate);
        connect(m_buttons, &QDialogButtonBox::accepted, this, &QDialog::accept);
        connect(m_buttons, &QDialogButtonBox::rejected, this, &QDialog::reject);
        validate();
    }

    QString passphrase() const { return m_protect->isChecked() ? m_pass->text() : QString(); }

private:
    void validate()
    {
        const bool on = m_protect->isChecked();
        m_pass->setEnabled(on);
        m_again->setEnabled(on);
        QString problem;
        if (on && m_pass->text().isEmpty())
            problem = tr("Choose a passphrase you'll remember: it can't be recovered.");
        else if (on && m_again->text() != m_pass->text())
            problem = m_again->text().isEmpty() ? tr("Type the passphrase again.")
                                                : tr("The passphrases don't match.");
        else if (!on)
            problem = tr("Without a passphrase, anyone who gets the file can use it.");
        m_problem->setText(problem);
        m_buttons->button(QDialogButtonBox::Ok)
            ->setEnabled(!on || (!m_pass->text().isEmpty() && m_pass->text() == m_again->text()));
    }

    QCheckBox *m_protect;
    QLineEdit *m_pass;
    QLineEdit *m_again;
    QLabel *m_problem;
    QDialogButtonBox *m_buttons;
};

} // namespace

GeneralSettingsPage::GeneralSettingsPage(DaemonClient *client, FriendsService *friends,
                                         UpdateService *updates, QWidget *parent)
    : QWidget(parent)
    , m_client(client)
    , m_friends(friends)
    , m_updates(updates)
    , m_identity(new QLabel(this))
    , m_export(new QPushButton(tr("&Export Identity…"), this))
    , m_import(new QPushButton(tr("&Import Identity…"), this))
{
    auto *idBox = new QGroupBox(tr("Identity"), this);
    m_identity->setTextInteractionFlags(Qt::TextSelectableByMouse);
    auto *help = new QLabel(
        tr("Your friends know you by your identity key, not by your computer. Export it to keep "
           "a backup, or to move Relvia to another computer without asking every friend to add "
           "you again. The backup includes your friend list."),
        this);
    help->setWordWrap(true);
    Ui::makeSecondary(help);
    m_export->setToolTip(tr("Save your identity key, name and friends to a file"));
    m_import->setToolTip(tr("Use the identity from a backup file. The daemon restarts."));
    auto *buttons = new QHBoxLayout;
    buttons->addWidget(m_export);
    buttons->addWidget(m_import);
    buttons->addStretch();
    auto *idLayout = new QVBoxLayout(idBox);
    idLayout->addWidget(m_identity);
    idLayout->addWidget(help);
    idLayout->addLayout(buttons);

    auto *layout = new QVBoxLayout(this);
    layout->addWidget(createAppBox());
    layout->addWidget(createUpdatesBox());
    layout->addWidget(idBox);
    layout->addStretch();

    connect(m_export, &QPushButton::clicked, this, &GeneralSettingsPage::exportIdentity);
    connect(m_import, &QPushButton::clicked, this, &GeneralSettingsPage::importIdentity);
    connect(m_friends, &FriendsService::identityChanged, this, &GeneralSettingsPage::refresh);
    connect(m_client, &DaemonClient::stateChanged, this, &GeneralSettingsPage::refresh);
    refresh();
}

QWidget *GeneralSettingsPage::createAppBox()
{
    auto *box = new QGroupBox(tr("On This Computer"), this);
    m_autostart = new QCheckBox(tr("&Start Relvia when I sign in"), box);
    m_autostart->setToolTip(tr("Relvia starts in the notification area, so it can tell you about "
                               "finished downloads and friend requests"));
    m_showTray = new QCheckBox(tr("Show Relvia in the &notification area"), box);
    m_closeToTray = new QCheckBox(tr("&Keep running there when the window is closed"), box);
    m_trayNote = new QLabel(tr("This desktop has no notification area."), box);
    m_trayNote->setWordWrap(true);
    Ui::makeSecondary(m_trayNote);
    m_notifyDownloads = new QCheckBox(tr("A &download finishes"), box);
    m_notifyProblems = new QCheckBox(tr("A download stops because of a &problem"), box);
    m_notifyProblems->setObjectName(u"notifyProblems"_s);
    m_notifyProblems->setToolTip(tr("For example, when the disk is full"));
    m_notifyRequests = new QCheckBox(tr("Someone sends a friend &request"), box);
    m_notifyOnline = new QCheckBox(tr("A friend comes &online"), box);
    m_stopDaemon = new QCheckBox(tr("S&top the daemon when I quit Relvia or connect to another "
                                    "daemon, if Relvia started it"),
                                 box);
    auto *closeRow = new QHBoxLayout;
    closeRow->addSpacing(22);
    closeRow->addWidget(m_closeToTray);
    auto *notifyLabel = new QLabel(tr("Tell me when:"), box);
    auto *notify = new QVBoxLayout;
    notify->setContentsMargins(22, 0, 0, 0);
    notify->addWidget(m_notifyDownloads);
    notify->addWidget(m_notifyProblems);
    notify->addWidget(m_notifyRequests);
    notify->addWidget(m_notifyOnline);
    m_newsLimit = new QSpinBox(box);
    m_newsLimit->setObjectName(u"newsLimit"_s);
    m_newsLimit->setRange(AppSettings::MinNewsLimit, AppSettings::MaxNewsLimit);
    m_newsLimit->setSingleStep(10);
    m_newsLimit->setSuffix(tr(" entries"));
    m_newsLimit->setKeyboardTracking(false);
    m_newsLimit->setToolTip(tr("The Search page lists what your friends added lately while you "
                               "aren't searching. A new folder is one entry."));
    auto *newsLabel = new QLabel(tr("Sho&w in What's New at most:"), box);
    newsLabel->setBuddy(m_newsLimit);
    auto *newsRow = new QHBoxLayout;
    newsRow->addWidget(newsLabel);
    newsRow->addWidget(m_newsLimit);
    newsRow->addStretch(1);
    auto *help = new QLabel(tr("These settings are for this computer, whichever daemon Relvia is "
                               "connected to."),
                            box);
    help->setWordWrap(true);
    Ui::makeSecondary(help);

    auto *l = new QVBoxLayout(box);
    l->addWidget(m_autostart);
    l->addWidget(m_showTray);
    l->addLayout(closeRow);
    l->addWidget(m_trayNote);
    l->addSpacing(4);
    l->addWidget(notifyLabel);
    l->addLayout(notify);
    l->addSpacing(4);
    l->addLayout(newsRow);
    l->addSpacing(4);
    l->addWidget(m_stopDaemon);
    l->addWidget(help);

    AppSettings *s = AppSettings::instance();
    connect(m_autostart, &QCheckBox::toggled, this, [this](bool on) {
        QString error;
        if (!Autostart::setEnabled(on, &error)) {
            QMessageBox::warning(this, tr("Start Relvia when I sign in"), error);
            refreshApp();
        }
    });
    connect(m_showTray, &QCheckBox::toggled, s, &AppSettings::setShowTray);
    connect(m_closeToTray, &QCheckBox::toggled, s, &AppSettings::setCloseToTray);
    connect(m_notifyDownloads, &QCheckBox::toggled, s, &AppSettings::setNotifyDownloads);
    connect(m_notifyProblems, &QCheckBox::toggled, s, &AppSettings::setNotifyProblems);
    connect(m_notifyRequests, &QCheckBox::toggled, s, &AppSettings::setNotifyRequests);
    connect(m_notifyOnline, &QCheckBox::toggled, s, &AppSettings::setNotifyOnline);
    connect(m_newsLimit, &QSpinBox::valueChanged, s, &AppSettings::setNewsLimit);
    connect(m_stopDaemon, &QCheckBox::toggled, s, &AppSettings::setStopDaemonOnQuit);
    connect(s, &AppSettings::changed, this, &GeneralSettingsPage::refreshApp);
    connect(m_client, &DaemonClient::statusChanged, this, &GeneralSettingsPage::refreshApp);
    refreshApp();
    return box;
}

void GeneralSettingsPage::refreshApp()
{
    const AppSettings *s = AppSettings::instance();
    const bool tray = AppSettings::trayAvailable();
    const QSignalBlocker b1(m_autostart), b2(m_showTray), b3(m_closeToTray), b4(m_notifyDownloads),
        b5(m_notifyRequests), b6(m_notifyOnline), b7(m_stopDaemon),
        b8(m_notifyProblems), b9(m_newsLimit);
    m_autostart->setVisible(Autostart::isSupported());
    m_autostart->setChecked(Autostart::isEnabled());
    m_showTray->setEnabled(tray);
    m_showTray->setChecked(tray && s->showTray());
    m_closeToTray->setEnabled(tray && s->showTray());
    m_closeToTray->setChecked(s->closeToTray());
    m_trayNote->setVisible(!tray);
    const bool notifications = tray && s->showTray();
    for (QCheckBox *c : {m_notifyDownloads, m_notifyProblems, m_notifyRequests, m_notifyOnline})
        c->setEnabled(notifications);
    m_notifyDownloads->setChecked(s->notifyDownloads());
    m_notifyProblems->setChecked(s->notifyProblems());
    m_notifyRequests->setChecked(s->notifyRequests());
    m_notifyOnline->setChecked(s->notifyOnline());
    m_newsLimit->setValue(s->newsLimit());
    m_stopDaemon->setChecked(s->stopDaemonOnQuit());
    const bool service = m_client->status().service;
    m_stopDaemon->setEnabled(m_client->profile().isLocal() && !service);
    if (!m_client->profile().isLocal())
        m_stopDaemon->setToolTip(tr("Relvia is connected to a daemon on another computer, which "
                                    "keeps running either way"));
    else if (service)
        m_stopDaemon->setToolTip(tr("Relvia is connected to the Relvia service, which Windows "
                                    "starts and stops, and which other accounts may use"));
    else
        m_stopDaemon->setToolTip(tr("Otherwise it keeps sharing and downloading in the background, "
                                    "until you sign out"));
}

QWidget *GeneralSettingsPage::createUpdatesBox()
{
    auto *box = new QGroupBox(tr("Updates"), this);
    m_checkUpdates = new QCheckBox(tr("Check once a day whether a newer Relvia is &available"), box);
    m_updatesNote = new QLabel(box);
    m_updatesNote->setWordWrap(true);
    Ui::makeSecondary(m_updatesNote);
    m_updatesState = new QLabel(box);
    m_updatesState->setWordWrap(true);
    m_updatesState->setTextInteractionFlags(Qt::TextSelectableByMouse);
    m_download = new QLabel(box);
    m_download->setObjectName(u"updateDownload"_s);
    m_download->setTextFormat(Qt::RichText);
    m_download->setTextInteractionFlags(Qt::TextBrowserInteraction);
    m_download->setOpenExternalLinks(true);
    m_download->setToolTip(tr("Open the release page in your web browser"));
    m_checkNow = new QPushButton(tr("&Check Now"), box);
    m_checkNow->setObjectName(u"checkNow"_s);
    m_olderApp = new QLabel(box);
    m_olderApp->setWordWrap(true);
    Ui::makeSecondary(m_olderApp);

    auto *row = new QHBoxLayout;
    row->addWidget(m_updatesState, 1);
    row->addWidget(m_checkNow, 0, Qt::AlignTop);
    auto *l = new QVBoxLayout(box);
    l->addWidget(m_checkUpdates);
    l->addWidget(m_updatesNote);
    l->addLayout(row);
    l->addWidget(m_download);
    l->addWidget(m_olderApp);

    connect(m_checkUpdates, &QCheckBox::toggled, this, [this](bool on) {
        if (on == m_updates->status().check)
            return;
        m_updates->setCheck(on, this, [this](const RpcError *e) {
            if (e)
                QMessageBox::warning(this, tr("Updates"), Ui::sentence(e->message));
            refreshUpdates();
        });
    });
    connect(m_checkNow, &QPushButton::clicked, this, [this] {
        m_checking = true;
        refreshUpdates();
        m_updates->checkNow(this, [this](const RpcError *e) {
            m_checking = false;
            // A timeout isn't the end: the daemon still reports the result.
            if (e && e->code != RpcError::Timeout)
                QMessageBox::warning(this, tr("Updates"), Ui::sentence(e->message));
            refreshUpdates();
        });
    });
    connect(m_updates, &UpdateService::changed, this, &GeneralSettingsPage::refreshUpdates);
    connect(m_client, &DaemonClient::stateChanged, this, &GeneralSettingsPage::refreshUpdates);
    refreshUpdates();
    return box;
}

void GeneralSettingsPage::refreshUpdates()
{
    const bool connected = m_client->state() == DaemonClient::State::Connected;
    const bool supported = m_updates->isSupported();
    const UpdateStatus &st = m_updates->status();
    const QString app = QApplication::applicationVersion();
    const QString daemon = m_client->status().version;
    const bool local = m_client->profile().isLocal();

    {
        const QSignalBlocker block(m_checkUpdates);
        m_checkUpdates->setChecked(supported && st.check);
    }
    m_checkUpdates->setEnabled(supported && m_updates->isLoaded());
    m_checkNow->setEnabled(supported && m_updates->isLoaded() && !m_checking);

    if (!connected)
        m_updatesNote->setText(tr("Not connected to the daemon."));
    else if (!supported)
        m_updatesNote->setText(tr("The daemon needs a newer Relvia to check for updates."));
    else if (local)
        m_updatesNote->setText(tr("Relvia asks relvia.drakai.xyz, which learns your internet address and "
                                  "Relvia version, nothing else. Nothing is downloaded or installed."));
    else
        m_updatesNote->setText(tr("The daemon on “%1” asks relvia.drakai.xyz, which learns its internet "
                                  "address and Relvia version, nothing else. Nothing is downloaded or "
                                  "installed.")
                                   .arg(m_client->profile().name));

    QStringList lines;
    QString download;
    if (supported && m_updates->isLoaded()) {
        const UpdateNotice n = UpdateNotice::from(st, app, local, m_client->profile().name);
        if (m_checking)
            lines << tr("Checking…");
        else if (n.show) {
            lines << n.text;
            if (!n.url.isEmpty())
                download = u"<a href=\"%1\">%2</a>"_s.arg(
                    n.url.toHtmlEscaped(), tr("Download Relvia %1").arg(n.latest).toHtmlEscaped());
        } else if (!st.latest.isEmpty())
            lines << tr("Relvia %1 is the latest release.").arg(st.latest);
        if (st.checkedAt.isValid())
            lines << tr("Last checked %1.")
                         .arg(QLocale().toString(st.checkedAt.toLocalTime(), QLocale::ShortFormat));
        else if (st.error.isEmpty() && !m_checking)
            lines << tr("Not checked yet.");
        if (!st.error.isEmpty() && st.errorAt.isValid())
            lines << tr("Couldn't check %1: %2")
                         .arg(QLocale().toString(st.errorAt.toLocalTime(), QLocale::ShortFormat), st.error);
        else if (!st.error.isEmpty())
            lines << tr("Couldn't check: %1").arg(st.error);
    }
    m_updatesState->setText(lines.join(u'\n'));
    m_updatesState->setVisible(!lines.isEmpty());
    m_download->setText(download);
    m_download->setVisible(!download.isEmpty());

    // Without any check: an app older than the daemon it controls.
    const bool older = connected && ReleaseVersion::isNewer(daemon, app);
    m_olderApp->setText(older ? tr("This app (Relvia %1) is older than the daemon it controls (Relvia %2).")
                                    .arg(app, daemon)
                              : QString());
    m_olderApp->setVisible(older);
}

void GeneralSettingsPage::refresh()
{
    const bool connected = m_client->state() == DaemonClient::State::Connected;
    const Identity &id = m_friends->identity();
    if (connected && id.isValid())
        m_identity->setText(tr("<b>%1</b> &nbsp; %2").arg(id.name.toHtmlEscaped(), id.fingerprint));
    else
        m_identity->setText(tr("Not connected to the daemon."));
    m_export->setEnabled(connected && id.isValid());
    m_import->setEnabled(connected);
}

void GeneralSettingsPage::exportIdentity()
{
    ExportIdentityDialog dlg(this);
    if (dlg.exec() != QDialog::Accepted)
        return;
    const QString pass = dlg.passphrase();
    const Identity &id = m_friends->identity();
    const QString suggested =
        QStandardPaths::writableLocation(QStandardPaths::DocumentsLocation) + u'/'
        + tr("Relvia identity %1.relvia-id").arg(Ui::safeFileName(id.name));
    const QString path = QFileDialog::getSaveFileName(this, tr("Save Identity Backup"), suggested,
                                                      tr("Relvia identity backups (*.relvia-id)"));
    if (path.isEmpty())
        return;
    m_export->setEnabled(false);
    m_friends->exportIdentity(pass, this, [this, path](const QByteArray &data, const RpcError *e) {
        refresh();
        if (e) {
            QMessageBox::warning(this, tr("Export Identity"), Ui::sentence(e->message));
            return;
        }
        QSaveFile f(path);
        if (!f.open(QIODevice::WriteOnly) || f.write(data) != data.size() || !f.commit()) {
            QMessageBox::warning(this, tr("Export Identity"),
                                 tr("Couldn't save %1: %2").arg(QDir::toNativeSeparators(path), f.errorString()));
            return;
        }
        QFile::setPermissions(path, QFileDevice::ReadOwner | QFileDevice::WriteOwner);
        QMessageBox::information(this, tr("Export Identity"),
                                 tr("Your identity was saved to %1.").arg(QDir::toNativeSeparators(path)));
    });
}

void GeneralSettingsPage::importIdentity()
{
    const QString path = QFileDialog::getOpenFileName(
        this, tr("Import Identity Backup"), QStandardPaths::writableLocation(QStandardPaths::DocumentsLocation),
        tr("Relvia identity backups (*.relvia-id);;All files (*)"));
    if (path.isEmpty())
        return;
    QFile f(path);
    if (!f.open(QIODevice::ReadOnly)) {
        QMessageBox::warning(this, tr("Import Identity"), f.errorString());
        return;
    }
    const QByteArray data = f.read(1 << 20);
    readBackup(data, QString());
}

// readBackup asks the daemon what the backup holds (asking for the
// passphrase as needed), then confirms and imports it.
void GeneralSettingsPage::readBackup(const QByteArray &data, const QString &passphrase)
{
    m_friends->importIdentity(data, passphrase, true, this,
                              [this, data, passphrase](const IdentityImport *r, const RpcError *e) {
        if (e || (r && r->needsPassphrase)) {
            const bool wrong = e && !passphrase.isEmpty();
            if (e && !wrong) {
                QMessageBox::warning(this, tr("Import Identity"), Ui::sentence(e->message));
                return;
            }
            bool ok = false;
            const QString pass = QInputDialog::getText(
                this, tr("Import Identity"),
                wrong ? tr("That passphrase is wrong. Try again:")
                      : tr("This backup is protected by a passphrase:"),
                QLineEdit::Password, QString(), &ok);
            if (ok && !pass.isEmpty())
                readBackup(data, pass);
            return;
        }
        confirmImport(data, passphrase, *r);
    });
}

void GeneralSettingsPage::confirmImport(const QByteArray &data, const QString &passphrase,
                                        const IdentityImport &r)
{
    const Identity &cur = m_friends->identity();
    const QString made = QLocale().toString(r.createdAt.toLocalTime(), QLocale::ShortFormat);
    QString text = (r.friends == 1 ? tr("This backup of <b>%1</b> (%2) was made %3. It has 1 friend.")
                                    : tr("This backup of <b>%1</b> (%2) was made %3. It has %n friends.", nullptr, r.friends))
                       .arg(r.name.toHtmlEscaped(), r.fingerprint, made);
    if (r.same) {
        if (r.newFriends == 0) {
            QMessageBox::information(this, tr("Import Identity"),
                                     text + u"<p>"_s
                                         + tr("It's the identity you have now, with no friends you "
                                              "don't already have. There's nothing to import."));
            return;
        }
        text += u"<p>"_s
                + (r.newFriends == 1 ? tr("It's the identity you have now. Importing adds 1 friend missing here.")
                                     : tr("It's the identity you have now. Importing adds %n friends missing here.",
                                          nullptr, r.newFriends));
    } else {
        text += u"<p>"_s
                + tr("Importing replaces your identity <b>%1</b> (%2). Friends who know you by it "
                     "won't reach you any more, unless you import it again later: a copy of its "
                     "key stays in the daemon's data folder.")
                      .arg(cur.name.toHtmlEscaped(), cur.fingerprint)
                + u"<p>"_s
                + tr("Your shares and downloads stay as they are. The daemon restarts, which takes "
                     "a moment.");
    }
    QMessageBox box(QMessageBox::Question, tr("Import Identity"), text, QMessageBox::NoButton, this);
    box.setTextFormat(Qt::RichText);
    QPushButton *yes = box.addButton(tr("&Import"), QMessageBox::AcceptRole);
    box.addButton(QMessageBox::Cancel);
    box.setDefaultButton(QMessageBox::Cancel);
    box.exec();
    if (box.clickedButton() != yes)
        return;
    m_friends->importIdentity(data, passphrase, false, this, [this](const IdentityImport *, const RpcError *e) {
        if (e)
            QMessageBox::warning(this, tr("Import Identity"), Ui::sentence(e->message));
    });
}
