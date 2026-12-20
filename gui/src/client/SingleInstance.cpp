// SPDX-License-Identifier: GPL-3.0-or-later
#include "client/SingleInstance.h"

#include <algorithm>

#include <QCryptographicHash>
#include <QDeadlineTimer>
#include <QDir>
#include <QFileInfo>
#include <QJsonArray>
#include <QJsonDocument>
#include <QLocalServer>
#include <QLocalSocket>
#include <QLockFile>
#include <QStandardPaths>
#include <QThread>
#include <QTimer>

#ifdef Q_OS_WIN
#ifndef NOMINMAX
#define NOMINMAX
#endif
#include <windows.h>
#endif

using namespace Qt::StringLiterals;

namespace {
// A launch's message: its arguments as a JSON array, on one line.
constexpr qint64 MaxMessage = 64 << 10;
constexpr int MessageTimeoutMs = 5000;
} // namespace

SingleInstance::SingleInstance(const QString &name, QObject *parent)
    : QObject(parent)
    , m_name(name)
{
}

SingleInstance::~SingleInstance()
{
    // Stop listening before letting go of the lock: closing removes the
    // socket file, which may by then be the next instance's.
    delete m_server;
}

QString SingleInstance::defaultName()
{
#ifdef Q_OS_WIN
    // Pipe names are machine-wide: make it this user's.
    const QString home = QStandardPaths::writableLocation(QStandardPaths::GenericDataLocation).toLower();
    const QByteArray hash = QCryptographicHash::hash(home.toUtf8(), QCryptographicHash::Sha256).toHex();
    return u"relvia-gui-"_s + QString::fromLatin1(hash.left(16));
#else
    // The runtime folder is the user's own (0700), unlike /tmp, so nobody
    // else can take the name.
    return QStandardPaths::writableLocation(QStandardPaths::RuntimeLocation) + u"/relvia-gui"_s;
#endif
}

QString SingleInstance::lockFileName() const
{
    if (QFileInfo(m_name).isAbsolute())
        return m_name + u".lock"_s;
    return QDir::temp().filePath(m_name + u".lock"_s); // per user on Windows
}

SingleInstance::Role SingleInstance::start(const QStringList &arguments, int timeoutMs)
{
    m_lock = std::make_unique<QLockFile>(lockFileName());
    // Only a lock whose process is gone is stale, however old it is.
    m_lock->setStaleLockTime(0);
    if (m_lock->tryLock(0)) {
        QLocalServer::removeServer(m_name); // left behind by a crash
        m_server = new QLocalServer(this);
        m_server->setSocketOptions(QLocalServer::UserAccessOption);
        connect(m_server, &QLocalServer::newConnection, this, &SingleInstance::onConnection);
        if (!m_server->listen(m_name))
            qWarning("Can't listen for other launches on %s: %s", qPrintable(m_name),
                     qPrintable(m_server->errorString()));
        return Role::Primary;
    }
    if (m_lock->error() != QLockFile::LockFailedError) {
        qWarning("Can't create %s; running anyway", qPrintable(m_lock->fileName()));
        return Role::Failed;
    }
    if (forward(arguments, timeoutMs))
        return Role::Forwarded;
    qWarning("Relvia seems to be running already but doesn't answer; starting anyway");
    return Role::Failed;
}

bool SingleInstance::forward(const QStringList &arguments, int timeoutMs)
{
#ifdef Q_OS_WIN
    // We were just started by the user, so we may bring a window to the
    // front; let the running instance do it with its own.
    AllowSetForegroundWindow(ASFW_ANY);
#endif
    const QByteArray message =
        QJsonDocument(QJsonArray::fromStringList(arguments)).toJson(QJsonDocument::Compact) + '\n';
    const QDeadlineTimer deadline(timeoutMs);
    while (!deadline.hasExpired()) {
        QLocalSocket s;
        s.connectToServer(m_name);
        if (s.waitForConnected(int(std::min<qint64>(500, deadline.remainingTime())))) {
            s.write(message);
            if (!s.waitForBytesWritten(int(deadline.remainingTime())))
                return false;
            while (!s.canReadLine() && s.waitForReadyRead(int(deadline.remainingTime()))) {
            }
            // The running instance leaves closing to us (s does, going out of scope).
            return s.canReadLine() && s.readLine().trimmed() == "ok";
        }
        // It may be starting: holding the lock, not listening yet.
        QThread::msleep(100);
    }
    return false;
}

void SingleInstance::onConnection()
{
    while (QLocalSocket *s = m_server->nextPendingConnection()) {
        connect(s, &QLocalSocket::disconnected, s, &QObject::deleteLater);
        QTimer::singleShot(MessageTimeoutMs, s, &QLocalSocket::abort);
        connect(s, &QLocalSocket::readyRead, this, [this, s] {
            if (!s->canReadLine()) {
                if (s->bytesAvailable() > MaxMessage)
                    s->abort();
                return;
            }
            QStringList args;
            for (const QJsonValue &v : QJsonDocument::fromJson(s->readLine()).array())
                args.append(v.toString());
            // The launch closes once it has read this (or the timer above
            // aborts). Closing here could lose the answer: on Windows,
            // closing the server end of a pipe discards unread data.
            s->write("ok\n");
            Q_EMIT activated(args);
        });
    }
}
