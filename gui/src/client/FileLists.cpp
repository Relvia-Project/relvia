// SPDX-License-Identifier: GPL-3.0-or-later
#include "client/FileLists.h"

#include "client/DaemonClient.h"

#include <QCoreApplication>
#include <QJsonArray>
#include <QTimer>

#include <algorithm>
#include <functional>

using namespace Qt::StringLiterals;

namespace {

QDateTime time(const QJsonObject &o, QLatin1StringView key)
{
    const QString s = o.value(key).toString();
    return s.isEmpty() ? QDateTime() : QDateTime::fromString(s, Qt::ISODateWithMs);
}

} // namespace

BrowseFolder BrowseFolder::fromJson(const QJsonObject &o)
{
    BrowseFolder f;
    f.shareId = o.value("shareId"_L1).toInteger();
    f.name = o.value("name"_L1).toString();
    f.files = o.value("files"_L1).toInteger();
    f.bytes = o.value("bytes"_L1).toInteger();
    f.hasFolders = o.value("hasFolders"_L1).toBool();
    return f;
}

LocalCopy LocalCopy::fromJson(const QJsonObject &o)
{
    LocalCopy c;
    c.shareId = o.value("shareId"_L1).toInteger();
    c.shareName = o.value("shareName"_L1).toString();
    c.path = o.value("path"_L1).toString();
    return c;
}

DownloadRef DownloadRef::fromJson(const QJsonObject &o)
{
    DownloadRef d;
    d.id = o.value("id"_L1).toInteger();
    d.state = o.value("state"_L1).toString();
    d.doneBytes = o.value("doneBytes"_L1).toInteger();
    return d;
}

BrowseFile BrowseFile::fromJson(const QJsonObject &o)
{
    BrowseFile f;
    f.name = o.value("name"_L1).toString();
    f.size = o.value("size"_L1).toInteger();
    f.modTime = time(o, "modTime"_L1);
    f.hash = o.value("hash"_L1).toString();
    f.kind = o.value("kind"_L1).toString(u"other"_s);
    f.have = LocalCopy::fromJson(o.value("have"_L1).toObject());
    f.downloading = DownloadRef::fromJson(o.value("downloading"_L1).toObject());
    return f;
}

BrowseListing BrowseListing::fromJson(const QJsonObject &o)
{
    BrowseListing l;
    l.friendId = o.value("friend"_L1).toString();
    l.shareId = o.value("shareId"_L1).toInteger();
    l.shareName = o.value("shareName"_L1).toString();
    l.path = o.value("path"_L1).toString();
    l.online = o.value("online"_L1).toBool();
    for (const QJsonValue &v : o.value("folders"_L1).toArray())
        l.folders.append(BrowseFolder::fromJson(v.toObject()));
    for (const QJsonValue &v : o.value("files"_L1).toArray())
        l.files.append(BrowseFile::fromJson(v.toObject()));
    // An older daemon sends everything at once, without a total.
    l.total = o.value("total"_L1).toInteger(l.folders.size() + l.files.size());
    return l;
}

QJsonObject SearchParams::toJson() const
{
    QJsonObject o{{u"text"_s, text}, {u"limit"_s, limit}};
    if (!kinds.isEmpty())
        o.insert(u"kinds"_s, QJsonArray::fromStringList(kinds));
    if (minSize > 0)
        o.insert(u"minSize"_s, minSize);
    if (maxSize > 0)
        o.insert(u"maxSize"_s, maxSize);
    if (!friends.isEmpty())
        o.insert(u"friends"_s, QJsonArray::fromStringList(friends));
    if (onlineOnly)
        o.insert(u"onlineOnly"_s, true);
    return o;
}

QString SearchLocation::displayPath() const
{
    return path.isEmpty() ? shareName : shareName + u'/' + path;
}

SearchLocation SearchLocation::fromJson(const QJsonObject &o)
{
    SearchLocation l;
    l.friendId = o.value("friend"_L1).toString();
    l.shareId = o.value("shareId"_L1).toInteger();
    l.shareName = o.value("shareName"_L1).toString();
    l.path = o.value("path"_L1).toString();
    l.name = o.value("name"_L1).toString();
    l.modTime = time(o, "modTime"_L1);
    l.online = o.value("online"_L1).toBool();
    return l;
}

SearchResult SearchResult::fromJson(const QJsonObject &o)
{
    SearchResult r;
    r.hash = o.value("hash"_L1).toString();
    r.size = o.value("size"_L1).toInteger();
    r.name = o.value("name"_L1).toString();
    r.kind = o.value("kind"_L1).toString(u"other"_s);
    r.score = o.value("score"_L1).toDouble();
    r.sources = o.value("sources"_L1).toInt();
    r.online = o.value("online"_L1).toInt();
    r.copies = o.value("copies"_L1).toInt();
    for (const QJsonValue &v : o.value("locations"_L1).toArray())
        r.locations.append(SearchLocation::fromJson(v.toObject()));
    r.have = LocalCopy::fromJson(o.value("have"_L1).toObject());
    r.downloading = DownloadRef::fromJson(o.value("downloading"_L1).toObject());
    return r;
}

SearchFolder SearchFolder::fromJson(const QJsonObject &o)
{
    SearchFolder f;
    f.friendId = o.value("friend"_L1).toString();
    f.online = o.value("online"_L1).toBool();
    f.shareId = o.value("shareId"_L1).toInteger();
    f.shareName = o.value("shareName"_L1).toString();
    f.path = o.value("path"_L1).toString();
    f.name = o.value("name"_L1).toString();
    f.files = o.value("files"_L1).toInteger();
    f.bytes = o.value("bytes"_L1).toInteger();
    f.score = o.value("score"_L1).toDouble();
    return f;
}

bool SearchFolder::contains(const QString &otherFriend, qint64 otherShare, const QString &otherPath) const
{
    return otherFriend == friendId && otherShare == shareId
           && (path.isEmpty() || otherPath == path || otherPath.startsWith(path + u'/'));
}

QString SearchResult::key() const
{
    // No hash has a slash.
    return folder ? u"%1/%2/%3"_s.arg(folder->friendId, QString::number(folder->shareId), folder->path) : hash;
}

SearchResult SearchResult::fromFolder(const SearchFolder &f)
{
    SearchResult r;
    r.size = f.bytes;
    r.name = f.name;
    r.score = f.score;
    r.sources = 1;
    r.online = f.online ? 1 : 0;
    r.copies = 1;
    SearchLocation l;
    l.friendId = f.friendId;
    l.shareId = f.shareId;
    l.shareName = f.shareName;
    l.path = f.path.section(u'/', 0, -2);
    l.name = f.name;
    l.online = f.online;
    r.locations.append(l);
    r.folder = f;
    return r;
}

SearchResults SearchResults::fromJson(const QJsonObject &o)
{
    SearchResults r;
    // Older daemons don't find folders.
    for (const QJsonValue &v : o.value("folders"_L1).toArray())
        r.results.append(SearchResult::fromFolder(SearchFolder::fromJson(v.toObject())));
    const bool folders = !r.results.isEmpty();
    for (const QJsonValue &v : o.value("results"_L1).toArray())
        r.results.append(SearchResult::fromJson(v.toObject()));
    // Of equally good matches, folders come first.
    if (folders)
        std::ranges::stable_sort(r.results, std::ranges::greater(), &SearchResult::score);
    r.total = o.value("total"_L1).toInt() + o.value("totalFolders"_L1).toInt();
    r.totalFiles = o.value("totalFiles"_L1).toInt();
    r.elapsedMs = o.value("elapsedMs"_L1).toDouble();
    return r;
}

QStringList FileKinds::all()
{
    return {u"video"_s, u"audio"_s, u"image"_s, u"archive"_s, u"document"_s, u"other"_s};
}

QString FileKinds::label(const QString &kind)
{
    if (kind == "video"_L1)
        return QCoreApplication::translate("FileKinds", "Video");
    if (kind == "audio"_L1)
        return QCoreApplication::translate("FileKinds", "Audio");
    if (kind == "image"_L1)
        return QCoreApplication::translate("FileKinds", "Image");
    if (kind == "archive"_L1)
        return QCoreApplication::translate("FileKinds", "Archive");
    if (kind == "document"_L1)
        return QCoreApplication::translate("FileKinds", "Document");
    return QCoreApplication::translate("FileKinds", "Other");
}

FileListService::FileListService(DaemonClient *client, QObject *parent)
    : QObject(parent)
    , m_client(client)
{
    connect(client, &DaemonClient::stateChanged, this, &FileListService::onClientState);
    connect(client->rpc(), &JsonRpcConnection::notificationReceived, this,
            [this](const QString &method, const QJsonValue &params) {
                if (!m_connected)
                    return;
                if (method == "filelist.changed"_L1)
                    Q_EMIT listChanged(params.toObject().value("friend"_L1).toString());
                else if (DaemonClient::eventsDropped(method, params, {"filelist"_L1}))
                    Q_EMIT listChanged({}); // any of them
            });
    onClientState();
}

void FileListService::onClientState()
{
    const bool connected = m_client->state() == DaemonClient::State::Connected;
    if (connected == m_connected)
        return;
    m_connected = connected;
    if (connected) {
        m_client->rpc()->call(u"daemon.subscribe"_s,
                              QJsonObject{{u"topics"_s, QJsonArray{u"filelist"_s}}}, this,
                              [](const QJsonValue &) {});
    }
    Q_EMIT connectedChanged(connected);
}

struct FileListService::BrowseLoad
{
    QString friendId; // own: the friend asked as
    bool own = false; // shares.browse
    bool onlyCopies = false;
    qint64 shareId = 0;
    QString path;
    QObject *context = nullptr;
    std::function<void(const BrowseListing &)> onResult;
    std::function<void(const RpcError &)> onError;
    QMetaObject::Connection watch;
    BrowseListing listing; // so far
    bool changed = false;
    int restarts = 0;
};

void FileListService::browse(const QString &friendId, qint64 shareId, const QString &path,
                             QObject *context, std::function<void(const BrowseListing &)> onResult,
                             std::function<void(const RpcError &)> onError, bool onlyCopies)
{
    auto load = std::make_shared<BrowseLoad>();
    load->friendId = friendId;
    load->onlyCopies = onlyCopies;
    load->shareId = shareId;
    load->path = path;
    startBrowse(load, context, std::move(onResult), std::move(onError));
}

void FileListService::browseOwn(const QString &asFriend, qint64 shareId, const QString &path,
                                QObject *context, std::function<void(const BrowseListing &)> onResult,
                                std::function<void(const RpcError &)> onError, bool onlyCopies)
{
    auto load = std::make_shared<BrowseLoad>();
    load->friendId = asFriend;
    load->onlyCopies = onlyCopies;
    load->own = true;
    load->shareId = shareId;
    load->path = path;
    startBrowse(load, context, std::move(onResult), std::move(onError));
}

bool FileListService::hasOnlyCopies() const
{
    return m_connected && m_client->status().has("onlyCopies"_L1);
}

bool FileListService::canBrowseOwn() const
{
    return m_connected && m_client->status().has("shares.browse"_L1);
}

void FileListService::startBrowse(const std::shared_ptr<BrowseLoad> &load, QObject *context,
                                  std::function<void(const BrowseListing &)> onResult,
                                  std::function<void(const RpcError &)> onError)
{
    if (!m_connected) {
        if (onError)
            onError(RpcError{RpcError::ConnectionLost, tr("Not connected to the daemon."), {}});
        return;
    }
    load->context = context;
    load->onResult = std::move(onResult);
    load->onError = std::move(onError);
    // A change to the friend's list between pages: they may not fit
    // together, so start over. Tied to context, so it goes with it. (Our
    // own list has no such event; a change between pages shows on the
    // caller's next refresh.)
    if (!load->own) {
        load->watch = connect(this, &FileListService::listChanged, context ? context : this,
                              [load](const QString &id) {
                                  if (id.isEmpty() || id == load->friendId)
                                      load->changed = true;
                              });
    }
    browsePage(load);
}

void FileListService::browsePage(const std::shared_ptr<BrowseLoad> &load)
{
    const auto finish = [this, load] { disconnect(load->watch); };
    QJsonObject p;
    if (!load->own)
        p.insert(u"friend"_s, load->friendId);
    else if (!load->friendId.isEmpty())
        p.insert(u"asFriend"_s, load->friendId);
    if (load->shareId != 0) {
        p.insert(u"shareId"_s, load->shareId);
        p.insert(u"path"_s, load->path);
    }
    if (load->onlyCopies)
        p.insert(u"onlyCopies"_s, true);
    const qsizetype have = load->listing.folders.size() + load->listing.files.size();
    if (have > 0)
        p.insert(u"offset"_s, have);
    m_client->rpc()->call(
        load->own ? u"shares.browse"_s : u"browse.list"_s, p, load->context,
        [this, load, finish](const QJsonValue &v) {
            BrowseListing page = BrowseListing::fromJson(v.toObject());
            BrowseListing &l = load->listing;
            // Past a few restarts, show what came: the caller browses
            // again on the change notification anyway.
            if (load->changed && load->restarts < 3) {
                ++load->restarts;
                load->changed = false;
                l = {};
                browsePage(load);
                return;
            }
            const bool more = !page.folders.isEmpty() || !page.files.isEmpty();
            page.folders = l.folders + page.folders;
            page.files = l.files + page.files;
            l = std::move(page);
            if (more && l.folders.size() + l.files.size() < l.total) {
                browsePage(load);
                return;
            }
            finish();
            if (load->onResult)
                load->onResult(l);
        },
        [this, load, finish](const RpcError &e) {
            if (e.code == RpcError::NotReady) {
                // The daemon goes on calculating, and waits a while itself
                // before it says so.
                QTimer::singleShot(250, load->context ? load->context : this, [this, load] { browsePage(load); });
                return;
            }
            finish();
            if (load->onError)
                load->onError(e);
        });
}

void FileListService::search(const SearchParams &params, QObject *context,
                             std::function<void(const SearchResults &)> onResult,
                             std::function<void(const RpcError &)> onError)
{
    if (!m_connected) {
        if (onError)
            onError(RpcError{RpcError::ConnectionLost, tr("Not connected to the daemon."), {}});
        return;
    }
    m_client->rpc()->call(
        u"search.query"_s, params.toJson(), context,
        [onResult](const QJsonValue &v) {
            if (onResult)
                onResult(SearchResults::fromJson(v.toObject()));
        },
        [onError](const RpcError &e) {
            if (onError)
                onError(e);
        });
}

NewsFile NewsFile::fromJson(const QJsonObject &o)
{
    return {o.value("path"_L1).toString(), BrowseFile::fromJson(o)};
}

NewsEntry NewsEntry::fromJson(const QJsonObject &o)
{
    NewsEntry e;
    e.friendId = o.value("friend"_L1).toString();
    e.online = o.value("online"_L1).toBool();
    e.shareId = o.value("shareId"_L1).toInteger();
    e.shareName = o.value("shareName"_L1).toString();
    e.path = o.value("path"_L1).toString();
    e.whole = o.value("whole"_L1).toBool();
    e.seenAt = time(o, "seenAt"_L1);
    e.files = o.value("files"_L1).toInteger();
    e.bytes = o.value("bytes"_L1).toInteger();
    e.filtered = o.value("filtered"_L1).toBool();
    e.have = o.value("have"_L1).toInteger(-1);
    if (const QJsonValue f = o.value("file"_L1); f.isObject())
        e.file = NewsFile::fromJson(f.toObject());
    e.from = o.value("from"_L1).toInteger();
    e.to = o.value("to"_L1).toInteger();
    return e;
}

QString NewsEntry::key() const
{
    return friendId + u'/' + QString::number(shareId) + u'/' + QString::number(from)
           + (whole ? u"/w/"_s : u"/f/"_s) + path;
}

bool FileListService::hasNews() const
{
    return m_connected && m_client->status().has("news"_L1);
}

void FileListService::news(const SearchParams &params, QObject *context,
                           std::function<void(const QList<NewsEntry> &)> onResult,
                           std::function<void(const RpcError &)> onError)
{
    if (!m_connected) {
        if (onError)
            onError(RpcError{RpcError::ConnectionLost, tr("Not connected to the daemon."), {}});
        return;
    }
    QJsonObject o = params.toJson();
    o.remove("text"_L1);
    m_client->rpc()->call(
        u"news.list"_s, o, context,
        [onResult](const QJsonValue &v) {
            QList<NewsEntry> entries;
            const QJsonArray list = v.toObject().value("entries"_L1).toArray();
            for (const QJsonValue &e : list)
                entries.append(NewsEntry::fromJson(e.toObject()));
            if (onResult)
                onResult(entries);
        },
        [onError](const RpcError &e) {
            if (onError)
                onError(e);
        });
}

void FileListService::newsFiles(const NewsEntry &entry, const SearchParams &params, QObject *context,
                                std::function<void(const QList<NewsFile> &)> onResult,
                                std::function<void(const RpcError &)> onError)
{
    QJsonObject o = params.toJson();
    o.remove("text"_L1);
    o.remove("limit"_L1);
    // The entry is one friend's: a filter by friend adds nothing.
    o.remove("friends"_L1);
    o.remove("onlineOnly"_L1);
    o.insert("friend"_L1, entry.friendId);
    o.insert("shareId"_L1, entry.shareId);
    o.insert("path"_L1, entry.path);
    o.insert("whole"_L1, entry.whole);
    o.insert("from"_L1, entry.from);
    o.insert("to"_L1, entry.to);
    newsPage(o, context, {}, std::move(onResult), std::move(onError));
}

// Fetches the files after those we have, and then the rest.
void FileListService::newsPage(const QJsonObject &params, QPointer<QObject> context, QList<NewsFile> files,
                               std::function<void(const QList<NewsFile> &)> onResult,
                               std::function<void(const RpcError &)> onError)
{
    if (!context)
        return;
    if (!m_connected) {
        if (onError)
            onError(RpcError{RpcError::ConnectionLost, tr("Not connected to the daemon."), {}});
        return;
    }
    QJsonObject o = params;
    o.insert("offset"_L1, files.size());
    m_client->rpc()->call(
        u"news.files"_s, o, context,
        [this, params, context, files, onResult, onError](const QJsonValue &v) {
            QList<NewsFile> all = files;
            const QJsonArray page = v.toObject().value("files"_L1).toArray();
            for (const QJsonValue &f : page)
                all.append(NewsFile::fromJson(f.toObject()));
            if (!page.isEmpty() && all.size() < v.toObject().value("total"_L1).toInteger())
                newsPage(params, context, all, onResult, onError);
            else if (onResult)
                onResult(all);
        },
        [onError](const RpcError &e) {
            if (onError)
                onError(e);
        });
}
