// SPDX-License-Identifier: GPL-3.0-or-later
#include "client/DaemonClient.h"
#include "views/MainWindow.h"

#include <QApplication>
#include <QCommandLineParser>

using namespace Qt::StringLiterals;

int main(int argc, char *argv[])
{
    QApplication app(argc, argv);
    QApplication::setApplicationName(u"Relvia"_s);
    QApplication::setOrganizationName(u"Relvia"_s);
    QApplication::setApplicationVersion(QStringLiteral(RELVIA_VERSION));
    QApplication::setDesktopFileName(u"relvia"_s);

    QCommandLineParser parser;
    parser.setApplicationDescription(u"Relvia desktop client"_s);
    parser.addHelpOption();
    parser.addVersionOption();
    const QCommandLineOption endpointOpt(
        u"endpoint"_s, u"Connect to the daemon at this local endpoint."_s, u"endpoint"_s);
    const QCommandLineOption daemonOpt(
        u"daemon"_s, u"Path of the relviad binary to start if no daemon is running."_s, u"path"_s);
    const QCommandLineOption noStartOpt(
        u"no-start-daemon"_s, u"Never start a local daemon."_s);
    parser.addOptions({endpointOpt, daemonOpt, noStartOpt});
    parser.process(app);

    DaemonClient client;
    if (parser.isSet(endpointOpt))
        client.setEndpoint(parser.value(endpointOpt));
    if (!parser.isSet(noStartOpt))
        client.setDaemonExecutable(DaemonClient::findDaemonExecutable(parser.value(daemonOpt)));

    MainWindow window(&client);
    window.show();
    client.start();
    return app.exec();
}
