// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include "client/RpcError.h"

#include <QDateTime>
#include <QJsonObject>
#include <QList>
#include <QObject>
#include <QPointer>
#include <QString>
#include <QStringList>

#include <functional>
#include <memory>
#include <optional>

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

// A friend's folder found by its name.
struct SearchFolder
{
    QString friendId;
    bool online = false;
    qint64 shareId = 0;
    QString shareName;
    QString path; // the folder itself, within the share; empty for the whole share
    QString name;
    qint64 files = 0; // in it and below, whatever the filters
    qint64 bytes = 0;
    double score = 0;

    // Whether it's in this folder or below (or is this folder).
    bool contains(const QString &friendId, qint64 shareId, const QString &path) const;
    static SearchFolder fromJson(const QJsonObject &o);
};

// One found file: every copy with the same content. Or a found folder,
// which has no hash or kind, and as its only location the folder it's in
// with its own name.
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
    std::optional<SearchFolder> folder;

    // Identifies the result among others.
    QString key() const;
    static SearchResult fromJson(const QJsonObject &o);
    static SearchResult fromFolder(const SearchFolder &f);
};

struct SearchResults
{
    QList<SearchResult> results; // files and folders, best match first
    int total = 0; // before the limit
    int totalFiles = 0; // matching files, counting every copy
    double elapsedMs = 0;

    static SearchResults fromJson(const QJsonObject &o);
};

// A file of a NewsEntry.
struct NewsFile
{
    QString path; // its folder, relative to the entry's
    BrowseFile file;

    static NewsFile fromJson(const QJsonObject &o);
};

// Something a friend added lately (news.list): a folder that is new as a
// whole, or the new files directly in a folder that had others already.
struct NewsEntry
{
    QString friendId;
    bool online = false;
    qint64 shareId = 0;
    QString shareName;
    QString path; // folder within the share; empty for the share itself
    bool whole = false;
    QDateTime seenAt; // when the latest file appeared
    // Of the files matching the filters; filtered: it has others.
    qint64 files = 0;
    qint64 bytes = 0;
    bool filtered = false;
    qint64 have = -1;             // how many of files we have; -1: not known
    std::optional<NewsFile> file; // the only matching file, if just one
    qint64 from = 0;              // for news.files
    qint64 to = 0;

    // One file in a folder that had others: shown as the file itself.
    bool isSingleFile() const { return !whole && file.has_value(); }
    // The folder's own name (the share's, for the share itself).
    QString folderName() const { return path.isEmpty() ? shareName : path.section(u'/', -1); }
    // "Share/folder" as shown to the user.
    QString displayPath() const { return path.isEmpty() ? shareName : shareName + u'/' + path; }
    // Identifies the entry, also after more files came.
    QString key() const;
    static NewsEntry fromJson(const QJsonObject &o);
};

namespace FileKinds {
// The kinds search can filter by, in display order.
QStringList all();
// "Video", "Audio", … for a kind name.
QString label(const QString &kind);
} // namespace FileKinds

// Wraps browse.list, shares.browse, search.query and news.*, and reports
// when a friend's file list changes (filelist.changed).
class FileListService : public QObject
{
    Q_OBJECT

public:
    explicit FileListService(DaemonClient *client, QObject *parent = nullptr);

    bool isConnected() const { return m_connected; }

    // The whole folder: big ones are fetched page by page, and fetched
    // again if the friend's list changes meanwhile. onlyCopies leaves just
    // the files with only one copy as far as we can see, and needs
    // hasOnlyCopies(). The daemon may have to look for them first: this
    // waits until it has.
    void browse(const QString &friendId, qint64 shareId, const QString &path, QObject *context,
                std::function<void(const BrowseListing &)> onResult,
                std::function<void(const RpcError &)> onError = {}, bool onlyCopies = false);
    // Our own shares as friends get them: all of them (empty asFriend) or
    // the ones that friend can see. Needs canBrowseOwn().
    void browseOwn(const QString &asFriend, qint64 shareId, const QString &path, QObject *context,
                   std::function<void(const BrowseListing &)> onResult,
                   std::function<void(const RpcError &)> onError = {}, bool onlyCopies = false);
    // Whether the daemon has shares.browse.
    bool canBrowseOwn() const;
    // Whether the daemon can find files with only one copy.
    bool hasOnlyCopies() const;
    void search(const SearchParams &params, QObject *context,
                std::function<void(const SearchResults &)> onResult,
                std::function<void(const RpcError &)> onError = {});
    // What friends added lately, latest first: at most params.limit entries
    // with files that pass the filters (the text isn't used). Needs
    // hasNews().
    void news(const SearchParams &params, QObject *context,
              std::function<void(const QList<NewsEntry> &)> onResult,
              std::function<void(const RpcError &)> onError = {});
    // All files of an entry that pass the filters it was asked for with.
    void newsFiles(const NewsEntry &entry, const SearchParams &params, QObject *context,
                   std::function<void(const QList<NewsFile> &)> onResult,
                   std::function<void(const RpcError &)> onError = {});
    // Whether the daemon has news.list.
    bool hasNews() const;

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
    void newsPage(const QJsonObject &params, QPointer<QObject> context, QList<NewsFile> files,
                  std::function<void(const QList<NewsFile> &)> onResult,
                  std::function<void(const RpcError &)> onError);
    void onClientState();

    DaemonClient *m_client;
    bool m_connected = false;
};
