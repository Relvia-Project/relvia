// SPDX-License-Identifier: GPL-3.0-or-later
#include "views/SetupWizard.h"

#include "client/DaemonClient.h"
#include "client/FriendsService.h"
#include "client/JsonRpcConnection.h"
#include "client/RpcError.h"
#include "client/SharesService.h"
#include "client/TransfersService.h"
#include "client/Updates.h"
#include "models/StatusIcon.h"
#include "views/FileActions.h"
#include "views/UiHelpers.h"

#include <QApplication>
#include <QCheckBox>
#include <QClipboard>
#include <QEvent>
#include <QHBoxLayout>
#include <QJsonArray>
#include <QJsonObject>
#include <QLabel>
#include <QLineEdit>
#include <QListWidget>
#include <QMessageBox>
#include <QPlainTextEdit>
#include <QPushButton>
#include <QTimer>
#include <QVBoxLayout>
#include <QWizardPage>

using namespace Qt::StringLiterals;

namespace {

QLabel *note(const QString &text, QWidget *parent)
{
    auto *l = new QLabel(text, parent);
    l->setWordWrap(true);
    Ui::makeSecondary(l);
    return l;
}

void warn(QWidget *parent, const QString &what, const RpcError *e)
{
    if (e)
        QMessageBox::warning(parent, what, Ui::sentence(e->message));
}

// A page whose choices go to the daemon when Next is chosen. The wizard moves
// on once the daemon has accepted them; if it refuses, the page stays, with
// what was entered, to be corrected.
class ApplyPage : public QWizardPage
{
public:
    bool validatePage() final
    {
        if (m_applied) { // next() below
            m_applied = false;
            return true;
        }
        if (!m_applying) {
            m_applying = true;
            apply();
        }
        return false;
    }

protected:
    // Sends the choices, then calls applied() once.
    virtual void apply() = 0;
    // error: what the daemon refused, for the user; empty if nothing.
    void applied(const QString &error)
    {
        m_applying = false;
        // Not if the user went back or closed the wizard meanwhile.
        const bool current = isVisible() && wizard()->currentPage() == this;
        if (!error.isEmpty()) {
            QMessageBox::warning(this, title(), error);
        } else if (current) {
            m_applied = true;
            wizard()->next();
        }
    }
    void applied(const RpcError *e) { applied(e ? Ui::sentence(e->message) : QString()); }

private:
    bool m_applying = false;
    bool m_applied = false;
};

// 1. The name friends see.
class NamePage : public ApplyPage
{
public:
    explicit NamePage(FriendsService *friends)
        : m_friends(friends)
        , m_name(new QLineEdit(this))
    {
        setTitle(tr("Welcome to Relvia"));
        setSubTitle(tr("Relvia shares folders with your friends, and only with them. "
                       "A few questions, and you're ready to add your first friend."));
        auto *label = new QLabel(tr("Your &name, as your friends will see it:"), this);
        label->setBuddy(m_name);
        m_name->setMaxLength(64);
        auto *layout = new QVBoxLayout(this);
        layout->addWidget(label);
        layout->addWidget(m_name);
        layout->addWidget(note(tr("You can change it later. Friends who are online see the new name "
                                  "right away."),
                               this));
        layout->addStretch(1);

        auto fill = [this] {
            if (!m_name->isModified())
                m_name->setText(m_friends->identity().name);
        };
        connect(m_friends, &FriendsService::identityChanged, this, fill);
        fill();
        connect(m_name, &QLineEdit::textChanged, this, &QWizardPage::completeChanged);
    }

    bool isComplete() const override { return !m_name->text().trimmed().isEmpty(); }

private:
    void apply() override
    {
        const QString name = m_name->text().trimmed();
        if (name == m_friends->identity().name)
            applied(QString());
        else
            m_friends->setName(name, this, [this](const RpcError *e) { applied(e); });
    }

    FriendsService *m_friends;
    QLineEdit *m_name;
};

// 2. The download folder, and whether friends can see it.
class DownloadsPage : public ApplyPage
{
public:
    DownloadsPage(DaemonClient *client, TransfersService *transfers)
        : m_client(client)
        , m_transfers(transfers)
        , m_dir(new QLineEdit(this))
        , m_share(new QCheckBox(tr("&Share files you download with your friends (recommended)"), this))
    {
        setTitle(tr("Downloads"));
        setSubTitle(tr("Where files you download from friends are saved."));
        m_dir->setReadOnly(true);
        auto *change = new QPushButton(tr("&Change…"), this);
        connect(change, &QPushButton::clicked, this, [this, change] {
            const QString dir = FileActions::chooseDaemonFolder(m_client, this, change,
                                                                tr("Choose the Download Folder"), m_dir->text());
            if (!dir.isEmpty())
                m_dir->setText(dir);
        });
        auto *row = new QHBoxLayout;
        row->addWidget(m_dir, 1);
        row->addWidget(change);

        m_share->setChecked(true);
        auto *layout = new QVBoxLayout(this);
        layout->addWidget(new QLabel(tr("Download folder:"), this));
        layout->addLayout(row);
        if (!client->profile().isLocal())
            layout->addWidget(note(tr("This folder is on %1, the computer running Relvia.")
                                       .arg(client->profile().name),
                                   this));
        layout->addSpacing(12);
        layout->addWidget(m_share);
        layout->addWidget(note(tr("Friends can then get files you have downloaded from you as well, which "
                                  "makes downloads faster for everyone. Anything you put in the download "
                                  "folder is shared; move files out of it to stop sharing them."),
                               this));
        layout->addStretch(1);

        auto fill = [this] {
            if (m_dir->text().isEmpty())
                m_dir->setText(m_transfers->settings().dir);
        };
        connect(m_transfers, &TransfersService::settingsChanged, this, fill);
        fill();
    }

private:
    void apply() override
    {
        const DownloadSettings &cur = m_transfers->settings();
        DownloadSettingsChange change;
        if (!m_dir->text().isEmpty() && m_dir->text() != cur.dir)
            change.dir = m_dir->text();
        // Always sent: the folder may not be a share yet.
        change.shareDownloads = m_share->isChecked();
        m_transfers->setSettings(change, this, [this](const RpcError *e) { applied(e); });
    }

    DaemonClient *m_client;
    TransfersService *m_transfers;
    QLineEdit *m_dir;
    QCheckBox *m_share;
};

// 3. Other folders to share.
class SharePage : public ApplyPage
{
public:
    SharePage(DaemonClient *client, SharesService *shares)
        : m_client(client)
        , m_shares(shares)
        , m_list(new QListWidget(this))
    {
        setTitle(tr("Share Folders"));
        setSubTitle(tr("Choose folders your friends can browse and download from. "
                       "You can skip this and add folders later."));
        auto *add = new QPushButton(tr("&Add Folder…"), this);
        auto *remove = new QPushButton(tr("&Remove"), this);
        remove->setEnabled(false);
        connect(add, &QPushButton::clicked, this, [this, add] {
            const QString dir = FileActions::chooseDaemonFolder(m_client, this, add, tr("Share a Folder"));
            if (dir.isEmpty() || !m_list->findItems(dir, Qt::MatchExactly).isEmpty())
                return;
            auto *item = new QListWidgetItem(Ui::folderIcon(), dir, m_list);
            item->setData(Qt::UserRole, true); // new: share it when leaving the page
        });
        connect(remove, &QPushButton::clicked, this, [this] { delete m_list->currentItem(); });
        connect(m_list, &QListWidget::currentItemChanged, this, [remove](QListWidgetItem *cur) {
            remove->setEnabled(cur && cur->data(Qt::UserRole).toBool());
        });

        auto *buttons = new QVBoxLayout;
        buttons->addWidget(add);
        buttons->addWidget(remove);
        buttons->addStretch(1);
        auto *row = new QHBoxLayout;
        row->addWidget(m_list, 1);
        row->addLayout(buttons);
        auto *layout = new QVBoxLayout(this);
        layout->addLayout(row, 1);
        layout->addWidget(note(tr("All your friends can see these folders. Later, on the My Shares page, "
                                  "you can choose which friends see each one."),
                               this));
        connect(m_shares, &SharesService::sharesReset, this, &SharePage::showShared);
    }

    void initializePage() override { showShared(); }

    // Lists the folders that are shares already (the download folder, or
    // from before) above the ones chosen here, with who can see each: the
    // download folder stays a share when it isn't shared, visible to nobody.
    void showShared()
    {
        for (int i = m_list->count() - 1; i >= 0; --i) {
            if (!m_list->item(i)->data(Qt::UserRole).toBool())
                delete m_list->item(i);
        }
        int row = 0;
        for (const Share &s : m_shares->shares()) {
            const qsizetype n = s.friends.size();
            const QString who = s.allFriends ? tr("%1 (shared with all friends)")
                                : n == 0     ? tr("%1 (only you can see it)")
                                : n == 1     ? tr("%1 (shared with 1 friend)")
                                             : tr("%1 (shared with %n friends)", nullptr, int(n));
            auto *item = new QListWidgetItem(Ui::folderIcon(), who.arg(s.path));
            item->setForeground(QApplication::palette().color(QPalette::PlaceholderText));
            m_list->insertItem(row++, item);
        }
    }

protected:
    void changeEvent(QEvent *event) override
    {
        ApplyPage::changeEvent(event);
        if (event->type() == QEvent::PaletteChange)
            showShared(); // in the new theme's grey
    }

private:
    void apply() override
    {
        QStringList paths;
        for (int i = 0; i < m_list->count(); ++i) {
            if (m_list->item(i)->data(Qt::UserRole).toBool())
                paths.append(m_list->item(i)->text());
        }
        m_errors.clear();
        m_waiting = int(paths.size());
        if (paths.isEmpty())
            applied(QString());
        for (const QString &path : std::as_const(paths)) {
            m_shares->addShare(path, ShareSettings{}, this, [this, path](const RpcError *e) {
                if (e)
                    m_errors.append(tr("%1: %2").arg(path, Ui::sentence(e->message)));
                else
                    removeNew(path); // listed again as a share
                if (--m_waiting == 0)
                    applied(m_errors.join(u"\n\n"_s));
            });
        }
    }

    void removeNew(const QString &path)
    {
        for (QListWidgetItem *item : m_list->findItems(path, Qt::MatchExactly)) {
            if (item->data(Qt::UserRole).toBool())
                delete item;
        }
    }

    DaemonClient *m_client;
    SharesService *m_shares;
    QListWidget *m_list;
    int m_waiting = 0;    // folders the daemon hasn't answered about
    QStringList m_errors; // those it refused, and why
};

// 4. Whether friends can reach this computer.
class NetworkPage : public QWizardPage
{
public:
    NetworkPage(DaemonClient *client, UpdateService *updates)
        : m_client(client)
        , m_updates(updates)
        , m_checkUpdates(new QCheckBox(tr("Check once a day whether a newer Relvia is &available"), this))
        , m_icon(new QLabel(this))
        , m_summary(new QLabel(tr("Checking…"), this))
        , m_explanation(note(QString(), this))
        , m_timer(new QTimer(this))
    {
        setTitle(tr("Network Check"));
        setSubTitle(tr("Whether friends can connect to you. Relvia works either way, but friends "
                       "who can reach you directly get faster, more reliable transfers."));
        m_summary->setWordWrap(true);
        Ui::makeHeading(m_summary, 1.1);
        m_explanation->setTextFormat(Qt::RichText);
        auto *row = new QHBoxLayout;
        row->addWidget(m_icon, 0, Qt::AlignTop);
        row->addWidget(m_summary, 1);
        auto *layout = new QVBoxLayout(this);
        layout->addLayout(row);
        layout->addWidget(m_explanation);
        layout->addStretch(1);
        layout->addWidget(note(tr("The check finishes once a friend outside your network is connected. "
                                  "Settings ▸ Network shows the details at any time."),
                               this));
        // Off unless the user ticks it: the check tells our site that this
        // computer runs Relvia.
        m_updateNote = note(tr("Relvia then asks relvia.drakai.xyz, which learns your internet address "
                               "and Relvia version, nothing else. Nothing is downloaded or installed."),
                            this);
        layout->addSpacing(12);
        layout->addWidget(m_checkUpdates);
        layout->addWidget(m_updateNote);
        m_icon->setPixmap(StatusIcon::dot(StatusIcon::pending(), 14).pixmap(14, 14));

        m_timer->setInterval(2000);
        connect(m_timer, &QTimer::timeout, this, &NetworkPage::poll);
    }

    void initializePage() override
    {
        const bool supported = m_updates->isSupported();
        m_checkUpdates->setVisible(supported);
        m_updateNote->setVisible(supported);
        if (supported)
            m_checkUpdates->setChecked(m_updates->status().check);
        poll();
        m_timer->start();
    }
    void cleanupPage() override { m_timer->stop(); }
    bool validatePage() override
    {
        m_timer->stop();
        if (m_updates->isSupported() && m_checkUpdates->isChecked() != m_updates->status().check)
            m_updates->setCheck(m_checkUpdates->isChecked(), this,
                                [this](const RpcError *e) { warn(this, tr("Updates"), e); });
        return true;
    }

private:
    void poll()
    {
        if (m_client->state() != DaemonClient::State::Connected)
            return;
        m_client->rpc()->call(u"net.status"_s, QJsonValue(), this, [this](const QJsonValue &v) {
            const QJsonObject s = v.toObject();
            const QColor colour = StatusIcon::reachability(s.value("class"_L1).toString(),
                                                           s.value("port"_L1).toString());
            m_icon->setPixmap(StatusIcon::dot(colour, 14).pixmap(14, 14));
            m_summary->setText(s.value("summary"_L1).toString());
            QString html = s.value("explanation"_L1).toString().toHtmlEscaped();
            QString tips;
            for (const QJsonValue &t : s.value("suggestions"_L1).toArray())
                tips += u"<li>"_s + t.toString().toHtmlEscaped() + u"</li>"_s;
            if (!tips.isEmpty())
                html += u"<ul style=\"margin-left:-20px\">"_s + tips + u"</ul>"_s;
            m_explanation->setText(html);
        });
    }

    DaemonClient *m_client;
    UpdateService *m_updates;
    QCheckBox *m_checkUpdates;
    QLabel *m_updateNote = nullptr;
    QLabel *m_icon;
    QLabel *m_summary;
    QLabel *m_explanation;
    QTimer *m_timer;
};

// 5. The friend code, to send to a friend.
class CodePage : public QWizardPage
{
public:
    CodePage(SetupWizard *wizard, FriendsService *friends)
        : m_friends(friends)
        , m_code(new QPlainTextEdit(this))
    {
        setTitle(tr("Your Friend Code"));
        setSubTitle(tr("You're set up. Now send each other your friend codes, and both add "
                       "the other's."));
        setFinalPage(true);
        m_code->setReadOnly(true);
        m_code->setFont(Ui::monospaceFont());
        m_code->setFixedHeight(m_code->fontMetrics().lineSpacing() * 5 + 12);
        auto *copy = new QPushButton(tr("&Copy Code"), this);
        connect(copy, &QPushButton::clicked, this, [this] {
            QApplication::clipboard()->setText(m_friends->identity().friendCode);
            m_copiedEarly = m_friends->identity().isFindingAddress();
            m_copied->setText(m_copiedEarly
                                  ? tr("Copied, but the code isn't complete yet.")
                                  : tr("Copied. Send it to your friend by email or a message."));
        });
        m_reach = new QLabel(this);
        m_reach->setObjectName(u"reach"_s);
        m_reach->setWordWrap(true);
        m_copied = note(QString(), this);
        auto *addFriend = new QPushButton(tr("&Add a Friend Now…"), this);
        connect(addFriend, &QPushButton::clicked, wizard, &SetupWizard::requestAddFriend);

        auto *copyRow = new QHBoxLayout;
        copyRow->addWidget(copy);
        copyRow->addWidget(m_copied, 1);
        auto *addRow = new QHBoxLayout;
        addRow->addWidget(addFriend);
        addRow->addStretch(1);

        auto *layout = new QVBoxLayout(this);
        layout->addWidget(new QLabel(tr("1. Send your friend this code:"), this));
        layout->addWidget(m_code);
        layout->addWidget(m_reach);
        layout->addLayout(copyRow);
        layout->addSpacing(12);
        layout->addWidget(new QLabel(tr("2. When your friend sends you their code, add them:"), this));
        layout->addLayout(addRow);
        layout->addStretch(1);
        layout->addWidget(note(tr("If your friend can already reach you, one of you is enough: the "
                                  "other gets a friend request."),
                               this));
        layout->addWidget(note(tr("A friend code isn't secret, but only people whose code you add can "
                                  "see what you share."),
                               this));

        auto fill = [this] {
            const Identity &id = m_friends->identity();
            m_code->setPlainText(id.friendCode);
            const QString note = FriendCodes::reachNote(id);
            m_reach->setText(note);
            m_reach->setVisible(!note.isEmpty());
            if (m_copiedEarly && !id.isFindingAddress())
                m_copied->setText(id.isCodeLocal() ? QString()
                                                   : tr("Your internet address was found. Copy the code again."));
        };
        connect(m_friends, &FriendsService::identityChanged, this, fill);
        fill();
    }

private:
    FriendsService *m_friends;
    QPlainTextEdit *m_code;
    QLabel *m_copied;
    QLabel *m_reach;            // where the code works, if that's limited
    bool m_copiedEarly = false; // last copied while our address was being looked for
};

} // namespace

SetupWizard::SetupWizard(DaemonClient *client, FriendsService *friends, SharesService *shares,
                         TransfersService *transfers, UpdateService *updates, QWidget *parent)
    : QWizard(parent)
    , m_client(client)
    , m_profile(client->profile().id)
{
    setWindowTitle(client->profile().isLocal() ? tr("Set Up Relvia")
                                               : tr("Set Up Relvia — %1").arg(client->profile().name));
#ifdef Q_OS_WIN
    // Qt 6.8 switches to AeroStyle on show, which paints its own title into a
    // DWM-extended frame: light in dark mode, below the real title bar, and
    // jumping about while the window is dragged. Elsewhere the platform's
    // style stays.
    setWizardStyle(QWizard::ModernStyle);
#endif
    setOption(QWizard::NoBackButtonOnStartPage);
    setOption(QWizard::NoCancelButtonOnLastPage);
    setButtonText(QWizard::CancelButton, tr("Skip Setup"));
    addPage(new NamePage(friends));
    addPage(new DownloadsPage(client, transfers));
    addPage(new SharePage(client, shares));
    addPage(new NetworkPage(client, updates));
    addPage(new CodePage(this, friends));
    resize(640, 500);
}

void SetupWizard::requestAddFriend()
{
    m_addFriend = true;
    accept();
}

void SetupWizard::done(int result)
{
    // Connected to another daemon meanwhile: just close.
    if (m_client->profile().id != m_profile) {
        QWizard::done(result);
        return;
    }
    if (result == QDialog::Rejected
        && QMessageBox::question(this, tr("Skip Setup"),
                                 tr("Skip the rest of setup? You can change all of this later in Settings "
                                    "and on the My Shares page."))
               != QMessageBox::Yes) {
        return;
    }
    // Either way it isn't offered again.
    if (m_client->state() == DaemonClient::State::Connected)
        m_client->rpc()->call(u"daemon.setupComplete"_s, QJsonValue(), nullptr, [](const QJsonValue &) {});
    QWizard::done(result);
}
