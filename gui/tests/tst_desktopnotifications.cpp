// SPDX-License-Identifier: GPL-3.0-or-later
// Notifications against a fake notification service on the session bus. Run
// on a bus of its own (dbus-run-session), since it takes the service's
// name; it skips where there is no bus, or a real service has the name.

#include "views/DesktopNotifications.h"

#include <QGuiApplication>
#include <QPixmap>
#include <QTest>

#ifdef RELVIA_HAVE_DBUS
#include <QDBusArgument>
#include <QDBusConnection>
#include <QDBusConnectionInterface>
#include <QDBusMessage>
#include <QDBusVirtualObject>
#endif

using namespace Qt::StringLiterals;

#ifdef RELVIA_HAVE_DBUS
namespace {

const QString Service = u"org.freedesktop.Notifications"_s;
const QString Path = u"/org/freedesktop/Notifications"_s;

class FakeService : public QDBusVirtualObject
{
public:
    QList<QVariantList> shown; // the arguments of each Notify; its id is the count
    QStringList capabilities;

    QString introspect(const QString &) const override { return {}; }

    bool handleMessage(const QDBusMessage &m, const QDBusConnection &bus) override
    {
        if (m.member() == u"GetCapabilities") {
            bus.send(m.createReply(capabilities));
            return true;
        }
        if (m.member() != u"Notify")
            return false;
        shown.append(m.arguments());
        bus.send(m.createReply(uint(shown.size())));
        return true;
    }

    // As Plasma does it: nothing happens without a default action.
    void click(uint id, const QString &token = {})
    {
        if (!shown.at(id - 1).at(5).toStringList().contains(u"default"_s))
            return;
        if (!token.isEmpty())
            emitSignal(u"ActivationToken"_s, {id, token});
        emitSignal(u"ActionInvoked"_s, {id, u"default"_s});
    }

    void emitSignal(const QString &name, const QVariantList &args)
    {
        QDBusMessage s = QDBusMessage::createSignal(Path, Service, name);
        s.setArguments(args);
        QDBusConnection(u"fake"_s).send(s);
    }
};

} // namespace
#endif

class TestDesktopNotifications : public QObject
{
    Q_OBJECT

#ifdef RELVIA_HAVE_DBUS
    FakeService m_fake;
#endif

private Q_SLOTS:
    void initTestCase()
    {
#ifndef RELVIA_HAVE_DBUS
        QSKIP("built without D-Bus");
#else
        QGuiApplication::setDesktopFileName(u"relvia"_s);
        QDBusConnection client = QDBusConnection::sessionBus();
        if (!client.isConnected())
            QSKIP("no session bus");
        if (client.interface()->isServiceRegistered(Service).value())
            QSKIP("a real notification service is running");
        // The fake on a connection of its own, so calls go through the bus.
        QDBusConnection bus = QDBusConnection::connectToBus(QDBusConnection::SessionBus, u"fake"_s);
        QVERIFY(bus.registerVirtualObject(Path, &m_fake));
#endif
    }

    void cleanupTestCase()
    {
#ifdef RELVIA_HAVE_DBUS
        QDBusConnection::disconnectFromBus(u"fake"_s);
#endif
    }

    void init()
    {
#ifdef RELVIA_HAVE_DBUS
        m_fake.shown.clear();
        m_fake.capabilities = {u"actions"_s, u"body"_s};
        QVERIFY(QDBusConnection(u"fake"_s).registerService(Service));
#endif
    }

    void cleanup()
    {
#ifdef RELVIA_HAVE_DBUS
        QDBusConnection(u"fake"_s).unregisterService(Service);
#endif
    }

    // Each notification opens what it was about, also when a newer one came
    // since, and others' notifications open nothing.
    void clicks()
    {
#ifdef RELVIA_HAVE_DBUS
        DesktopNotifications n;
        QStringList log;
        const auto add = [&log](const QString &what) { return [&log, what] { log.append(what); }; };
        QPixmap red(64, 64);
        red.fill(Qt::red);
        n.show(u"Friend request"_s, u"Bob"_s, red, add(u"request"_s), add(u"failed"_s));
        n.show(u"Download finished"_s, u"file"_s, red, add(u"download"_s), add(u"failed"_s));
        QTRY_COMPARE(m_fake.shown.size(), 2);

        const QVariantList args = m_fake.shown.first();
        QCOMPARE(args.at(3).toString(), u"Friend request"_s);
        QCOMPARE(args.at(4).toString(), u"Bob"_s);
        const QVariantMap hints = qdbus_cast<QVariantMap>(args.at(6));
        QCOMPARE(hints.value(u"desktop-entry"_s).toString(), u"relvia"_s);
        if (args.at(2).toString().isEmpty())
            QCOMPARE(hints.value(u"image-data"_s).value<QDBusArgument>().currentSignature(),
                     u"(iiibiiay)"_s);

        m_fake.emitSignal(u"ActionInvoked"_s, {uint(99), u"default"_s});
        m_fake.click(1);
        QTRY_COMPARE(log, QStringList{u"request"_s});
        m_fake.click(2);
        QTRY_COMPARE(log, (QStringList{u"request"_s, u"download"_s}));
#endif
    }

    // The token is there for the window the click opens, and gone after.
    void activationToken()
    {
#ifdef RELVIA_HAVE_DBUS
        DesktopNotifications n;
        QString token;
        n.show(u"t"_s, u"b"_s, {}, [&] { token = qEnvironmentVariable("XDG_ACTIVATION_TOKEN"); }, [] {});
        QTRY_COMPARE(m_fake.shown.size(), 1);
        m_fake.click(1, u"token-1"_s);
        QTRY_COMPARE(token, u"token-1"_s);
        QVERIFY(!qEnvironmentVariableIsSet("XDG_ACTIVATION_TOKEN"));
#endif
    }

    // A name can't add formatting or links, and shows as it is.
    void markup()
    {
#ifdef RELVIA_HAVE_DBUS
        DesktopNotifications n;
        const QString name = u"<b>Tom</b> & Jerry"_s;
        n.show(name, name, {}, [] {}, [] {});
        QTRY_COMPARE(m_fake.shown.size(), 1);
        QCOMPARE(m_fake.shown.at(0).at(4).toString(), name); // no markup here
        m_fake.capabilities.append(u"body-markup"_s);
        n.show(name, name, {}, [] {}, [] {});
        QTRY_COMPARE(m_fake.shown.size(), 2);
        QCOMPARE(m_fake.shown.at(1).at(3).toString(), name); // titles never have any
        QCOMPARE(m_fake.shown.at(1).at(4).toString(), u"&lt;b&gt;Tom&lt;/b&gt; &amp; Jerry"_s);
#endif
    }

    // Without a service the caller is told, to show it another way.
    void noService()
    {
#ifdef RELVIA_HAVE_DBUS
        QVERIFY(QDBusConnection(u"fake"_s).unregisterService(Service));
        DesktopNotifications n;
        bool failed = false;
        n.show(u"t"_s, u"b"_s, {}, [] {}, [&] { failed = true; });
        QTRY_VERIFY(failed);
#endif
    }
};

QTEST_MAIN(TestDesktopNotifications)
#include "tst_desktopnotifications.moc"
