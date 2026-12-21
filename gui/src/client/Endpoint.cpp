// SPDX-License-Identifier: GPL-3.0-or-later
#include "client/Endpoint.h"

#include <QCryptographicHash>
#include <QDir>
#include <QtGlobal>

#ifdef Q_OS_WIN
#include <qt_windows.h>

#include <lm.h>
#else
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

QString serviceLocal()
{
#ifdef Q_OS_WIN
    return u"relvia"_s;
#else
    return {};
#endif
}

bool isServiceLocal(const QString &endpoint)
{
    const QString service = serviceLocal();
    if (service.isEmpty())
        return false;
    QString name = endpoint;
    if (name.startsWith(u"\\\\.\\pipe\\"_s, Qt::CaseInsensitive))
        name = name.mid(9);
    return name.compare(service, Qt::CaseInsensitive) == 0;
}

QString serviceSid(const QString &name)
{
    QByteArray utf16le;
    for (const QChar c : name.toUpper()) {
        utf16le.append(char(c.unicode() & 0xff));
        utf16le.append(char(c.unicode() >> 8));
    }
    const QByteArray sum = QCryptographicHash::hash(utf16le, QCryptographicHash::Sha1);
    QString sid = u"S-1-5-80"_s;
    for (qsizetype i = 0; i + 4 <= sum.size(); i += 4) {
        const auto b = [&](qsizetype j) { return quint32(quint8(sum[i + j])); };
        sid += u'-' + QString::number(b(0) | b(1) << 8 | b(2) << 16 | b(3) << 24);
    }
    return sid;
}

bool serviceInstalled()
{
#ifdef Q_OS_WIN
    // Any user may ask the service manager whether a service exists.
    SC_HANDLE scm = OpenSCManagerW(nullptr, nullptr, SC_MANAGER_CONNECT);
    if (!scm)
        return false;
    SC_HANDLE svc = OpenServiceW(scm, reinterpret_cast<LPCWSTR>(ServiceName), SERVICE_QUERY_STATUS);
    const bool installed = svc != nullptr;
    if (svc)
        CloseServiceHandle(svc);
    CloseServiceHandle(scm);
    return installed;
#else
    return false;
#endif
}

bool inServiceGroup()
{
#ifdef Q_OS_WIN
    const QString user = qEnvironmentVariable("USERDOMAIN") + u'\\' + qEnvironmentVariable("USERNAME");
    LPBYTE buf = nullptr;
    DWORD read = 0, total = 0;
    if (NetUserGetLocalGroups(nullptr, reinterpret_cast<LPCWSTR>(user.utf16()), 0, LG_INCLUDE_INDIRECT,
                              &buf, MAX_PREFERRED_LENGTH, &read, &total)
        != NERR_Success) {
        if (buf)
            NetApiBufferFree(buf);
        return false;
    }
    bool found = false;
    const auto *groups = reinterpret_cast<const LOCALGROUP_USERS_INFO_0 *>(buf);
    for (DWORD i = 0; i < read && !found; ++i)
        found = QString::fromWCharArray(groups[i].lgrui0_name).compare(u"Relvia Users"_s, Qt::CaseInsensitive)
                == 0;
    NetApiBufferFree(buf);
    return found;
#else
    return false;
#endif
}

} // namespace Endpoint
