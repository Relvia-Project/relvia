// SPDX-License-Identifier: GPL-3.0-or-later
// The Secret Service client against a fake service on the session bus. Run
// on a bus of its own (dbus-run-session), since it takes the service's
// name; it skips where there is no bus, or a real keyring has the name.

#include "client/SecretStore.h"

#include <QElapsedTimer>
#include <QTest>

#ifdef RELVIA_HAVE_DBUS
#include <QDBusArgument>
#include <QDBusConnection>
#include <QDBusConnectionInterface>
#include <QDBusMessage>
#include <QDBusMetaType>
#include <QDBusObjectPath>
#include <QDBusVariant>
#include <QDBusVirtualObject>
#include <QThread>

#include <atomic>
#endif

using namespace Qt::StringLiterals;

#ifdef RELVIA_HAVE_DBUS
namespace {

const QString Service = u"org.freedesktop.secrets"_s;
const QString PromptPath = u"/org/freedesktop/secrets/prompt/1"_s;
const QString ItemPath = u"/org/freedesktop/secrets/collection/login/1"_s;

// Answers the calls SecretStore makes, on a thread of its own (the
// client's calls block the main one). In Hang mode it never answers.
class FakeService : public QDBusVirtualObject
{
public:
    enum class Mode { Work, Hang };
    std::atomic<Mode> mode = Mode::Work;
    std::atomic<int> prompts = 0; // shown

    QString introspect(const QString &) const override { return {}; }

    bool handleMessage(const QDBusMessage &m, const QDBusConnection &bus) override
    {
        if (m.type() != QDBusMessage::MethodCallMessage)
            return false;
        if (mode == Mode::Hang)
            return true; // no reply, ever
        const QString name = m.member();
        QDBusMessage r = m.createReply();
        const auto paths = [](const QList<QDBusObjectPath> &l) { return QVariant::fromValue(l); };
        if (name == u"OpenSession") {
            r << QVariant::fromValue(QDBusVariant(QString()))
              << QVariant::fromValue(QDBusObjectPath(u"/org/freedesktop/secrets/session/1"_s));
        } else if (name == u"SearchItems") {
            r << paths(m_value.isNull() ? QList<QDBusObjectPath>{} : QList{QDBusObjectPath(ItemPath)})
              << paths({});
        } else if (name == u"Unlock") {
            // Always asks: the prompt is what's being tested.
            r << paths({}) << QVariant::fromValue(QDBusObjectPath(PromptPath));
        } else if (name == u"Prompt") {
            bus.send(r);
            ++prompts;
            QDBusMessage done = QDBusMessage::createSignal(PromptPath, u"org.freedesktop.Secret.Prompt"_s,
                                                           u"Completed"_s);
            done << false << QVariant::fromValue(QDBusVariant(QString()));
            bus.send(done);
            return true;
        } else if (name == u"CreateItem") {
            const QDBusArgument secret = m.arguments().at(1).value<QDBusArgument>();
            QDBusObjectPath session;
            QByteArray params, value;
            QString type;
            secret.beginStructure();
            secret >> session >> params >> value >> type;
            secret.endStructure();
            m_value = value;
            r << QVariant::fromValue(QDBusObjectPath(ItemPath)) << QVariant::fromValue(QDBusObjectPath(u"/"_s));
        } else if (name == u"GetSecret") {
            QDBusArgument secret;
            secret.beginStructure();
            secret << QDBusObjectPath(u"/org/freedesktop/secrets/session/1"_s) << QByteArray() << m_value
                   << u"text/plain"_s;
            secret.endStructure();
            r << QVariant::fromValue(secret);
        } else {
            r = m.createErrorReply(QDBusError::UnknownMethod, name);
        }
        bus.send(r);
        return true;
    }

private:
    QByteArray m_value; // the one secret, if stored
};

} // namespace
#endif

class TestSecretStore : public QObject
{
    Q_OBJECT

#ifdef RELVIA_HAVE_DBUS
    QThread m_thread;
    FakeService *m_fake = nullptr;
#endif

private Q_SLOTS:
    void initTestCase()
    {
#ifndef RELVIA_HAVE_DBUS
        QSKIP("built without D-Bus");
#else
        QDBusConnection client = QDBusConnection::sessionBus();
        if (!client.isConnected())
            QSKIP("no session bus");
        if (client.interface()->isServiceRegistered(Service).value())
            QSKIP("a real Secret Service is running");
        // The fake on a connection of its own, so calls go through the bus.
        QDBusConnection bus = QDBusConnection::connectToBus(QDBusConnection::SessionBus, u"fake"_s);
        m_fake = new FakeService;
        QVERIFY(bus.registerVirtualObject(u"/org/freedesktop/secrets"_s, m_fake,
                                          QDBusConnection::SubPath));
        QVERIFY(bus.registerService(Service));
        m_fake->moveToThread(&m_thread);
        m_thread.start();
#endif
    }

    void cleanupTestCase()
    {
#ifdef RELVIA_HAVE_DBUS
        if (!m_fake)
            return;
        QDBusConnection::disconnectFromBus(u"fake"_s);
        m_thread.quit();
        m_thread.wait();
        delete m_fake;
#endif
    }

    // Writing unlocks the collection, which shows a prompt: the client
    // waits for it to complete.
    void writeAndReadBack()
    {
#ifdef RELVIA_HAVE_DBUS
        m_fake->mode = FakeService::Mode::Work;
        std::unique_ptr<SecretStore> s = SecretStore::system();
        QVERIFY(s);
        QVERIFY(s->write(u"k"_s, u"label"_s, u"token-1"_s));
        QCOMPARE(m_fake->prompts.load(), 1);
        const SecretStore::Secret got = s->read(u"k"_s);
        QVERIFY(got.found());
        QCOMPARE(got.value, u"token-1"_s);
#endif
    }

    // A keyring that doesn't answer costs a few seconds, not D-Bus's 25
    // per call.
    void hungServiceTimesOut()
    {
#ifdef RELVIA_HAVE_DBUS
        m_fake->mode = FakeService::Mode::Hang;
        QElapsedTimer t;
        t.start();
        QVERIFY(!SecretStore::system()); // its session can't be opened
        QVERIFY2(t.elapsed() < 15000, qPrintable(u"took %1 ms"_s.arg(t.elapsed())));
        m_fake->mode = FakeService::Mode::Work;
#endif
    }
};

QTEST_GUILESS_MAIN(TestSecretStore)
#include "tst_secretstore.moc"
