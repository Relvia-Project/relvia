// SPDX-License-Identifier: GPL-3.0-or-later
#include "views/MainWindow.h"

#include "client/FileLists.h"
#include "client/FriendsService.h"
#include "client/MappingHealth.h"
#include "client/SharesService.h"
#include "client/TransfersService.h"
#include "client/Updates.h"
#include "models/StatusIcon.h"
#include "views/BrowsePage.h"
#include "views/ConnectionsDialog.h"
#include "views/DisconnectedPage.h"
#include "views/DockEvents.h"
#include "views/DownloadActions.h"
#include "views/FileActions.h"
#include "views/SetupWizard.h"
#include "views/FriendsPage.h"
#include "views/PairDialog.h"
#include "views/SettingsDialog.h"
#include "views/PathMappingsDialog.h"
#include "views/SearchPage.h"
#include "views/SharesPage.h"
#include "views/StatisticsDialog.h"
#include "views/TransfersPage.h"
#include "views/TrayIcon.h"
#include "views/UpdateBar.h"
#include "views/AppIcon.h"
#include "views/AppSettings.h"
#include "views/UiHelpers.h"

#include <QAction>
#include <QActionGroup>
#include <QApplication>
#include <QClipboard>
#include <QCloseEvent>
#include <QDesktopServices>
#include <QDir>
#include <QEvent>
#include <QHBoxLayout>
#include <QLabel>
#include <QMenuBar>
#include <QMessageBox>
#include <QSettings>
#include <QSplitter>
#include <QStackedWidget>
#include <QTabBar>
#include <QTabWidget>
#include <QStatusBar>
#include <QHeaderView>
#include <QJsonArray>
#include <QJsonObject>
#include <QPushButton>
#include <QTimer>
#include <QTreeView>
#include <QUrl>
#include <QVBoxLayout>

#include <utility>

using namespace Qt::StringLiterals;

MainWindow::MainWindow(DaemonClient *client, ProfileStore *profiles, QWidget *parent)
    : QMainWindow(parent)
    , m_client(client)
    , m_profiles(profiles)
    , m_friends(new FriendsService(client, this))
    , m_shares(new SharesService(client, this))
    , m_lists(new FileListService(client, this))
    , m_transfers(new TransfersService(client, this))
    , m_updates(new UpdateService(client, this))
    , m_updateBar(new UpdateBar(client, m_updates, this))
    , m_mappingHealth(new MappingHealth(client, this))
    , m_files(new FileActions(client, m_mappingHealth, this))
    , m_downloads(new DownloadActions(m_transfers, m_shares, m_files, this))
    , m_root(new QStackedWidget(this))
    , m_disconnected(new DisconnectedPage(client, profiles, this))
    , m_tabs(new QTabWidget(this))
    , m_connIcon(new QLabel(this))
    , m_connText(new QLabel(this))
    , m_friendsIcon(new QLabel(this))
    , m_friendsText(new QLabel(this))
    , m_indexText(new QLabel(this))
    , m_transferText(new QLabel(this))
    , m_tray(nullptr)
{
    setMinimumSize(720, 480);
    setWindowIcon(AppIcon::icon());
    // The notification area keeps the GUI running with no window open; quit()
    // ends it.
    QApplication::setQuitOnLastWindowClosed(false);

    m_tabs->setDocumentMode(true);
    m_tabs->setUsesScrollButtons(true);
    m_tabs->setIconSize(QSize(16, 16));

    m_root->addWidget(m_disconnected);
    m_root->addWidget(m_tabs);
    // The update bar above everything, when there's an update to tell of.
    auto *central = new QWidget(this);
    auto *centralLayout = new QVBoxLayout(central);
    centralLayout->setContentsMargins(0, 0, 0, 0);
    centralLayout->setSpacing(0);
    centralLayout->addWidget(m_updateBar);
    centralLayout->addWidget(m_root, 1);
    setCentralWidget(central);

    createPages();
    createMenus();
    createStatusBar();
    restoreSettings();

    connect(m_client, &DaemonClient::stateChanged, this, &MainWindow::onStateChanged);
    connect(m_client, &DaemonClient::statusChanged, this, &MainWindow::onStateChanged);
    connect(m_disconnected, &DisconnectedPage::manageConnectionsRequested, this,
            &MainWindow::manageConnections);
    connect(m_disconnected, &DisconnectedPage::pairAgainRequested, this, &MainWindow::pairAgain);
    connect(m_disconnected, &DisconnectedPage::readTokenRequested, this, &MainWindow::readToken);
    connect(m_shares, &SharesService::indexStatusChanged, this, &MainWindow::updateIndexSummary);
    connect(m_friends, &FriendsService::summaryChanged, this, &MainWindow::updateFriendsSummary);
    connect(m_transfers, &TransfersService::ratesChanged, this, &MainWindow::updateTransfersSummary);
    connect(m_transfers, &TransfersService::downloadsReset, this, &MainWindow::updateTransfersSummary);
    connect(m_transfers, &TransfersService::downloadChanged, this, &MainWindow::updateTransfersSummary);
    connect(m_transfers, &TransfersService::downloadCompleted, this, [this](const Download &d) {
        statusBar()->showMessage(tr("Downloaded %1").arg(d.name), 5000);
    });
    connect(m_downloads, &DownloadActions::message, this,
            [this](const QString &text) { statusBar()->showMessage(text, 5000); });
    connect(m_downloads, &DownloadActions::showDownload, this, [this](qint64 id) {
        showPage(m_transfersPage);
        m_transfersPage->showDownload(id);
    });
    connect(m_files, &FileActions::message, this,
            [this](const QString &text) { statusBar()->showMessage(text, 4000); });
    connect(m_files, &FileActions::pathMappingRequested, this,
            [this](const QString &path) { editPathMappings({}, path); });
    connect(m_mappingHealth, &MappingHealth::checked, this,
            [this](const PathMapping &rule, const MappingHealth::Result &r) {
                const QString prefix = tr("Path mapping %1 → %2:").arg(rule.daemonPath, rule.localPath);
                if (r.failed())
                    statusBar()->showMessage(prefix + u' ' + r.detail, 10000);
                else if (statusBar()->currentMessage().startsWith(tr("Path mapping ")))
                    statusBar()->clearMessage(); // an earlier failure, now fixed
            });
    connect(m_friends, &FriendsService::loadedChanged, this, &MainWindow::updateFriendsSummary);
    connect(m_friends, &FriendsService::requestsChanged, this, &MainWindow::updateFriendsSummary);
    connect(m_friends, &FriendsService::suggestionsChanged, this, &MainWindow::updateFriendsSummary);

    m_tray = new TrayIcon(m_client, m_friends, m_transfers, m_files, this);
    connect(m_tray, &TrayIcon::showWindowRequested, this, &MainWindow::bringToFront);
    connect(m_tray, &TrayIcon::showFriendsRequested, this, [this] {
        bringToFront();
        showFriendsPage();
    });
    connect(m_tray, &TrayIcon::showTransfersRequested, this, [this](qint64 id) {
        bringToFront();
        showPage(m_transfersPage);
        m_transfersPage->showDownload(id);
    });
    connect(m_tray, &TrayIcon::showDownloadGroupRequested, this, [this](qint64 id) {
        bringToFront();
        showPage(m_transfersPage);
        m_transfersPage->showGroup(id);
    });
    connect(m_tray, &TrayIcon::quitRequested, this, &MainWindow::quit);
#ifdef Q_OS_MACOS
    m_dock = new DockEvents(this);
    connect(m_dock, &DockEvents::activated, this, [this] {
        if (isHidden() && !m_quitting && m_started)
            bringToFront();
    });
    connect(m_dock, &DockEvents::quitRequested, this, &MainWindow::quit);
#endif
    connect(m_updateBar, &UpdateBar::newNotice, this, [this](const UpdateNotice &n) {
        m_tray->showMessage(tr("Relvia %1 is available").arg(n.latest), n.text);
    });
    // Signing out or shutting down quits without asking anything.
    connect(qApp, &QGuiApplication::commitDataRequest, this, [this] { saveSettings(); });
    onStateChanged();
    updateFriendsSummary();
    updateTitle();
}

void MainWindow::createPages()
{
    m_friendsPage = new FriendsPage(m_friends, this);
    m_friendsRow = m_tabs->count();
    addPage(Ui::themeIcon(QIcon::ThemeIcon::AddressBookNew), tr("Friends"), m_friendsPage);
    m_transfersPage = new TransfersPage(m_client, m_transfers, m_friends, m_shares, m_files, this);
    m_transfersRow = m_tabs->count();
    // Arrows up and down (Fluent "Sort"): downloads and uploads.
    addPage(Ui::symbolIcon(0xE8CB, QIcon::fromTheme(u"network-transmit-receive"_s,
                                                    Ui::themeIcon(QIcon::ThemeIcon::GoDown))),
            tr("Transfers"), m_transfersPage);
    m_searchPage = new SearchPage(m_friends, m_lists, m_downloads, this);
    addPage(Ui::themeIcon(QIcon::ThemeIcon::SystemSearch), tr("Search"), m_searchPage);
    m_browsePage = new BrowsePage(m_friends, m_lists, m_shares, m_downloads, this);
    addPage(Ui::themeIcon(QIcon::ThemeIcon::FolderOpen), tr("Browse"), m_browsePage);
    connect(m_searchPage, &SearchPage::showInBrowse, this,
            [this](const QString &friendId, qint64 shareId, const QString &path, const QString &name) {
                showPage(m_browsePage);
                m_browsePage->showLocation(friendId, shareId, path, name);
            });
    connect(m_friendsPage, &FriendsPage::browseRequested, this, [this](const QString &friendId) {
        showPage(m_browsePage);
        m_browsePage->showFriend(friendId);
    });
    m_sharesPage = new SharesPage(m_client, m_shares, m_friends, this);
    connect(m_sharesPage, &SharesPage::pathMappingRequested, this,
            [this](const QString &path) { editPathMappings({}, path); });
    // A folder with an arrow out of it (Fluent "MoveToFolder"): folders you give out.
    addPage(Ui::symbolIcon(0xE8DE, QIcon::fromTheme(u"folder-publicshare"_s,
                                                    Ui::themeIcon(QIcon::ThemeIcon::DriveHarddisk))),
            tr("My Shares"), m_sharesPage);
    m_tabs->setCurrentIndex(0);
    // Room between the tabs and a page's content: half the tabs' height.
    const int gap = m_tabs->tabBar()->sizeHint().height() / 2;
    for (int i = 0; i < m_tabs->count(); ++i) {
        if (QLayout *l = m_tabs->widget(i)->layout()) {
            QMargins m = l->contentsMargins();
            m.setTop(gap);
            l->setContentsMargins(m);
        }
    }
}

void MainWindow::addPage(const QIcon &icon, const QString &name, QWidget *page)
{
    m_tabs->addTab(page, icon, name);
}

void MainWindow::createMenus()
{
    QMenu *file = menuBar()->addMenu(tr("&File"));
    m_connectMenu = file->addMenu(tr("&Connect To"));
    m_connectMenu->setIcon(Ui::themeIcon(QIcon::ThemeIcon::NetworkWired));
    connect(m_connectMenu, &QMenu::aboutToShow, this, &MainWindow::rebuildConnectMenu);
    rebuildConnectMenu(); // so the menu isn't empty (and has shortcuts) before first shown
    QAction *reconnect = file->addAction(tr("&Reconnect to Daemon"), m_client,
                                         &DaemonClient::reconnectNow);
    reconnect->setIcon(Ui::themeIcon(QIcon::ThemeIcon::ViewRefresh));
    QAction *stop = file->addAction(tr("S&top Daemon"), this, &MainWindow::stopDaemon);
    stop->setIcon(Ui::themeIcon(QIcon::ThemeIcon::ProcessStop));
    QAction *restart = file->addAction(tr("R&estart Daemon"), this, &MainWindow::restartDaemon);
    QAction *mappings = file->addAction(tr("Path &Mappings…"), this, [this] { editPathMappings(); });
    mappings->setToolTip(tr("Where this daemon's folders are mounted on this computer"));
    file->setToolTipsVisible(true);
    connect(file, &QMenu::aboutToShow, this, [this, stop, restart, mappings] {
        stop->setEnabled(m_client->canStopDaemon());
        restart->setEnabled(m_client->canRestartDaemon());
        const bool lacksRestart = m_client->state() == DaemonClient::State::Connected
                                  && !m_client->canRestartDaemon();
        restart->setToolTip(lacksRestart ? tr("This daemon is too old to be restarted from here. "
                                              "Update Relvia where it runs.")
                                         : QString());
        mappings->setEnabled(!m_client->profile().isLocal());
    });
    file->addSeparator();
    m_settingsAction = file->addAction(tr("&Settings…"), QKeySequence::Preferences, this,
                                       &MainWindow::showSettings);
    if (m_settingsAction->shortcut().isEmpty())
        m_settingsAction->setShortcut(QKeySequence(Qt::CTRL | Qt::Key_Comma));
    m_settingsAction->setIcon(Ui::themeIcon(QIcon::ThemeIcon::DocumentProperties));
    m_settingsAction->setMenuRole(QAction::PreferencesRole);
    file->addSeparator();
    QAction *quit = file->addAction(tr("&Quit"), QKeySequence::Quit, this, &MainWindow::quit);
    quit->setIcon(Ui::themeIcon(QIcon::ThemeIcon::ApplicationExit));
    quit->setMenuRole(QAction::QuitRole);

    QMenu *view = menuBar()->addMenu(tr("&View"));
    auto *group = new QActionGroup(this);
    for (int i = 0; i < m_tabs->count(); ++i) {
        QAction *a = view->addAction(m_tabs->tabIcon(i), m_tabs->tabText(i));
        a->setCheckable(true);
        a->setShortcut(QKeySequence(Qt::CTRL | Qt::Key(Qt::Key_1 + i)));
        group->addAction(a);
        connect(a, &QAction::triggered, this, [this, i] { m_tabs->setCurrentIndex(i); });
        m_pageActions.append(a);
    }
    connect(m_tabs, &QTabWidget::currentChanged, this, [this](int row) {
        if (row >= 0 && row < m_pageActions.size())
            m_pageActions[row]->setChecked(true);
    });
    if (!m_pageActions.isEmpty())
        m_pageActions.first()->setChecked(true);

    QMenu *friends = menuBar()->addMenu(tr("F&riends"));
    QAction *addFriend = friends->addAction(Ui::themeIcon(QIcon::ThemeIcon::ContactNew),
                                            tr("&Add Friend…"), QKeySequence(Qt::CTRL | Qt::SHIFT | Qt::Key_A),
                                            this, [this] {
                                                showFriendsPage();
                                                m_friendsPage->addFriend();
                                            });
    addFriend->setToolTip(tr("Add a friend from the friend code they sent you"));
    QAction *myCode = friends->addAction(tr("&My Friend Code…"), this, [this] {
        m_friendsPage->showMyCode();
    });
    myCode->setToolTip(tr("Show the code to send to friends"));
    QAction *copyCode = friends->addAction(Ui::themeIcon(QIcon::ThemeIcon::EditCopy),
                                           tr("&Copy My Friend Code"), this, &MainWindow::copyMyCode);
    m_connectedActions = {addFriend, myCode, copyCode};

    QAction *find = new QAction(Ui::themeIcon(QIcon::ThemeIcon::SystemSearch), tr("&Find Files…"), this);
    find->setShortcut(QKeySequence::Find);
    connect(find, &QAction::triggered, this, [this] {
        showPage(m_searchPage);
        m_searchPage->focusSearch();
    });
    view->insertAction(view->actions().value(0), find);
    view->insertSeparator(view->actions().value(1));
    addAction(find); // works while the menu bar is hidden too
    m_connectedActions << find;

    QMenu *help = menuBar()->addMenu(tr("&Help"));
    help->addAction(tr("&User Guide"), this, [this] {
        openWebPage(u"https://github.com/Relvia-Project/relvia#readme"_s);
    });
    QAction *statistics = help->addAction(tr("&Statistics…"), this, &MainWindow::showStatistics);
    help->setToolTipsVisible(true);
    connect(help, &QMenu::aboutToShow, this, [this, statistics] {
        const bool supported = StatisticsDialog::isSupported(m_client);
        statistics->setEnabled(supported);
        statistics->setToolTip(!supported && m_client->state() == DaemonClient::State::Connected
                                   ? tr("This daemon is too old to keep statistics. "
                                        "Update Relvia where it runs.")
                                   : tr("How much you have sent, received and relayed"));
    });
    m_connectedActions << help->addAction(tr("View &Log…"), this, [this] {
        AdvancedSettingsPage::showLog(m_client, this);
    });
    help->addAction(tr("&Report a Problem…"), this, [this] {
        openWebPage(u"https://github.com/Relvia-Project/relvia/issues"_s);
    });
    help->addSeparator();
    QAction *about = help->addAction(tr("&About Relvia"), this, &MainWindow::showAbout);
    about->setIcon(Ui::themeIcon(QIcon::ThemeIcon::HelpAbout));
    about->setMenuRole(QAction::AboutRole);
    help->addAction(tr("About &Qt"), qApp, &QApplication::aboutQt)->setMenuRole(QAction::AboutQtRole);
}

void MainWindow::createStatusBar()
{
    // The style draws a separator at the right of each item: keep the text as
    // clear of it as the next item is (the bar adds space before each one).
    const QMargins margins(4, 0, 6, 0);
    auto *box = new QWidget(this);
    auto *layout = new QHBoxLayout(box);
    layout->setContentsMargins(margins);
    layout->setSpacing(6);
    layout->addWidget(m_connIcon);
    layout->addWidget(m_connText);
    statusBar()->addWidget(box);

    auto *friendsBox = new QWidget(this);
    auto *friendsLayout = new QHBoxLayout(friendsBox);
    friendsLayout->setContentsMargins(margins);
    friendsLayout->setSpacing(6);
    friendsLayout->addWidget(m_friendsIcon);
    friendsLayout->addWidget(m_friendsText);
    m_indexText->setAccessibleName(tr("Indexing progress"));
    m_indexText->setContentsMargins(margins);
    m_indexText->hide();
    statusBar()->addPermanentWidget(m_indexText);
    m_transferText->setAccessibleName(tr("Transfer speeds"));
    m_transferText->setContentsMargins(margins);
    m_transferText->hide();
    statusBar()->addPermanentWidget(m_transferText);
    statusBar()->addPermanentWidget(friendsBox);
}

void MainWindow::updateIndexSummary()
{
    const IndexStatus &st = m_shares->indexStatus();
    const QString text = indexSummary(st);
    if (text.isEmpty()) {
        m_indexText->hide();
        return;
    }
    // Keep the status bar short: "Indexing 40%" plus the full line as a tooltip.
    QString shortText = st.isPaused() ? tr("Indexing paused") : tr("Indexing…");
    if (st.bytesTotal > 0)
        shortText += u" %1%"_s.arg(int(100.0 * double(st.bytesDone) / double(st.bytesTotal)));
    m_indexText->setText(shortText);
    m_indexText->setToolTip(text);
    m_indexText->show();
}

void MainWindow::updateTransfersSummary()
{
    const double down = m_transfers->downloadRate();
    const double up = m_transfers->uploadRate();
    QStringList parts;
    if (down > 0)
        parts.append(u"↓ "_s + TransferFormat::rate(down));
    if (up > 0)
        parts.append(u"↑ "_s + TransferFormat::rate(up));
    m_transferText->setText(parts.join(u"  "_s));
    m_transferText->setVisible(!parts.isEmpty());

    // Unfinished downloads on the tab.
    const int running = m_transfers->runningCount();
    if (m_transfersRow >= 0)
        m_tabs->setTabText(m_transfersRow, running > 0 ? tr("Transfers (%1)").arg(running) : tr("Transfers"));
}

void MainWindow::updateFriendsSummary()
{
    const bool show = m_client->state() == DaemonClient::State::Connected && m_friends->isLoaded();
    const int total = int(m_friends->friends().size());
    const int online = m_friends->onlineCount();
    m_friendsIcon->setVisible(show);
    m_friendsText->setVisible(show);
    updateStatusDots();
    if (show) {
        m_friendsText->setText(total == 0 ? tr("No friends yet")
                                          : total == 1 ? tr("%1/1 friend online").arg(online)
                                                       : tr("%1/%2 friends online").arg(online).arg(total));
    }
    // Show pending requests and introductions on the tab.
    if (m_friendsRow >= 0) {
        const qsizetype pending = show ? m_friends->pendingCount() : 0;
        m_tabs->setTabText(m_friendsRow, pending > 0 ? tr("Friends (%1)").arg(pending) : tr("Friends"));
    }
}

void MainWindow::updateStatusDots()
{
    const DaemonClient::State state = m_client->state();
    m_connIcon->setPixmap(StatusIcon::dot(state == DaemonClient::State::Connected      ? StatusIcon::online()
                                          : state == DaemonClient::State::Disconnected ? StatusIcon::offline()
                                                                                       : StatusIcon::pending())
                              .pixmap(10, 10));
    m_friendsIcon->setPixmap(
        StatusIcon::dot(m_friends->onlineCount() > 0 ? StatusIcon::online() : StatusIcon::offline())
            .pixmap(10, 10));
}

void MainWindow::changeEvent(QEvent *event)
{
    QMainWindow::changeEvent(event);
    if (event->type() == QEvent::PaletteChange)
        updateStatusDots();
}

void MainWindow::showFriendsPage()
{
    m_tabs->setCurrentIndex(m_friendsRow);
}

void MainWindow::showPage(QWidget *page)
{
    m_tabs->setCurrentWidget(page);
}

void MainWindow::copyMyCode()
{
    const Identity &id = m_friends->identity();
    if (id.friendCode.isEmpty())
        return;
    if (id.isFindingAddress()) {
        // Copied now, it wouldn't work from elsewhere: the dialog says so, and
        // shows when it's ready.
        m_friendsPage->showMyCode();
        return;
    }
    QApplication::clipboard()->setText(id.friendCode);
    if (id.isCodeLocal())
        statusBar()->showMessage(tr("Your friend code was copied, but it only works on your own network or "
                                    "through a friend in common right now."),
                                 10000);
    else
        statusBar()->showMessage(tr("Your friend code was copied to the clipboard."), 4000);
}

void MainWindow::onStateChanged()
{
    using State = DaemonClient::State;
    const State state = m_client->state();
    const bool connected = state == State::Connected;
    m_root->setCurrentWidget(connected ? static_cast<QWidget *>(m_tabs) : m_disconnected);

    QString text;
    switch (state) {
    case State::Connected: {
        const DaemonStatus &s = m_client->status();
        text = tr("Connected to daemon %1 on %2").arg(s.version, s.hostname);
        break;
    }
    case State::Connecting:
    case State::StartingDaemon:
        text = state == State::Connecting ? tr("Connecting…") : tr("Starting daemon…");
        break;
    case State::Disconnected:
        text = tr("Not connected");
        break;
    }
    m_connText->setText(text);
    if (m_settingsAction)
        m_settingsAction->setEnabled(connected);
    for (QAction *a : std::as_const(m_connectedActions))
        a->setEnabled(connected);
    updateFriendsSummary();
    if (connected) {
        maybeOfferSetup();
        offerRevokeOldPairing();
    } else if (state == State::Disconnected)
        m_setupOffered.clear();
}

void MainWindow::maybeOfferSetup()
{
    const QString profile = m_client->profile().id;
    if (m_client->status().setupDone || m_setupOffered == profile)
        return;
    m_setupOffered = profile;
    QTimer::singleShot(0, this, [this, profile] {
        if (m_client->profile().id != profile || m_client->state() != DaemonClient::State::Connected)
            return;
        auto *wizard = new SetupWizard(m_client, m_friends, m_shares, m_transfers, m_updates, this);
        wizard->setAttribute(Qt::WA_DeleteOnClose);
        connect(wizard, &QDialog::accepted, this, [this, wizard] {
            if (wizard->addFriendRequested()) {
                showFriendsPage();
                m_friendsPage->addFriend();
            }
        });
        // A wizard for one daemon makes no sense once connected to another.
        connect(m_client, &DaemonClient::stateChanged, wizard, [this, wizard, profile] {
            if (m_client->profile().id != profile)
                wizard->close();
        });
        wizard->open();
    });
}

bool MainWindow::localDaemonAvailable() const
{
    return !m_client->daemonExecutable().isEmpty();
}

void MainWindow::rebuildConnectMenu()
{
    m_connectMenu->clear();
    auto *group = new QActionGroup(m_connectMenu);
    const QString current = m_client->profile().id;
    for (const ConnectionProfile &p : m_profiles->profiles()) {
        QString label = p.name;
        label.replace(u'&', u"&&"_s);
        QAction *a = m_connectMenu->addAction(label);
        a->setCheckable(true);
        a->setChecked(p.id == current);
        a->setToolTip(p.target());
        group->addAction(a);
        const QString id = p.id;
        connect(a, &QAction::triggered, this, [this, id] {
            if (id != m_client->profile().id)
                connectToProfile(id);
        });
    }
    if (!m_profiles->isEmpty())
        m_connectMenu->addSeparator();
    m_connectMenu->addAction(tr("Add &Remote Daemon…"), this, &MainWindow::addRemoteDaemon);
    m_connectMenu->addAction(tr("&Manage Connections…"), this, &MainWindow::manageConnections);
}

void MainWindow::updateTitle()
{
    const ConnectionProfile *p = m_profiles->find(m_client->profile().id);
    const QString name = p ? p->name : m_client->profile().name;
    setWindowTitle(name.isEmpty() ? u"Relvia"_s : tr("Relvia — %1").arg(name));
}

void MainWindow::connectToProfile(const QString &id)
{
    const ConnectionProfile *p = m_profiles->find(id);
    if (!p)
        return;
    if (m_oldPairing.profileId != id)
        m_oldPairing = {};
    m_profiles->setLastUsedId(id);
    m_profiles->save();
    saveLayout();
    // Leaving a daemon we started is like quitting: it was there for us.
    m_client->setProfile(*p, AppSettings::instance()->stopDaemonOnQuit());
    AppSettings::instance()->setCurrentProfile(id);
    restoreLayout();
    updateTitle();
    m_client->start();
}

void MainWindow::addRemoteDaemon()
{
    PairDialog dlg(this);
    if (dlg.exec() != QDialog::Accepted)
        return;
    const ConnectionProfile p = dlg.profile();
    m_profiles->upsert(p);
    m_profiles->save();
    connectToProfile(p.id);
}

void MainWindow::manageConnections()
{
    ConnectionsDialog dlg(m_profiles, m_client->profile().id, localDaemonAvailable(), this);
    connect(&dlg, &ConnectionsDialog::profilesChanged, this, &MainWindow::updateTitle);
    dlg.setEditMappings([this, &dlg](const QString &id) { editPathMappings(id, {}, &dlg); });
    if (dlg.exec() == QDialog::Accepted && !dlg.connectToId().isEmpty())
        connectToProfile(dlg.connectToId());
}

void MainWindow::editPathMappings(const QString &profileId, const QString &suggestFor,
                                  QWidget *parent)
{
    const QString id = profileId.isEmpty() ? m_client->profile().id : profileId;
    const ConnectionProfile *stored = m_profiles->find(id);
    if (!stored || stored->isLocal())
        return;
    ConnectionProfile p = *stored;
    PathMappingsDialog dlg(m_client, p, parent ? parent : this);
    if (!suggestFor.isEmpty())
        dlg.addSuggested(suggestFor);
    if (dlg.exec() != QDialog::Accepted)
        return;
    p.mappings = dlg.mappings();
    m_profiles->upsert(p);
    m_profiles->save();
    if (m_client->profile().id == id)
        m_client->setPathMappings(p.mappings);
}

void MainWindow::pairAgain()
{
    const ConnectionProfile current = m_client->profile();
    if (current.isLocal())
        return;
    PairDialog dlg(this);
    dlg.setExistingProfile(current);
    if (dlg.exec() != QDialog::Accepted)
        return;
    const ConnectionProfile p = dlg.profile();
    m_profiles->upsert(p);
    m_profiles->save();
    // The daemon still has the old pairing, and its key still works.
    if (!current.controllerId.isEmpty() && current.controllerId != p.controllerId)
        m_oldPairing = {p.id, current.controllerId};
    connectToProfile(p.id);
}

void MainWindow::readToken()
{
    const QString id = m_client->profile().id;
    if (!m_profiles->reloadToken(id))
        return; // the page says why
    m_client->setProfile(*m_profiles->find(id));
    m_client->start();
}

void MainWindow::offerRevokeOldPairing()
{
    const QString profileId = m_client->profile().id;
    if (m_oldPairing.profileId.isEmpty() || m_oldPairing.profileId != profileId)
        return;
    const QString oldId = std::exchange(m_oldPairing, {}).controllerId;
    m_client->rpc()->call(
        u"controllers.list"_s, QJsonValue(), this,
        [this, profileId, oldId](const QJsonValue &result) {
            QString name;
            bool listed = false;
            for (const QJsonValue &v : result.toArray()) {
                const QJsonObject c = v.toObject();
                if (c.value(u"id"_s).toString() == oldId) {
                    listed = true;
                    name = c.value(u"name"_s).toString();
                }
            }
            if (!listed)
                return; // revoked already
            QMessageBox box(QMessageBox::Question, tr("Remove the Old Pairing?"),
                            tr("%1 still has this computer's previous pairing (“%2”), and its "
                               "key still works. Relvia doesn't use it any more.")
                                .arg(m_client->profile().name, name),
                            QMessageBox::NoButton, this);
            box.setInformativeText(tr("Remove it from %1?").arg(m_client->profile().name));
            QPushButton *remove = box.addButton(tr("&Remove"), QMessageBox::AcceptRole);
            box.addButton(tr("&Keep"), QMessageBox::RejectRole);
            box.setDefaultButton(remove);
            box.exec();
            if (box.clickedButton() != remove || m_client->profile().id != profileId
                || m_client->state() != DaemonClient::State::Connected)
                return;
            m_client->rpc()->call(
                u"controllers.revoke"_s, QJsonObject{{u"id"_s, oldId}}, this,
                [this](const QJsonValue &) {
                    statusBar()->showMessage(tr("Removed the old pairing."), 5000);
                },
                [this](const RpcError &e) {
                    statusBar()->showMessage(tr("Couldn't remove the old pairing: %1").arg(e.message),
                                             10000);
                });
        },
        [](const RpcError &) {});
}

void MainWindow::showSettings()
{
    SettingsDialog dlg(m_client, m_friends, m_transfers, m_updates, this);
    dlg.exec();
}

void MainWindow::openWebPage(const QString &url)
{
    if (!QDesktopServices::openUrl(QUrl(url)))
        QMessageBox::warning(this, tr("Open Web Page"), tr("Couldn't open a web browser. The page is %1").arg(url));
}

void MainWindow::showStatistics()
{
    if (!m_statistics) {
        m_statistics = new StatisticsDialog(m_client, this);
        m_statistics->setAttribute(Qt::WA_DeleteOnClose);
        connect(m_statistics, &StatisticsDialog::showOnlyCopies, this, [this] {
            showPage(m_browsePage);
            m_browsePage->showOnlyCopies();
            activateWindow();
        });
    }
    m_statistics->show();
    m_statistics->raise();
    m_statistics->activateWindow();
}

void MainWindow::showAbout()
{
    QString daemon;
    if (m_client->state() == DaemonClient::State::Connected)
        daemon = tr("<p>Connected daemon: %1 (%2/%3)</p>")
                     .arg(m_client->status().version.toHtmlEscaped(),
                          m_client->status().os.toHtmlEscaped(),
                          m_client->status().arch.toHtmlEscaped());

    // The licenses of what the installer, AppImage or Mac app bundles (Qt, the Go
    // modules in the daemon, …). Packages built against the system's Qt
    // have none of their own.
    QString licenses;
    const QDir appDir(QCoreApplication::applicationDirPath());
    for (const QString &rel : {u"licenses"_s, u"../share/doc/relvia"_s, u"../Resources/licenses"_s}) {
        if (appDir.exists(rel)) {
            licenses = tr("<p>The licenses of Qt and of the other third-party software included "
                          "are in the <a href=\"%1\">licenses folder</a>.</p>")
                           .arg(QUrl::fromLocalFile(QDir::cleanPath(appDir.filePath(rel))).toString(
                               QUrl::FullyEncoded));
            break;
        }
    }

    QMessageBox::about(
        this, tr("About Relvia"),
        tr("<h3>Relvia %1</h3>"
           "<p>Friend-to-friend file sharing for small, trusted groups.</p>"
           "%2"
           "<p>Copyright © 2026 DrakiaXYZ</p>"
           "<p>This program is free software: you can redistribute it and/or modify it under "
           "the terms of the <a href=\"https://www.gnu.org/licenses/gpl-3.0.html\">GNU General "
           "Public License</a>, version 3 or later.</p>"
           "<p>It uses Qt %3, copyright © The Qt Company Ltd. and other contributors, under the "
           "<a href=\"https://www.gnu.org/licenses/lgpl-3.0.html\">GNU Lesser General Public "
           "License</a>, version 3.</p>"
           "%4")
            .arg(QApplication::applicationVersion(), daemon, QString::fromLatin1(qVersion()), licenses));
}

void MainWindow::closeEvent(QCloseEvent *event)
{
    saveSettings();
    if (!m_quitting && m_tray->isVisible() && AppSettings::instance()->closeToTray()) {
        // Keep running in the notification area.
        event->ignore();
        hide();
        if (!AppSettings::instance()->trayHintShown()) {
            AppSettings::instance()->setTrayHintShown();
            m_tray->showMessage(tr("Relvia is still running"),
                                tr("It keeps running here so it can tell you about finished "
                                   "downloads and friend requests. Quit it from this icon's menu."));
        }
        return;
    }
    event->accept();
    if (!m_quitting)
        quit();
}

void MainWindow::showAtStartup(bool minimized)
{
    m_started = true;
    if (!minimized) {
        show();
        return;
    }
    if (m_tray->isVisible())
        return; // in the notification area only
    showMinimized();
}

void MainWindow::bringToFront()
{
    if (isMinimized())
        showNormal();
    else
        show();
    raise();
    activateWindow();
}

void MainWindow::quit()
{
    if (m_quitting)
        return;
    m_quitting = true;
    if (m_dock)
        m_dock->allowQuit();
    saveSettings();
    // Only a daemon we started: one started otherwise (the Windows service,
    // a systemd unit, by hand) was meant to run without us.
    const bool stopDaemon = AppSettings::instance()->stopDaemonOnQuit() && m_client->startedDaemon();
    if (!stopDaemon) {
        QApplication::quit();
        return;
    }
    // Stop the local daemon first; don't wait long if it doesn't answer.
    hide();
    m_client->setDaemonExecutable({}); // no relaunch when it goes away
    m_client->rpc()->call(
        u"daemon.shutdown"_s, QJsonValue(), this, [](const QJsonValue &) { QApplication::quit(); },
        [](const RpcError &) { QApplication::quit(); });
    QTimer::singleShot(3000, qApp, &QApplication::quit);
}

void MainWindow::stopDaemon()
{
    if (!m_client->canStopDaemon())
        return;
    QMessageBox box(QMessageBox::Question, tr("Stop the Daemon?"),
                    tr("Stop the Relvia daemon on this computer?"), QMessageBox::NoButton, this);
    box.setInformativeText(tr("Friends can't download from you, and your downloads stop, until it "
                              "runs again."));
    QPushButton *stop = box.addButton(tr("&Stop"), QMessageBox::AcceptRole);
    box.addButton(QMessageBox::Cancel);
    box.setDefaultButton(stop);
    box.exec();
    if (box.clickedButton() != stop)
        return;
    m_client->stopDaemon([this](const QString &message) {
        QMessageBox::warning(this, tr("Stop the Daemon"),
                             tr("The daemon didn't stop: %1").arg(Ui::sentence(message)));
    });
}

void MainWindow::restartDaemon()
{
    if (!m_client->canRestartDaemon())
        return;
    statusBar()->showMessage(tr("Restarting the daemon…"), 5000);
    m_client->restartDaemon([this](const QString &message) {
        statusBar()->clearMessage();
        QMessageBox::warning(this, tr("Restart the Daemon"),
                             tr("The daemon didn't restart: %1").arg(Ui::sentence(message)));
    });
}

void MainWindow::restoreSettings()
{
    // Where the window is stays the same whichever daemon it shows.
    QSettings s;
    if (!restoreGeometry(s.value("mainWindow/geometry").toByteArray()))
        resize(1000, 640);
    restoreState(s.value("mainWindow/state").toByteArray());
    AppSettings::instance()->setCurrentProfile(m_client->profile().id);
    restoreLayout();
}

void MainWindow::saveSettings() const
{
    QSettings s;
    s.setValue("mainWindow/geometry", saveGeometry());
    s.setValue("mainWindow/state", saveState());
    saveLayout();
}

void MainWindow::restoreLayout()
{
    QSettings s;
    const AppSettings *app = AppSettings::instance();
    // Before layouts were per profile, there was one for all (kept as the
    // fallback).
    const int page = s.value(app->layoutKey(u"page"_s), s.value("mainWindow/page", 0)).toInt();
    if (page >= 0 && page < m_tabs->count())
        m_tabs->setCurrentIndex(page);
    for (QTreeView *v : m_tabs->findChildren<QTreeView *>()) {
        const QVariant st = s.value(app->layoutKey(u"columns/"_s + v->objectName()));
        if (!v->objectName().isEmpty() && st.isValid())
            v->header()->restoreState(st.toByteArray());
    }
    for (QSplitter *sp : m_tabs->findChildren<QSplitter *>()) {
        const QVariant st = s.value(app->layoutKey(u"splits/"_s + sp->objectName()));
        if (!sp->objectName().isEmpty() && st.isValid())
            sp->restoreState(st.toByteArray());
    }
}

void MainWindow::saveLayout() const
{
    QSettings s;
    const AppSettings *app = AppSettings::instance();
    s.setValue(app->layoutKey(u"page"_s), m_tabs->currentIndex());
    for (QTreeView *v : m_tabs->findChildren<QTreeView *>()) {
        if (!v->objectName().isEmpty())
            s.setValue(app->layoutKey(u"columns/"_s + v->objectName()), v->header()->saveState());
    }
    for (QSplitter *sp : m_tabs->findChildren<QSplitter *>()) {
        if (!sp->objectName().isEmpty())
            s.setValue(app->layoutKey(u"splits/"_s + sp->objectName()), sp->saveState());
    }
}
