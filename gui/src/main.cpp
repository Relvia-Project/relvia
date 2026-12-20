// SPDX-License-Identifier: GPL-3.0-or-later
#include "client/ConnectionProfile.h"
#include "client/DaemonClient.h"
#include "client/SingleInstance.h"
#include "views/AppSettings.h"
#include "views/AppStyle.h"
#include "views/MainWindow.h"
#include "views/PairDialog.h"
#include "views/WelcomeDialog.h"

#include <QApplication>
#include <QCommandLineParser>
#include <QPointer>

using namespace Qt::StringLiterals;

namespace {

ConnectionProfile makeThisComputer()
{
    ConnectionProfile p = ConnectionProfile::makeLocal();
    p.name = QApplication::translate("main", "This Computer");
    return p;
}

// Makes sure the store has at least one profile, asking the user on first
// run. Returns false if the user quit instead.
bool ensureProfile(ProfileStore &store, bool localDaemonAvailable)
{
    if (!store.isEmpty())
        return true;

    // With the daemon installed here, the obvious first connection is the
    // local one. Only once: if the user removes it, respect that.
    if (localDaemonAvailable && !store.localOffered()) {
        store.upsert(makeThisComputer());
        store.setLocalOffered(true);
        store.save();
        return true;
    }

    for (;;) {
        WelcomeDialog welcome(localDaemonAvailable);
        if (welcome.exec() != QDialog::Accepted)
            return false;
        if (welcome.choice() == WelcomeDialog::Choice::ThisComputer) {
            store.upsert(makeThisComputer());
            store.setLocalOffered(true);
            store.save();
            return true;
        }
        PairDialog pair;
        if (pair.exec() == QDialog::Accepted) {
            store.upsert(pair.profile());
            store.save();
            return true;
        }
        // Cancelled pairing: back to the welcome dialog.
    }
}

} // namespace

int main(int argc, char *argv[])
{
    QApplication app(argc, argv);
    QApplication::setApplicationName(u"Relvia"_s);
    QApplication::setOrganizationName(u"Relvia"_s);
    QApplication::setApplicationVersion(QStringLiteral(RELVIA_VERSION));
    QApplication::setDesktopFileName(u"relvia"_s);
    AppStyle::install();

    QCommandLineParser parser;
    parser.setApplicationDescription(u"Relvia desktop client"_s);
    parser.addHelpOption();
    parser.addVersionOption();
    const QCommandLineOption endpointOpt(
        u"endpoint"_s,
        u"Connect to the local daemon at this endpoint instead of a saved connection."_s,
        u"endpoint"_s);
    const QCommandLineOption daemonOpt(
        u"daemon"_s, u"Path of the relviad binary to start if no daemon is running."_s, u"path"_s);
    const QCommandLineOption noStartOpt(
        u"no-start-daemon"_s, u"Never start a local daemon."_s);
    const QCommandLineOption minimizedOpt(
        QString::fromLatin1(Autostart::MinimizedOption),
        u"Start in the notification area (or minimized) instead of opening the window."_s);
    parser.addOptions({endpointOpt, daemonOpt, noStartOpt, minimizedOpt});
    parser.process(app);

    // One GUI per user: a second launch hands its arguments to the running
    // one and leaves. A run with --endpoint (tests, scripts) is its own.
    SingleInstance instance(SingleInstance::defaultName());
    QPointer<MainWindow> mainWindow;
    if (!parser.isSet(endpointOpt)) {
        if (instance.start(app.arguments().mid(1)) == SingleInstance::Role::Forwarded)
            return 0;
        QObject::connect(&instance, &SingleInstance::activated, &app, [&](const QStringList &args) {
            QCommandLineParser launch;
            launch.addOptions({endpointOpt, daemonOpt, noStartOpt, minimizedOpt});
            launch.parse(QStringList{QApplication::applicationFilePath()} + args);
            if (launch.isSet(minimizedOpt))
                return; // autostart while we're running: nothing to show
            if (mainWindow)
                mainWindow->bringToFront();
            // A dialog in the way (first-run setup, a question) comes first.
            if (QWidget *modal = QApplication::activeModalWidget()) {
                if (modal->isMinimized())
                    modal->showNormal();
                modal->raise();
                modal->activateWindow();
            }
        });
    }

    DaemonClient client;
    if (!parser.isSet(noStartOpt))
        client.setDaemonExecutable(DaemonClient::findDaemonExecutable(parser.value(daemonOpt)));
    const bool localAvailable = !client.daemonExecutable().isEmpty();

    ProfileStore store;
    store.load();

    ConnectionProfile startup;
    if (parser.isSet(endpointOpt)) {
        // Transient: not saved, but the saved ones stay available in the menu.
        startup = ConnectionProfile::makeLocal(parser.value(endpointOpt));
        startup.id = u"cmdline"_s;
        startup.name = parser.value(endpointOpt);
    } else {
        if (!ensureProfile(store, localAvailable))
            return 0;
        startup = *store.startupProfile();
        store.setLastUsedId(startup.id);
        store.save();
    }

    client.setProfile(startup);
    MainWindow window(&client, &store);
    mainWindow = &window;
    window.showAtStartup(parser.isSet(minimizedOpt));
    client.start();
    return app.exec();
}
