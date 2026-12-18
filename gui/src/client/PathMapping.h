// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include <QList>
#include <QString>
#include <QStringList>

#include <optional>

// One rule translating a daemon-side folder to where the same storage is
// mounted on this computer (§9a). Stored per connection profile.
struct PathMapping
{
    QString daemonPath;
    QString localPath;
    bool enabled = true;

    bool operator==(const PathMapping &) const = default;
};

QString pathMappingsToJson(const QList<PathMapping> &mappings);
QList<PathMapping> pathMappingsFromJson(const QString &json);

// Translates paths between the daemon and this computer.
//
// Rules match on whole path components (longest match wins), convert
// separators, compare names after NFC normalization, and ignore case on the
// side whose OS is Windows. A mapper made with identity() (the local
// profile) passes paths through unchanged.
class PathMapper
{
public:
#ifdef Q_OS_WIN
    static constexpr bool LocalIsWindows = true;
#else
    static constexpr bool LocalIsWindows = false;
#endif

    PathMapper() = default; // no rules: nothing maps
    PathMapper(const QList<PathMapping> &rules, bool daemonIsWindows,
               bool localIsWindows = LocalIsWindows);
    static PathMapper identity();

    bool isIdentity() const { return m_identity; }

    // Daemon path → local path, or nullopt if no enabled rule covers it.
    std::optional<QString> toLocal(const QString &daemonPath) const;
    // Local path → daemon path (for native folder pickers).
    std::optional<QString> toDaemon(const QString &localPath) const;

    // A parsed absolute path: root ("/", "C:" or "\\\\" for UNC) plus
    // components. Invalid (empty root) for relative paths.
    struct Parsed
    {
        QString root;
        QStringList parts;
        bool isValid() const { return !root.isEmpty(); }
    };
    static Parsed parse(const QString &path, bool windows);
    static QString format(const Parsed &p, bool windows);
    // The top-level folder of a daemon path, suggested as a new rule's
    // daemon side ("/volume1/media/x.mkv" → "/volume1").
    static QString suggestRoot(const QString &daemonPath, bool daemonIsWindows);

private:
    struct Rule
    {
        Parsed daemon;
        Parsed local;
    };
    static std::optional<QString> translate(const Parsed &from, bool fromWindows, bool toWindows,
                                            const QList<Rule> &rules, bool reverse);

    QList<Rule> m_rules;
    bool m_daemonWindows = false;
    bool m_localWindows = LocalIsWindows;
    bool m_identity = false;
};

// Result of comparing a daemon folder listing with the local folder.
enum class MappingCheck { Ok, Partial, NotFound, Mismatch, Error };

struct MappingEntry
{
    QString name;
    bool isDir = false;
    qint64 size = 0;
};

// Compares listings: Ok if every entry matches by name (and size, for
// files), Mismatch if none do, else Partial. localExists=false → NotFound.
MappingCheck compareListings(const QList<MappingEntry> &daemon, const QList<MappingEntry> &local,
                             bool localExists, bool daemonIsWindows);
