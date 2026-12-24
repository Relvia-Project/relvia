// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include <QObject>
#include <QString>

// The GUI's own preferences (not the daemon's): tray, notifications and
// what quitting does. They apply to every connection profile.
class AppSettings : public QObject
{
    Q_OBJECT

public:
    static AppSettings *instance();

    // Show an icon in the notification area (if the desktop has one).
    bool showTray() const;
    void setShowTray(bool on);
    // Closing the window keeps Relvia running in the notification area.
    bool closeToTray() const;
    void setCloseToTray(bool on);
    // Desktop notifications.
    bool notifyDownloads() const;
    void setNotifyDownloads(bool on);
    bool notifyProblems() const;
    void setNotifyProblems(bool on);
    bool notifyRequests() const;
    void setNotifyRequests(bool on);
    bool notifyOnline() const;
    void setNotifyOnline(bool on);
    // The most entries What's New shows on the Search page.
    static constexpr int MinNewsLimit = 10;
    static constexpr int MaxNewsLimit = 1000; // the daemon's
    int newsLimit() const;
    void setNewsLimit(int entries);
    // Quitting also stops a daemon on this computer.
    bool stopDaemonOnQuit() const;
    void setStopDaemonOnQuit(bool on);
    // Whether the "still running in the notification area" hint was shown.
    bool trayHintShown() const;
    void setTrayHintShown();

    // Whether the desktop has a notification area at all.
    static bool trayAvailable();

    // Window layout is kept per connection profile: the settings key for
    // name under the current profile.
    void setCurrentProfile(const QString &id) { m_profile = id; }
    QString layoutKey(const QString &name) const;

Q_SIGNALS:
    void changed();

private:
    AppSettings() = default;
    bool value(const char *key, bool def) const;
    void setValue(const char *key, bool on);

    QString m_profile;
};

// Starting the GUI when the user signs in (the Windows Run key, or an XDG
// autostart entry on Linux). It starts minimized to the notification area.
namespace Autostart {
bool isSupported();
bool isEnabled();
// Returns false with *error set if it couldn't be changed.
bool setEnabled(bool on, QString *error = nullptr);
// The command-line option the autostart entry passes.
inline constexpr const char *MinimizedOption = "minimized";
} // namespace Autostart
