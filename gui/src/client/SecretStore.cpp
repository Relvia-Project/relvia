// SPDX-License-Identifier: GPL-3.0-or-later
#include "client/SecretStore.h"

#ifdef Q_OS_WIN
#include <windows.h>
#include <wincred.h>
#endif

#ifdef RELVIA_HAVE_DBUS
#include <QDBusArgument>
#include <QDBusConnection>
#include <QDBusConnectionInterface>
#include <QDBusMessage>
#include <QDBusMetaType>
#include <QDBusObjectPath>
#include <QDBusReply>
#include <QDBusVariant>
#include <QEventLoop>
#include <QTimer>

#include <optional>
#endif

using namespace Qt::StringLiterals;

namespace {

// Every secret is filed under this prefix (Windows target names) or
// application attribute (Secret Service).
const QString Prefix = u"Relvia/"_s;

#ifdef Q_OS_WIN

class WindowsCredentials : public SecretStore
{
public:
    QString name() const override { return u"Windows Credential Manager"_s; }

    Secret read(const QString &key) override
    {
        const std::wstring target = (Prefix + key).toStdWString();
        PCREDENTIALW cred = nullptr;
        if (!CredReadW(target.c_str(), CRED_TYPE_GENERIC, 0, &cred)) {
            // Anything but "no such credential" (no logon session, say)
            // says nothing about whether it's there.
            return {GetLastError() == ERROR_NOT_FOUND ? Secret::Status::NotFound
                                                      : Secret::Status::Unavailable,
                    {}};
        }
        const QString value = QString::fromUtf8(reinterpret_cast<const char *>(cred->CredentialBlob),
                                                qsizetype(cred->CredentialBlobSize));
        CredFree(cred);
        return {Secret::Status::Found, value};
    }

    bool write(const QString &key, const QString &label, const QString &value) override
    {
        std::wstring target = (Prefix + key).toStdWString();
        std::wstring comment = label.toStdWString();
        std::wstring user = L"Relvia";
        QByteArray blob = value.toUtf8();
        CREDENTIALW cred{};
        cred.Type = CRED_TYPE_GENERIC;
        cred.TargetName = target.data();
        cred.Comment = comment.data();
        cred.UserName = user.data();
        cred.CredentialBlobSize = DWORD(blob.size());
        cred.CredentialBlob = reinterpret_cast<LPBYTE>(blob.data());
        // This computer only: tokens are for this GUI install, not roaming.
        cred.Persist = CRED_PERSIST_LOCAL_MACHINE;
        return CredWriteW(&cred, 0);
    }

    void remove(const QString &key) override
    {
        const std::wstring target = (Prefix + key).toStdWString();
        CredDeleteW(target.c_str(), CRED_TYPE_GENERIC, 0);
    }
};

#endif // Q_OS_WIN

#ifdef RELVIA_HAVE_DBUS

// The Secret Service's Secret struct: (session, parameters, value,
// content type).
struct DBusSecret
{
    QDBusObjectPath session;
    QByteArray parameters;
    QByteArray value;
    QString contentType;
};

} // namespace

Q_DECLARE_METATYPE(DBusSecret)

namespace {

QDBusArgument &operator<<(QDBusArgument &a, const DBusSecret &s)
{
    a.beginStructure();
    a << s.session << s.parameters << s.value << s.contentType;
    a.endStructure();
    return a;
}

const QDBusArgument &operator>>(const QDBusArgument &a, DBusSecret &s)
{
    a.beginStructure();
    a >> s.session >> s.parameters >> s.value >> s.contentType;
    a.endStructure();
    return a;
}

using StringMap = QMap<QString, QString>;

const QString Service = u"org.freedesktop.secrets"_s;
const QString ServicePath = u"/org/freedesktop/secrets"_s;
const QString ServiceIface = u"org.freedesktop.Secret.Service"_s;
const QString ItemIface = u"org.freedesktop.Secret.Item"_s;
const QString PromptIface = u"org.freedesktop.Secret.Prompt"_s;
const QString DefaultCollection = u"/org/freedesktop/secrets/aliases/default"_s;

// How long a call may take (D-Bus's default is 25 s). The service answers
// at once or not at all; the user's part, a prompt, is waited for apart.
constexpr int CallTimeout = 5000;

// Receives a prompt's Completed signal (needs a QObject with a slot).
class PromptWatcher : public QObject
{
    Q_OBJECT
public:
    PromptWatcher(QEventLoop *loop, bool *dismissed)
        : m_loop(loop)
        , m_dismissed(dismissed)
    {
    }
public Q_SLOTS:
    void completed(bool dismissed, const QDBusVariant &)
    {
        *m_dismissed = dismissed;
        m_loop->quit();
    }

private:
    QEventLoop *m_loop;
    bool *m_dismissed;
};

// Talks to the Secret Service with the "plain" algorithm: secrets cross
// the session bus unencrypted, which only this user's processes can read.
class SecretService : public SecretStore
{
public:
    static std::unique_ptr<SecretService> open()
    {
        QDBusConnection bus = QDBusConnection::sessionBus();
        if (!bus.isConnected() || !bus.interface())
            return nullptr;
        // Activatable but not running counts too (gnome-keyring is often
        // started on demand).
        const QDBusReply<QStringList> act = bus.interface()->activatableServiceNames();
        if (!bus.interface()->isServiceRegistered(Service).value()
            && !(act.isValid() && act.value().contains(Service)))
            return nullptr;
        qDBusRegisterMetaType<DBusSecret>();
        qDBusRegisterMetaType<StringMap>();
        auto s = std::unique_ptr<SecretService>(new SecretService(bus));
        if (!s->openSession())
            return nullptr;
        return s;
    }

    QString name() const override { return u"Secret Service"_s; }

    Secret read(const QString &key) override
    {
        const std::optional<QList<QDBusObjectPath>> items = find(key);
        if (!items)
            return {Secret::Status::Unavailable, {}};
        if (items->isEmpty())
            return {Secret::Status::NotFound, {}};
        QDBusMessage reply = call(items->first().path(), ItemIface, u"GetSecret"_s, QVariant::fromValue(m_session));
        if (reply.type() != QDBusMessage::ReplyMessage || reply.arguments().isEmpty())
            return {Secret::Status::Unavailable, {}};
        DBusSecret secret;
        reply.arguments().first().value<QDBusArgument>() >> secret;
        return {Secret::Status::Found, QString::fromUtf8(secret.value)};
    }

    bool write(const QString &key, const QString &label, const QString &value) override
    {
        QVariantMap props;
        props.insert(u"org.freedesktop.Secret.Item.Label"_s, label);
        props.insert(u"org.freedesktop.Secret.Item.Attributes"_s, QVariant::fromValue(attributes(key)));
        const DBusSecret secret{m_session, {}, value.toUtf8(), u"text/plain"_s};
        if (!unlock({QDBusObjectPath(DefaultCollection)}))
            return false;
        QDBusMessage reply = call(DefaultCollection, u"org.freedesktop.Secret.Collection"_s, u"CreateItem"_s, props,
                                  QVariant::fromValue(secret), true);
        if (reply.type() != QDBusMessage::ReplyMessage || reply.arguments().size() < 2)
            return false;
        return runPrompt(reply.arguments().at(1).value<QDBusObjectPath>());
    }

    void remove(const QString &key) override
    {
        for (const QDBusObjectPath &p : find(key).value_or(QList<QDBusObjectPath>{})) {
            QDBusMessage reply = call(p.path(), ItemIface, u"Delete"_s);
            if (reply.type() == QDBusMessage::ReplyMessage && !reply.arguments().isEmpty())
                runPrompt(reply.arguments().first().value<QDBusObjectPath>());
        }
    }

private:
    explicit SecretService(const QDBusConnection &bus)
        : m_bus(bus)
    {
    }

    // A method call that gives up after CallTimeout. (Not QDBusInterface,
    // whose constructor introspects the object with the default timeout.)
    template<typename... Args>
    QDBusMessage call(const QString &path, const QString &iface, const QString &method, Args &&...args)
    {
        QDBusMessage msg = QDBusMessage::createMethodCall(Service, path, iface, method);
        msg.setArguments({QVariant(std::forward<Args>(args))...});
        return m_bus.call(msg, QDBus::Block, CallTimeout);
    }

    static StringMap attributes(const QString &key)
    {
        return {{u"application"_s, u"relvia"_s}, {u"key"_s, key}};
    }

    bool openSession()
    {
        QDBusMessage reply = call(ServicePath, ServiceIface, u"OpenSession"_s, u"plain"_s,
                                  QVariant::fromValue(QDBusVariant(QString())));
        if (reply.type() != QDBusMessage::ReplyMessage || reply.arguments().size() < 2)
            return false;
        m_session = reply.arguments().at(1).value<QDBusObjectPath>();
        return !m_session.path().isEmpty();
    }

    // Items for key, unlocking locked ones first. nullopt if the service
    // didn't answer, or the only items are locked and stay so (the user
    // dismissed the prompt).
    std::optional<QList<QDBusObjectPath>> find(const QString &key)
    {
        QDBusMessage reply = call(ServicePath, ServiceIface, u"SearchItems"_s, QVariant::fromValue(attributes(key)));
        if (reply.type() != QDBusMessage::ReplyMessage || reply.arguments().size() < 2)
            return std::nullopt;
        QList<QDBusObjectPath> open, locked;
        reply.arguments().at(0).value<QDBusArgument>() >> open;
        reply.arguments().at(1).value<QDBusArgument>() >> locked;
        if (!locked.isEmpty()) {
            if (unlock(locked))
                open += locked;
            else if (open.isEmpty())
                return std::nullopt;
        }
        return open;
    }

    bool unlock(const QList<QDBusObjectPath> &objects)
    {
        QDBusMessage reply = call(ServicePath, ServiceIface, u"Unlock"_s, QVariant::fromValue(objects));
        if (reply.type() != QDBusMessage::ReplyMessage || reply.arguments().size() < 2)
            return false;
        return runPrompt(reply.arguments().at(1).value<QDBusObjectPath>());
    }

    // Shows a prompt the service asked for and waits for the user (at most
    // two minutes). "/" means none was needed. The wait handles no input:
    // the window still repaints, but a click can't start something else
    // while the caller is in the middle of reading or saving.
    bool runPrompt(const QDBusObjectPath &prompt)
    {
        if (prompt.path().isEmpty() || prompt.path() == u"/"_s)
            return true;
        QEventLoop loop;
        bool dismissed = true;
        PromptWatcher watcher(&loop, &dismissed);
        if (!m_bus.connect(Service, prompt.path(), PromptIface, u"Completed"_s, &watcher,
                           SLOT(completed(bool, QDBusVariant))))
            return false;
        const QDBusMessage shown = call(prompt.path(), PromptIface, u"Prompt"_s, QString());
        if (shown.type() == QDBusMessage::ReplyMessage) {
            QTimer::singleShot(120000, &loop, &QEventLoop::quit);
            loop.exec(QEventLoop::ExcludeUserInputEvents);
        }
        m_bus.disconnect(Service, prompt.path(), PromptIface, u"Completed"_s, &watcher,
                         SLOT(completed(bool, QDBusVariant)));
        return !dismissed;
    }

    QDBusConnection m_bus;
    QDBusObjectPath m_session;
};

#endif // RELVIA_HAVE_DBUS

} // namespace

std::unique_ptr<SecretStore> SecretStore::system()
{
#if defined(Q_OS_WIN)
    return std::make_unique<WindowsCredentials>();
#elif defined(RELVIA_HAVE_DBUS)
    return SecretService::open();
#else
    return nullptr;
#endif
}

#ifdef RELVIA_HAVE_DBUS
#include "SecretStore.moc"
#endif
