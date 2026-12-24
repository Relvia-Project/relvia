// SPDX-License-Identifier: GPL-3.0-or-later
#include "views/AppSettings.h"

#include <QCoreApplication>
#include <QDir>
#include <QFile>
#include <QFileInfo>
#include <QSaveFile>
#include <QSettings>
#include <QStandardPaths>
#include <QSystemTrayIcon>

#include <algorithm>

using namespace Qt::StringLiterals;

AppSettings *AppSettings::instance()
{
    static AppSettings *s = new AppSettings;
    return s;
}

bool AppSettings::value(const char *key, bool def) const
{
    return QSettings().value(u"app/"_s + QLatin1StringView(key), def).toBool();
}

void AppSettings::setValue(const char *key, bool on)
{
    QSettings().setValue(u"app/"_s + QLatin1StringView(key), on);
    Q_EMIT changed();
}

bool AppSettings::showTray() const { return value("showTray", true); }
void AppSettings::setShowTray(bool on) { setValue("showTray", on); }
bool AppSettings::closeToTray() const { return value("closeToTray", true); }
void AppSettings::setCloseToTray(bool on) { setValue("closeToTray", on); }
bool AppSettings::notifyDownloads() const { return value("notifyDownloads", true); }
void AppSettings::setNotifyDownloads(bool on) { setValue("notifyDownloads", on); }
bool AppSettings::notifyProblems() const { return value("notifyProblems", true); }
void AppSettings::setNotifyProblems(bool on) { setValue("notifyProblems", on); }
bool AppSettings::notifyRequests() const { return value("notifyRequests", true); }
void AppSettings::setNotifyRequests(bool on) { setValue("notifyRequests", on); }
bool AppSettings::notifyOnline() const { return value("notifyOnline", false); }
void AppSettings::setNotifyOnline(bool on) { setValue("notifyOnline", on); }
int AppSettings::newsLimit() const
{
    return std::clamp(QSettings().value(u"app/newsLimit"_s, 100).toInt(), MinNewsLimit, MaxNewsLimit);
}
void AppSettings::setNewsLimit(int entries)
{
    QSettings().setValue(u"app/newsLimit"_s, entries);
    Q_EMIT changed();
}
bool AppSettings::stopDaemonOnQuit() const { return value("stopDaemonOnQuit", true); }
void AppSettings::setStopDaemonOnQuit(bool on) { setValue("stopDaemonOnQuit", on); }
bool AppSettings::trayHintShown() const { return value("trayHintShown", false); }
void AppSettings::setTrayHintShown() { setValue("trayHintShown", true); }

QString AppSettings::layoutKey(const QString &name) const
{
    QString id = m_profile.isEmpty() ? u"default"_s : m_profile;
    id.replace(u'/', u'_').replace(u'\\', u'_');
    return u"layout/"_s + id + u'/' + name;
}

bool AppSettings::trayAvailable()
{
    return QSystemTrayIcon::isSystemTrayAvailable();
}

namespace Autostart {

namespace {

// The command that starts this GUI. An AppImage runs from a temporary
// mount, so its own path ($APPIMAGE) is used instead.
QString program()
{
    const QString appImage = qEnvironmentVariable("APPIMAGE");
    return !appImage.isEmpty() ? appImage : QCoreApplication::applicationFilePath();
}

#ifdef Q_OS_WIN
const QString RunKey = u"HKEY_CURRENT_USER\\Software\\Microsoft\\Windows\\CurrentVersion\\Run"_s;
const QString RunValue = u"Relvia"_s;
#else
QString desktopFile()
{
    return QStandardPaths::writableLocation(QStandardPaths::GenericConfigLocation)
           + u"/autostart/relvia.desktop"_s;
}

// Quotes an Exec argument as the Desktop Entry spec wants.
QString execQuote(const QString &arg)
{
    QString s = arg;
    s.replace(u'\\', u"\\\\"_s).replace(u'"', u"\\\""_s).replace(u'`', u"\\`"_s).replace(u'$', u"\\$"_s);
    return u'"' + s + u'"';
}
#endif

} // namespace

bool isSupported()
{
#if defined(Q_OS_WIN) || (defined(Q_OS_UNIX) && !defined(Q_OS_MACOS))
    return true;
#else
    return false;
#endif
}

bool isEnabled()
{
#ifdef Q_OS_WIN
    return QSettings(RunKey, QSettings::NativeFormat).contains(RunValue);
#else
    return QFile::exists(desktopFile());
#endif
}

bool setEnabled(bool on, QString *error)
{
#ifdef Q_OS_WIN
    QSettings run(RunKey, QSettings::NativeFormat);
    if (on) {
        run.setValue(RunValue, u"\"%1\" --%2"_s.arg(QDir::toNativeSeparators(program()),
                                                     QLatin1StringView(MinimizedOption)));
    } else {
        run.remove(RunValue);
    }
    run.sync();
    if (run.status() != QSettings::NoError) {
        if (error)
            *error = QCoreApplication::translate("Autostart", "Couldn't change the Windows startup list.");
        return false;
    }
    return true;
#else
    const QString path = desktopFile();
    if (!on) {
        if (QFile::exists(path) && !QFile::remove(path)) {
            if (error)
                *error = QCoreApplication::translate("Autostart", "Couldn't remove %1.").arg(path);
            return false;
        }
        return true;
    }
    QDir().mkpath(QFileInfo(path).absolutePath());
    QSaveFile f(path);
    const QString entry = u"[Desktop Entry]\n"
                          "Type=Application\n"
                          "Name=Relvia\n"
                          "Comment=Friend-to-friend file sharing\n"
                          "Exec=%1 --%2\n"
                          "Icon=relvia\n"
                          "Terminal=false\n"
                          "X-GNOME-Autostart-enabled=true\n"_s.arg(execQuote(program()),
                                                                      QLatin1StringView(MinimizedOption));
    if (!f.open(QIODevice::WriteOnly) || f.write(entry.toUtf8()) < 0 || !f.commit()) {
        if (error)
            *error = QCoreApplication::translate("Autostart", "Couldn't write %1: %2").arg(path, f.errorString());
        return false;
    }
    return true;
#endif
}

} // namespace Autostart
