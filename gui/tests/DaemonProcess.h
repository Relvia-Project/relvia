// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

// Runs a real relviad (from $RELVIA_DAEMON) in a temporary home for
// end-to-end tests, with a local client connected to it.

#include "client/DaemonClient.h"

#include <QFileInfo>
#include <QJsonObject>
#include <QTemporaryDir>
#include <QTest>
#include <QUuid>

#include <memory>
#include <optional>

class DaemonProcess
{
public:
    static QString executable()
    {
        const QString exe = qEnvironmentVariable("RELVIA_DAEMON");
        return !exe.isEmpty() && QFileInfo(exe).isExecutable() ? exe : QString();
    }

    // Starts the daemon (extra args appended) and waits until `local` is
    // connected. Returns false on failure.
    bool start(const QStringList &extraArgs = {})
    {
        if (!m_home.isValid())
            return false;
#ifdef Q_OS_WIN
        const QString endpoint = QStringLiteral("relvia-test-") + QUuid::createUuid().toString(QUuid::Id128);
#else
        const QString endpoint = m_home.filePath(QStringLiteral("d.sock"));
#endif
        local = std::make_unique<DaemonClient>();
        local->setProfile(ConnectionProfile::makeLocal(endpoint));
        local->setDaemonExecutable(executable());
        // Loopback peer port: tests must not bind the real one (47530).
        local->setDaemonArguments(QStringList{QStringLiteral("--home"), m_home.path(),
                                              QStringLiteral("--peer-listen"),
                                              QStringLiteral("127.0.0.1:0")}
                                  + extraArgs);
        local->start();
        return QTest::qWaitFor([&] { return local->state() == DaemonClient::State::Connected; }, 20000);
    }

    // Synchronous call on the local connection; returns nullopt on error.
    std::optional<QJsonValue> call(const QString &method, const QJsonValue &params = {})
    {
        std::optional<QJsonValue> result;
        bool done = false;
        local->rpc()->call(
            method, params, nullptr,
            [&](const QJsonValue &v) {
                result = v;
                done = true;
            },
            [&](const RpcError &e) {
                qWarning() << method << "failed:" << e.message;
                done = true;
            });
        (void)QTest::qWaitFor([&] { return done; }, 10000);
        return result;
    }

    ~DaemonProcess()
    {
        if (local && local->state() == DaemonClient::State::Connected) {
            local->setDaemonExecutable({}); // no relaunch
            call(QStringLiteral("daemon.shutdown"));
            (void)QTest::qWaitFor([&] { return local->state() != DaemonClient::State::Connected; }, 5000);
        }
    }

    QString home() const { return m_home.path(); }

    std::unique_ptr<DaemonClient> local;

private:
    QTemporaryDir m_home;
};
