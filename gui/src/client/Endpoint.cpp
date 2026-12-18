// SPDX-License-Identifier: GPL-3.0-or-later
#include "client/Endpoint.h"

#include <QCryptographicHash>
#include <QDir>
#include <QtGlobal>

#ifndef Q_OS_WIN
#include <unistd.h>
#endif

using namespace Qt::StringLiterals;

namespace Endpoint {

QString sanitizeUserTag(const QString &name)
{
    if (name.isEmpty())
        return u"user"_s;

    QString out;
    bool lossy = false;
    for (char32_t c : name.toUcs4()) {
        if (c >= U'A' && c <= U'Z') {
            out.append(QChar(char16_t(c - U'A' + U'a')));
        } else if ((c >= U'a' && c <= U'z') || (c >= U'0' && c <= U'9') || c == U'.' || c == U'_'
                   || c == U'-') {
            out.append(QChar(char16_t(c)));
        } else {
            out.append(u'_');
            lossy = true;
        }
    }
    if (lossy) {
        const QByteArray sum = QCryptographicHash::hash(name.toUtf8(), QCryptographicHash::Sha256);
        out.append(u'-');
        out.append(QString::fromLatin1(sum.left(4).toHex()));
    }
    return out;
}

QString defaultLocal()
{
#ifdef Q_OS_WIN
    // QLocalSocket maps a bare name to \\.\pipe\<name>.
    return u"relvia-"_s + sanitizeUserTag(qEnvironmentVariable("USERNAME"));
#else
    const QString runtime = qEnvironmentVariable("XDG_RUNTIME_DIR");
    if (!runtime.isEmpty() && QDir::isAbsolutePath(runtime))
        return runtime + u"/relvia/daemon.sock"_s;
    return QDir::tempPath() + u"/relvia-%1/daemon.sock"_s.arg(::getuid());
#endif
}

} // namespace Endpoint
