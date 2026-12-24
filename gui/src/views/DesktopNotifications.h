// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include <QHash>
#include <QIcon>
#include <QObject>
#include <QString>

#include <functional>

// Desktop notifications over D-Bus (org.freedesktop.Notifications), for
// Linux. QSystemTrayIcon's can't be clicked there: a click is only reported
// for a notification with a "default" action, which Qt and KDE's platform
// plugin leave out. Each notification has its own click handler, so an older
// one still opens what it was about.
class DesktopNotifications : public QObject
{
    Q_OBJECT

public:
    using Handler = std::function<void()>;

    explicit DesktopNotifications(QObject *parent = nullptr);

    // Both texts are plain, not markup. Calls failed if the notification
    // can't be shown this way (no D-Bus, no notification service), possibly
    // before returning. While clicked runs, a window it shows or activates
    // may take the focus on Wayland.
    void show(const QString &title, const QString &text, const QIcon &icon, Handler clicked,
              Handler failed);

private Q_SLOTS:
    void onActivationToken(uint id, const QString &token);
    void onActionInvoked(uint id, const QString &action);
    void onClosed(uint id, uint reason);

private:
    void send(const QString &title, const QString &body, const QIcon &icon, Handler clicked,
              Handler failed);

    struct Shown
    {
        Handler clicked;
        QString token; // lets us take the focus; comes just before the click
    };
    QHash<uint, Shown> m_shown; // ours only: every program gets the signals
};
