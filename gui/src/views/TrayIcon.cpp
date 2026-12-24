// SPDX-License-Identifier: GPL-3.0-or-later
#include "views/TrayIcon.h"

#include "client/DaemonClient.h"
#include "client/FriendsService.h"
#include "client/TransfersService.h"
#include "models/TransfersModel.h"
#include "views/AppIcon.h"
#include "views/AppSettings.h"
#include "views/DesktopNotifications.h"
#include "views/FileActions.h"
#include "views/UiHelpers.h"

#include <QLocale>
#include <QMenu>

#include <algorithm>

using namespace Qt::StringLiterals;

namespace {
// Friends coming online this soon after connecting to the daemon are the
// daemon (re)connecting to everyone, not news.
constexpr qint64 QuietAfterConnectMs = 30000;

// "one.mkv, two.mkv, three.mkv and 4 more"
template<typename Item>
QString namesOf(const QList<Item> &items)
{
    constexpr qsizetype Named = 3;
    QStringList names;
    for (qsizetype i = 0; i < std::min(items.size(), Named); ++i)
        names.append(items.at(i).name);
    const QString text = names.join(u", "_s);
    const qsizetype more = items.size() - Named;
    if (more <= 0)
        return text;
    return more == 1 ? TrayIcon::tr("%1 and 1 more").arg(text)
                     : TrayIcon::tr("%1 and %2 more").arg(text, QLocale().toString(more));
}
} // namespace

TrayIcon::TrayIcon(DaemonClient *client, FriendsService *friends, TransfersService *transfers,
                   FileActions *files, QObject *parent)
    : QObject(parent)
    , m_client(client)
    , m_friends(friends)
    , m_transfers(transfers)
    , m_files(files)
    , m_notices(new DownloadNotices(transfers, this))
    , m_problems(new DownloadProblems(client, transfers, this))
    , m_notifications(new DesktopNotifications(this))
    , m_tray(new QSystemTrayIcon(this))
    , m_menu(new QMenu)
    , m_icon(AppIcon::icon())
    , m_dimmed(AppIcon::icon(true))
{
    m_menu->addAction(tr("&Open Relvia"), this, &TrayIcon::showWindowRequested);
    m_menu->addSeparator();
    m_pause = m_menu->addAction(tr("&Pause All Downloads"), this, [this] { pauseAll(true); });
    m_resume = m_menu->addAction(tr("&Resume All Downloads"), this, [this] { pauseAll(false); });
    m_menu->addSeparator();
    m_menu->addAction(tr("&Quit Relvia"), this, &TrayIcon::quitRequested);
    connect(m_menu, &QMenu::aboutToShow, this, &TrayIcon::updateMenu);
    m_tray->setContextMenu(m_menu);
    connect(this, &QObject::destroyed, m_menu, &QObject::deleteLater);

#ifndef Q_OS_MACOS
    // On macOS a click opens the menu, and Qt reports that as a click too.
    connect(m_tray, &QSystemTrayIcon::activated, this, [this](QSystemTrayIcon::ActivationReason r) {
        if (r == QSystemTrayIcon::Trigger || r == QSystemTrayIcon::DoubleClick)
            Q_EMIT showWindowRequested();
    });
#endif
    connect(m_tray, &QSystemTrayIcon::messageClicked, this, [this] {
        if (m_trayTarget)
            open(Target(*m_trayTarget));
    });

    connect(m_client, &DaemonClient::stateChanged, this, [this] {
        if (m_client->state() == DaemonClient::State::Connected) {
            m_connectedFor.start();
        } else {
            m_online.clear();
            m_requests.clear();
            m_requestsKnown = false;
            m_suggestions.clear();
            m_suggestionsKnown = false;
        }
        updateState();
    });
    connect(m_transfers, &TransfersService::ratesChanged, this, &TrayIcon::updateState);
    connect(m_notices, &DownloadNotices::finished, this, &TrayIcon::onDownloadsFinished);
    connect(m_problems, &DownloadProblems::stopped, this, &TrayIcon::onDownloadsStopped);
    connect(m_problems, &DownloadProblems::countChanged, this, &TrayIcon::updateState);
    connect(m_friends, &FriendsService::summaryChanged, this, &TrayIcon::updateState);
    connect(m_friends, &FriendsService::friendsReset, this, &TrayIcon::onFriendsReset);
    connect(m_friends, &FriendsService::friendUpdated, this, &TrayIcon::onFriendUpdated);
    connect(m_friends, &FriendsService::requestsChanged, this, &TrayIcon::onRequestsChanged);
    connect(m_friends, &FriendsService::suggestionsChanged, this, &TrayIcon::onSuggestionsChanged);
    connect(AppSettings::instance(), &AppSettings::changed, this, &TrayIcon::updateVisibility);

    if (m_client->state() == DaemonClient::State::Connected)
        m_connectedFor.start();
    updateState();
    updateVisibility();
}

void TrayIcon::updateVisibility()
{
    m_tray->setVisible(AppSettings::trayAvailable() && AppSettings::instance()->showTray());
}

void TrayIcon::updateState()
{
    const bool connected = m_client->state() == DaemonClient::State::Connected;
    m_tray->setIcon(connected ? m_icon : m_dimmed);
    QStringList lines{u"Relvia — "_s + m_client->profile().name};
    if (!connected) {
        lines.append(tr("Not connected"));
    } else {
        QStringList speed;
        if (m_transfers->downloadRate() > 0)
            speed.append(u"↓ "_s + TransferFormat::rate(m_transfers->downloadRate()));
        if (m_transfers->uploadRate() > 0)
            speed.append(u"↑ "_s + TransferFormat::rate(m_transfers->uploadRate()));
        if (!speed.isEmpty())
            lines.append(speed.join(u"  "_s));
        if (m_friends->isLoaded()) {
            const int total = int(m_friends->friends().size());
            lines.append(total == 0 ? tr("No friends yet")
                                    : (total == 1 ? tr("%1 of 1 friend online")
                                                  : tr("%1 of %n friends online", nullptr, total))
                                        .arg(m_friends->onlineCount()));
        }
        if (const int stopped = m_transfers->problemCount(); stopped > 0)
            lines.append(stopped == 1 ? tr("1 download stopped")
                                      : tr("%n downloads stopped", nullptr, stopped));
        if (!m_friends->requests().isEmpty())
            lines.append(m_friends->requests().size() == 1
                             ? tr("1 friend request")
                             : tr("%n friend requests", nullptr, int(m_friends->requests().size())));
    }
    m_tray->setToolTip(lines.join(u'\n'));
}

void TrayIcon::updateMenu()
{
    const bool connected = m_client->state() == DaemonClient::State::Connected;
    m_pause->setEnabled(connected && m_transfers->runningCount() > 0);
    m_resume->setEnabled(connected && m_transfers->pausedCount() > 0);
}

void TrayIcon::pauseAll(bool pause)
{
    QList<qint64> ids;
    for (const Download &d : m_transfers->downloads()) {
        if (pause ? (d.isActive() || d.isQueued()) : d.isPaused())
            ids.append(d.id);
    }
    if (ids.isEmpty())
        return;
    if (pause)
        m_transfers->pause(ids, {}, this, {});
    else
        m_transfers->resume(ids, {}, this, {});
}

void TrayIcon::showMessage(const QString &title, const QString &text)
{
    notify({}, title, text);
}

void TrayIcon::notify(const Target &target, const QString &title, const QString &text)
{
    if (!m_tray->isVisible())
        return;
    m_trayTarget.reset();
    m_notifications->show(
        title, text, m_icon, [this, target] { open(target); },
        [this, target, title, text] {
            if (!m_tray->isVisible() || !QSystemTrayIcon::supportsMessages())
                return;
            m_trayTarget = target;
            m_tray->showMessage(title, text, m_icon);
        });
}

void TrayIcon::onDownloadsFinished(const QList<DownloadNotices::Item> &items)
{
    if (items.isEmpty() || !AppSettings::instance()->notifyDownloads())
        return;
    // Explicit forms until translations (with numerus rules) exist.
    const QLocale loc;
    if (items.size() > 1) {
        // Several at once: their names, and the Transfers page on a click.
        notify({Clicked::Downloads}, tr("%1 downloads finished").arg(loc.toString(items.size())),
               namesOf(items));
        return;
    }
    const DownloadNotices::Item &it = items.first();
    QString text;
    if (it.groupId == 0)
        text = it.name;
    else if (it.failed > 0) // so at least two files
        text = tr("%1: %2 of %3 files downloaded")
                   .arg(it.name, loc.toString(it.files - it.failed), loc.toString(it.files));
    else if (it.files == 1)
        text = tr("%1: 1 file downloaded").arg(it.name);
    else
        text = tr("%1: %2 files downloaded").arg(it.name, loc.toString(it.files));
    if (m_files->isMapped(it.path))
        text += u'\n' + tr("Click to show it in its folder.");
    if (it.groupId == 0)
        notify({Clicked::Download, it.downloadId, it.path}, tr("Download finished"), text);
    else
        notify({Clicked::Group, it.groupId, it.path}, tr("Download finished"), text);
}

void TrayIcon::onDownloadsStopped(const QList<DownloadProblems::Item> &items)
{
    if (items.isEmpty() || !AppSettings::instance()->notifyProblems())
        return;
    const QLocale loc;
    if (items.size() > 1) {
        notify({Clicked::Downloads}, tr("%1 downloads stopped").arg(loc.toString(items.size())),
               namesOf(items));
        return;
    }
    const DownloadProblems::Item &it = items.first();
    const QString error = it.error.isEmpty() ? tr("Something went wrong.") : Ui::sentence(it.error);
    const QString name = it.files > 1 ? tr("%1 (%2 files)").arg(it.name, loc.toString(it.files)) : it.name;
    // No path: a click shows it on the Transfers page.
    notify(it.groupId == 0 ? Target{Clicked::Download, it.downloadId} : Target{Clicked::Group, it.groupId},
           tr("Download stopped"), name + u'\n' + error);
}

void TrayIcon::onFriendsReset()
{
    // A reload: remember who's online without announcing anyone.
    m_online.clear();
    for (const Friend &f : m_friends->friends()) {
        if (f.isOnline())
            m_online.insert(f.id);
    }
    updateState();
}

void TrayIcon::onFriendUpdated(int index)
{
    if (index < 0 || index >= m_friends->friends().size())
        return;
    const Friend &f = m_friends->friends().at(index);
    if (!f.isOnline()) {
        m_online.remove(f.id);
        return;
    }
    if (m_online.contains(f.id))
        return;
    m_online.insert(f.id);
    const bool quiet = !m_connectedFor.isValid() || m_connectedFor.elapsed() < QuietAfterConnectMs;
    if (!quiet && AppSettings::instance()->notifyOnline())
        notify({Clicked::Friend}, tr("%1 is online").arg(f.displayName()), tr("Relvia"));
}

void TrayIcon::onRequestsChanged()
{
    QSet<QString> now;
    QStringList fresh;
    for (const FriendRequest &r : m_friends->requests()) {
        now.insert(r.id);
        if (m_requestsKnown && !m_requests.contains(r.id))
            fresh.append(r.displayName());
    }
    m_requests = now;
    m_requestsKnown = true;
    updateState();
    if (fresh.isEmpty() || !AppSettings::instance()->notifyRequests())
        return;
    notify({Clicked::Request}, tr("Friend request"),
           fresh.size() == 1 ? tr("%1 wants to be your friend.").arg(fresh.first())
                             : tr("%n people want to be your friend.", nullptr, int(fresh.size())));
}

void TrayIcon::onSuggestionsChanged()
{
    QSet<QString> now;
    bool fresh = false;
    for (const Suggestion &s : m_friends->suggestions()) {
        for (const Suggestion::From &from : s.from) {
            const QString key = s.id + u'/' + from.by;
            now.insert(key);
            fresh = fresh || !m_suggestions.contains(key);
        }
    }
    fresh = fresh && m_suggestionsKnown;
    m_suggestions = now;
    m_suggestionsKnown = true;
    if (fresh && AppSettings::instance()->notifyRequests())
        notify({Clicked::Request}, tr("Introduction"), m_friends->suggestionsText());
}

void TrayIcon::open(const Target &target)
{
    switch (target.what) {
    case Clicked::Download:
        if (!target.path.isEmpty() && m_files->isMapped(target.path))
            m_files->showInFolder(target.path, nullptr);
        else
            Q_EMIT showTransfersRequested(target.id);
        break;
    case Clicked::Group:
        // The folder it made, selected in the folder holding it.
        if (!target.path.isEmpty() && m_files->isMapped(target.path))
            m_files->showInFolder(target.path, nullptr);
        else
            Q_EMIT showDownloadGroupRequested(target.id);
        break;
    case Clicked::Downloads:
        Q_EMIT showTransfersRequested(0);
        break;
    case Clicked::Request:
    case Clicked::Friend:
        Q_EMIT showFriendsRequested();
        break;
    case Clicked::Nothing:
        Q_EMIT showWindowRequested();
        break;
    }
}
