// SPDX-License-Identifier: GPL-3.0-or-later
#include "views/FileActions.h"

#include "client/DaemonClient.h"
#include "client/MappingHealth.h"
#include "client/RunnableFile.h"
#include "views/RemoteFolderDialog.h"

#include <QApplication>
#include <QClipboard>
#include <QDesktopServices>
#include <QDir>
#include <QFileDialog>
#include <QFileInfo>
#include <QMenu>
#include <QMessageBox>
#include <QPointer>
#include <QProcess>
#include <QPushButton>
#include <QUrl>

#ifdef RELVIA_HAVE_DBUS
#include <QDBusConnection>
#include <QDBusMessage>
#include <QDBusPendingCallWatcher>
#include <QDBusPendingReply>
#endif

using namespace Qt::StringLiterals;

FileActions::FileActions(DaemonClient *client, MappingHealth *health, QObject *parent)
    : QObject(parent)
    , m_client(client)
    , m_health(health)
{
}

std::optional<QString> FileActions::localPath(const QString &daemonPath) const
{
    if (daemonPath.isEmpty())
        return std::nullopt;
    return m_client->pathMapper().toLocal(daemonPath);
}

bool FileActions::canSetUpMapping(const QString &daemonPath) const
{
    return !daemonPath.isEmpty() && !m_client->profile().isLocal() && !isMapped(daemonPath);
}

QString FileActions::unmappedReason(const QString &daemonPath) const
{
    return tr("No path mapping covers %1").arg(daemonPath);
}

void FileActions::withLocalPath(const QString &daemonPath, QWidget *parent, const QString &action,
                                std::function<void(const QString &)> fn)
{
    const std::optional<QString> local = localPath(daemonPath);
    if (!local)
        return;
    QPointer<QWidget> p(parent);
    const QString path = *local;
    auto go = [this, p, path, daemonPath, action, fn](const MappingHealth::Result &r) {
        QWidget *w = p ? p.data() : nullptr;
        if (r.failed()) {
            QMessageBox box(QMessageBox::Warning, action,
                            tr("The path mapping for %1 doesn't seem to work.").arg(daemonPath), {}, w);
            box.setInformativeText(r.detail);
            QPushButton *anyway = box.addButton(tr("%1 Anyway").arg(action), QMessageBox::AcceptRole);
            QPushButton *fix = box.addButton(tr("Edit Path Mappings…"), QMessageBox::ActionRole);
            box.addButton(QMessageBox::Cancel);
            box.exec();
            if (box.clickedButton() == fix) {
                Q_EMIT pathMappingRequested(daemonPath);
                return;
            }
            if (box.clickedButton() != anyway)
                return;
        }
        if (!QFileInfo::exists(path)) {
            QMessageBox::warning(w, action,
                                 tr("Couldn't find %1 on this computer. Is the drive or share "
                                    "available?").arg(QDir::toNativeSeparators(path)));
            return;
        }
        fn(path);
    };
    m_health->ensure(daemonPath, this, go);
}

void FileActions::open(const QString &daemonPath, QWidget *parent)
{
    withLocalPath(daemonPath, parent, tr("Open"), [parent = QPointer<QWidget>(parent)](const QString &local) {
        // Downloads come from friends and carry no protection of their own
        // here: ask before running a program, script or installer.
        if (RunnableFile::isRunnable(local)) {
            QMessageBox box(QMessageBox::Warning, tr("Open"),
                            tr("%1 can run programs on your computer.").arg(QFileInfo(local).fileName()),
                            QMessageBox::NoButton, parent);
            box.setInformativeText(tr("Only open it if you trust where it came from."));
            QPushButton *open = box.addButton(tr("&Open"), QMessageBox::AcceptRole);
            QPushButton *show = box.addButton(tr("&Show in Folder"), QMessageBox::ActionRole);
            QPushButton *cancel = box.addButton(QMessageBox::Cancel);
            box.setDefaultButton(cancel);
            box.setEscapeButton(cancel);
            box.exec();
            if (box.clickedButton() == show) {
                revealLocal(local);
                return;
            }
            if (box.clickedButton() != open)
                return;
        }
        if (!QDesktopServices::openUrl(QUrl::fromLocalFile(local))) {
            QMessageBox::warning(parent, tr("Open"),
                                 tr("Couldn't open %1.").arg(QDir::toNativeSeparators(local)));
        }
    });
}

void FileActions::showInFolder(const QString &daemonPath, QWidget *parent)
{
    withLocalPath(daemonPath, parent, tr("Show in Folder"),
                  [](const QString &local) { revealLocal(local); });
}

void FileActions::copyDaemonPath(const QString &daemonPath)
{
    QApplication::clipboard()->setText(daemonPath);
    Q_EMIT message(tr("Copied %1").arg(daemonPath));
}

void FileActions::revealLocal(const QString &localPath)
{
    const QString native = QDir::toNativeSeparators(localPath);
    const QString parentDir = QFileInfo(localPath).absolutePath();
#if defined(Q_OS_WIN)
    QProcess p;
    p.setProgram(u"explorer.exe"_s);
    // Explorer parses its own command line: /select,"path".
    p.setNativeArguments(u"/select,\"%1\""_s.arg(native));
    if (!p.startDetached())
        QDesktopServices::openUrl(QUrl::fromLocalFile(parentDir));
#elif defined(Q_OS_MACOS)
    if (!QProcess::startDetached(u"open"_s, {u"-R"_s, native}))
        QDesktopServices::openUrl(QUrl::fromLocalFile(parentDir));
#elif defined(RELVIA_HAVE_DBUS)
    QDBusMessage call = QDBusMessage::createMethodCall(
        u"org.freedesktop.FileManager1"_s, u"/org/freedesktop/FileManager1"_s,
        u"org.freedesktop.FileManager1"_s, u"ShowItems"_s);
    call << QStringList{QUrl::fromLocalFile(localPath).toString()} << QString();
    auto *watcher = new QDBusPendingCallWatcher(QDBusConnection::sessionBus().asyncCall(call, 3000));
    QObject::connect(watcher, &QDBusPendingCallWatcher::finished, watcher,
                     [watcher, parentDir] {
                         // No file manager implements the interface: open
                         // the folder instead.
                         if (watcher->isError())
                             QDesktopServices::openUrl(QUrl::fromLocalFile(parentDir));
                         watcher->deleteLater();
                     });
#else
    Q_UNUSED(native);
    QDesktopServices::openUrl(QUrl::fromLocalFile(parentDir));
#endif
}

QString FileActions::chooseDaemonFolder(DaemonClient *client, QWidget *parent, QWidget *anchor,
                                        const QString &title, const QString &start)
{
    if (client->profile().isLocal()) {
        return QDir::toNativeSeparators(QFileDialog::getExistingDirectory(parent, title, start));
    }
    // Remote daemon: browse its folders, or pick a mapped folder here.
    QMenu menu(parent);
    QAction *onDaemon = menu.addAction(tr("On %1…").arg(client->profile().name));
    QAction *onLocal = menu.addAction(tr("On This Computer (Mapped Folders)…"));
    onLocal->setEnabled(!client->profile().mappings.isEmpty());
    if (!onLocal->isEnabled())
        onLocal->setToolTip(tr("Set up path mappings first (File → Path Mappings…)"));
    menu.setToolTipsVisible(true);
    const QPoint at = anchor ? anchor->mapToGlobal(QPoint(0, anchor->height())) : QCursor::pos();
    QAction *chosen = menu.exec(at);
    if (chosen == onLocal) {
        QString localStart;
        if (const auto local = client->pathMapper().toLocal(start))
            localStart = *local;
        else
            localStart = client->profile().mappings.first().localPath;
        const QString picked =
            QDir::toNativeSeparators(QFileDialog::getExistingDirectory(parent, title, localStart));
        if (picked.isEmpty())
            return {};
        if (const auto daemon = client->pathMapper().toDaemon(picked))
            return *daemon;
        const auto answer = QMessageBox::question(
            parent, title,
            tr("%1 isn't under any path mapping, so the daemon can't see it. Browse the daemon's "
               "folders instead?").arg(picked),
            QMessageBox::Yes | QMessageBox::Cancel, QMessageBox::Yes);
        if (answer != QMessageBox::Yes)
            return {};
        chosen = onDaemon;
    }
    if (chosen == onDaemon)
        return RemoteFolderDialog::getFolder(client, parent, title, start);
    return {};
}
