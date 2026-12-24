// SPDX-License-Identifier: GPL-3.0-or-later
#include "views/DesktopNotifications.h"

#ifdef RELVIA_HAVE_DBUS
#include <QDBusArgument>
#include <QDBusConnection>
#include <QDBusMessage>
#include <QDBusMetaType>
#include <QDBusPendingCallWatcher>
#include <QDBusPendingReply>
#include <QDBusServiceWatcher>
#include <QGuiApplication>
#include <QImage>
#include <QPixmap>
#endif

using namespace Qt::StringLiterals;

#ifdef RELVIA_HAVE_DBUS
namespace {

const QString Service = u"org.freedesktop.Notifications"_s;
const QString Path = u"/org/freedesktop/Notifications"_s;
const QString DefaultAction = u"default"_s; // a click on the notification itself
constexpr int TimeoutMs = 10000;

// The "image-data" hint, (iiibiiay).
struct NotificationImage
{
    QImage image; // RGBA8888
};

QDBusArgument &operator<<(QDBusArgument &arg, const NotificationImage &n)
{
    const QImage &i = n.image;
    arg.beginStructure();
    arg << i.width() << i.height() << int(i.bytesPerLine()) << true << 8 << 4
        << QByteArray(reinterpret_cast<const char *>(i.constBits()), i.sizeInBytes());
    arg.endStructure();
    return arg;
}

// Only ever sent, but registering the type needs both.
const QDBusArgument &operator>>(const QDBusArgument &arg, NotificationImage &)
{
    return arg;
}

} // namespace
Q_DECLARE_METATYPE(NotificationImage)
#endif

DesktopNotifications::DesktopNotifications(QObject *parent)
    : QObject(parent)
{
#ifdef RELVIA_HAVE_DBUS
    qDBusRegisterMetaType<NotificationImage>();
    QDBusConnection bus = QDBusConnection::sessionBus();
    if (!bus.isConnected())
        return;
    bus.connect(Service, Path, Service, u"ActivationToken"_s, this,
                SLOT(onActivationToken(uint,QString)));
    bus.connect(Service, Path, Service, u"ActionInvoked"_s, this, SLOT(onActionInvoked(uint,QString)));
    bus.connect(Service, Path, Service, u"NotificationClosed"_s, this, SLOT(onClosed(uint,uint)));
    // A restarted service numbers its notifications from the start again.
    auto *watcher = new QDBusServiceWatcher(Service, bus, QDBusServiceWatcher::WatchForUnregistration, this);
    connect(watcher, &QDBusServiceWatcher::serviceUnregistered, this, [this] { m_shown.clear(); });
#endif
}

void DesktopNotifications::show(const QString &title, const QString &text, const QIcon &icon,
                                Handler clicked, Handler failed)
{
#ifdef RELVIA_HAVE_DBUS
    const QDBusConnection bus = QDBusConnection::sessionBus();
    if (!bus.isConnected()) {
        failed();
        return;
    }
    // Some services read the body as markup, and it has names friends chose.
    // The others would show the escapes. Asked each time, as the service can
    // be replaced while we run.
    const QDBusMessage call = QDBusMessage::createMethodCall(Service, Path, Service, u"GetCapabilities"_s);
    auto *watcher = new QDBusPendingCallWatcher(bus.asyncCall(call), this);
    connect(watcher, &QDBusPendingCallWatcher::finished, this,
            [this, watcher, title, text, icon, clicked = std::move(clicked), failed = std::move(failed)] {
                watcher->deleteLater();
                const QDBusPendingReply<QStringList> reply = *watcher;
                if (reply.isError())
                    failed();
                else
                    send(title, reply.value().contains(u"body-markup"_s) ? text.toHtmlEscaped() : text,
                         icon, clicked, failed);
            });
#else
    Q_UNUSED(title);
    Q_UNUSED(text);
    Q_UNUSED(icon);
    Q_UNUSED(clicked);
    failed();
#endif
}

void DesktopNotifications::send(const QString &title, const QString &body, const QIcon &icon,
                                Handler clicked, Handler failed)
{
#ifdef RELVIA_HAVE_DBUS
    const QString app = QGuiApplication::desktopFileName();
    QVariantMap hints{{u"desktop-entry"_s, app}, {u"urgency"_s, QVariant::fromValue(uchar(1))}};
    // The AppImage's icon isn't in the desktop's icon theme: send the picture.
    QString iconName;
    if (QIcon::hasThemeIcon(app)) {
        iconName = app;
    } else if (const QImage image = icon.pixmap(QSize(64, 64)).toImage(); !image.isNull()) {
        hints.insert(u"image-data"_s, QVariant::fromValue(NotificationImage{
                                          image.convertToFormat(QImage::Format_RGBA8888)}));
    }
    QDBusMessage call = QDBusMessage::createMethodCall(Service, Path, Service, u"Notify"_s);
    call << QGuiApplication::applicationName() << uint(0) << iconName << title << body
         << QStringList{DefaultAction, tr("Open")} << hints << TimeoutMs;
    auto *watcher = new QDBusPendingCallWatcher(QDBusConnection::sessionBus().asyncCall(call), this);
    connect(watcher, &QDBusPendingCallWatcher::finished, this,
            [this, watcher, clicked = std::move(clicked), failed = std::move(failed)] {
                watcher->deleteLater();
                const QDBusPendingReply<uint> reply = *watcher;
                if (reply.isError())
                    failed();
                else
                    m_shown.insert(reply.value(), {clicked, {}});
            });
#else
    Q_UNUSED(title);
    Q_UNUSED(body);
    Q_UNUSED(icon);
    Q_UNUSED(clicked);
    Q_UNUSED(failed);
#endif
}

void DesktopNotifications::onActivationToken(uint id, const QString &token)
{
    if (const auto it = m_shown.find(id); it != m_shown.end())
        it->token = token;
}

void DesktopNotifications::onActionInvoked(uint id, const QString &action)
{
    const auto it = m_shown.constFind(id);
    if (it == m_shown.cend() || action != u"default")
        return;
    const Shown shown = *it; // the handler may run an event loop
    // Where Qt looks for the token when it activates a window. Not left
    // behind: it's good for one use, and programs we start would inherit it.
    if (!shown.token.isEmpty())
        qputenv("XDG_ACTIVATION_TOKEN", shown.token.toUtf8());
    shown.clicked();
    if (!shown.token.isEmpty())
        qunsetenv("XDG_ACTIVATION_TOKEN");
}

void DesktopNotifications::onClosed(uint id, uint)
{
    m_shown.remove(id);
}
