// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include "client/RpcError.h"

#include <QDateTime>
#include <QJsonObject>
#include <QList>
#include <QObject>
#include <QString>
#include <QStringList>

#include <functional>
#include <memory>

class DaemonClient;

// Mirrors of daemon/internal/api browse and search types.

// browse.list folder: a subfolder, or at the top one of the friend's shares.
struct BrowseFolder
{
    qint64 shareId = 0;
    QString name;
    qint64 files = 0; // in it and below
    qint64 bytes = 0;
    bool hasFolders = false;

    static BrowseFolder fromJson(const QJsonObject &o);
};

// Our own copy of a friend's file (same content), in one of our shares.
struct LocalCopy
{
    qint64 shareId = 0;
    QString shareName;
    QString path; // within the share, with the file name

    bool isValid() const { return !path.isEmpty(); }
    // "Share/folder/name" as shown to the user.
    QString displayPath() const { return shareName + u'/' + path; }
    static LocalCopy fromJson(const QJsonObject &o);
};

// An unfinished download of a file in a listing.
struct DownloadRef
{
    qint64 id = 0; // 0: not downloading
    QString state;
    qint64 doneBytes = 0;

    bool isValid() const { return id != 0; }
    static DownloadRef fromJson(const QJsonObject &o);
};

struct BrowseFile
{
    QString name;
    qint64 size = 0;
    QDateTime modTime;
    QString hash; // hex
    QString kind; // video, audio, image, archive, document, other
    LocalCopy have; // valid if we already have it
    DownloadRef downloading;

    static BrowseFile fromJson(const QJsonObject &o);
};

// browse.list result. shareId 0 is the top (the friend's shares).
// shares.browse returns one for our own shares, with friendId the friend
// it was asked as (empty: all of them).
struct BrowseListing
{
    QString friendId;
    qint64 shareId = 0;
    QString shareName;
    QString path; // '/'-separated within the share
    bool online = false;
    QList<BrowseFolder> folders;
    QList<BrowseFile> files;
    // Entries in the folder (folders and files); browse.list returns them
    // in pages, which FileListService::browse puts together.
    qint64 total = 0;

    static BrowseListing fromJson(const QJsonObject &o);
};

// search.query request.
struct SearchParams
{
    QString text;
    QStringList kinds; // empty: all
    qint64 minSize = 0;
    qint64 maxSize = 0; // 0: no limit
    QStringList friends; // empty: everyone
    bool onlineOnly = false;
    int limit = 200;

    QJsonObject toJson() const;
    bool operator==(const SearchParams &) const = default;
};

struct SearchLocation
{
    QString friendId;
    qint64 shareId = 0;
    QString shareName;
    QString path; // folder within the share
    QString name;
    QDateTime modTime;
    bool online = false;

    // "Share/folder" as shown to the user.
    QString displayPath() const;
    static SearchLocation fromJson(const QJsonObject &o);
};

// One found file: every copy with the same content.
struct SearchResult
{
    QString hash;
    qint64 size = 0;
    QString name;
    QString kind;
    double score = 0;
    int sources = 0; // friends with a copy
    int online = 0;  // of those, connected now
    int copies = 0;
    QList<SearchLocation> locations; // best match first
    LocalCopy have;                  // valid if we already have it
    DownloadRef downloading;

    static SearchResult fromJson(const QJsonObject &o);
};

struct SearchResults
{
    QList<SearchResult> results;
    int total = 0; // before the limit
    int totalFiles = 0; // matching files, counting every copy
    double elapsedMs = 0;

    static SearchResults fromJson(const QJsonObject &o);
};

namespace FileKinds {
// The kinds search can filter by, in display order.
QStringList all();
// "Video", "Audio", … for a kind name.
QString label(const QString &kind);
} // namespace FileKinds

// Wraps browse.list, shares.browse and search.query, and reports when a
// friend's file list changes (filelist.changed).
class FileListService : public QObject
{
    Q_OBJECT

public:
    explicit FileListService(DaemonClient *client, QObject *parent = nullptr);

    bool isConnected() const { return m_connected; }

    // The whole folder: big ones are fetched page by page, and fetched
    // again if the friend's list changes meanwhile.
    void browse(const QString &friendId, qint64 shareId, const QString &path, QObject *context,
                std::function<void(const BrowseListing &)> onResult,
                std::function<void(const RpcError &)> onError = {});
    // Our own shares as friends get them: all of them (empty asFriend) or
    // the ones that friend can see. Needs canBrowseOwn().
    void browseOwn(const QString &asFriend, qint64 shareId, const QString &path, QObject *context,
                   std::function<void(const BrowseListing &)> onResult,
                   std::function<void(const RpcError &)> onError = {});
    // Whether the daemon has shares.browse.
    bool canBrowseOwn() const;
    void search(const SearchParams &params, QObject *context,
                std::function<void(const SearchResults &)> onResult,
                std::function<void(const RpcError &)> onError = {});

Q_SIGNALS:
    // A friend's list changed (or its sync state did). An empty friendId:
    // any friend's may have (events were lost).
    void listChanged(const QString &friendId);
    void connectedChanged(bool connected);

private:
    struct BrowseLoad;
    void startBrowse(const std::shared_ptr<BrowseLoad> &load, QObject *context,
                     std::function<void(const BrowseListing &)> onResult,
                     std::function<void(const RpcError &)> onError);
    void browsePage(const std::shared_ptr<BrowseLoad> &load);
    void onClientState();

    DaemonClient *m_client;
    bool m_connected = false;
};
