// SPDX-License-Identifier: GPL-3.0-or-later
#include "client/PathMapping.h"

#include <QHash>
#include <QJsonArray>
#include <QJsonDocument>
#include <QJsonObject>

using namespace Qt::StringLiterals;

QString pathMappingsToJson(const QList<PathMapping> &mappings)
{
    QJsonArray a;
    for (const PathMapping &m : mappings) {
        a.append(QJsonObject{{u"daemon"_s, m.daemonPath},
                             {u"local"_s, m.localPath},
                             {u"enabled"_s, m.enabled}});
    }
    return QString::fromUtf8(QJsonDocument(a).toJson(QJsonDocument::Compact));
}

QList<PathMapping> pathMappingsFromJson(const QString &json)
{
    QList<PathMapping> out;
    for (const QJsonValue &v : QJsonDocument::fromJson(json.toUtf8()).array()) {
        const QJsonObject o = v.toObject();
        out.append({o.value("daemon"_L1).toString(), o.value("local"_L1).toString(),
                    o.value("enabled"_L1).toBool(true)});
    }
    return out;
}

PathMapper::PathMapper(const QList<PathMapping> &rules, bool daemonIsWindows, bool localIsWindows)
    : m_daemonWindows(daemonIsWindows)
    , m_localWindows(localIsWindows)
{
    for (const PathMapping &m : rules) {
        if (!m.enabled)
            continue;
        Rule r{parse(m.daemonPath, daemonIsWindows), parse(m.localPath, localIsWindows)};
        if (r.daemon.isValid() && r.local.isValid())
            m_rules.append(r);
    }
}

PathMapper PathMapper::identity()
{
    PathMapper m;
    m.m_identity = true;
    return m;
}

PathMapper::Parsed PathMapper::parse(const QString &path, bool windows)
{
    Parsed p;
    QString s = path.trimmed();
    if (windows) {
        s.replace(u'/', u'\\');
        if (s.startsWith("\\\\"_L1)) {
            p.root = u"\\\\"_s;
            s = s.mid(2);
        } else if (s.size() >= 2 && s.at(0).isLetter() && s.at(1) == u':'
                   && (s.size() == 2 || s.at(2) == u'\\')) {
            p.root = s.left(2).toUpper();
            s = s.mid(2);
        } else {
            return {};
        }
        p.parts = s.split(u'\\', Qt::SkipEmptyParts);
        if (p.root == "\\\\"_L1 && p.parts.size() < 2)
            return {}; // a UNC path needs \\server\share
    } else {
        if (!s.startsWith(u'/'))
            return {};
        p.root = u"/"_s;
        p.parts = s.split(u'/', Qt::SkipEmptyParts);
    }
    p.parts.removeAll(u"."_s);
    if (p.parts.contains(u".."_s))
        return {}; // refuse rather than guess
    return p;
}

QString PathMapper::format(const Parsed &p, bool windows)
{
    if (!windows)
        return u"/"_s + p.parts.join(u'/');
    if (p.root == "\\\\"_L1)
        return p.root + p.parts.join(u'\\');
    return p.root + u'\\' + p.parts.join(u'\\');
}

QString PathMapper::suggestRoot(const QString &daemonPath, bool daemonIsWindows)
{
    Parsed p = parse(daemonPath, daemonIsWindows);
    if (!p.isValid())
        return {};
    const int keep = p.root == "\\\\"_L1 ? 2 : 1;
    if (p.parts.size() > keep)
        p.parts = p.parts.mid(0, keep);
    return format(p, daemonIsWindows);
}

namespace {

bool sameComponent(const QString &a, const QString &b, bool caseInsensitive)
{
    if (a == b)
        return true;
    const QString na = a.normalized(QString::NormalizationForm_C);
    const QString nb = b.normalized(QString::NormalizationForm_C);
    return na.compare(nb, caseInsensitive ? Qt::CaseInsensitive : Qt::CaseSensitive) == 0;
}

} // namespace

std::optional<QString> PathMapper::translate(const Parsed &from, bool fromWindows, bool toWindows,
                                             const QList<Rule> &rules, bool reverse)
{
    if (!from.isValid())
        return std::nullopt;
    const Rule *best = nullptr;
    for (const Rule &r : rules) {
        const Parsed &prefix = reverse ? r.local : r.daemon;
        if (!sameComponent(prefix.root, from.root, fromWindows)
            || prefix.parts.size() > from.parts.size())
            continue;
        bool match = true;
        for (int i = 0; i < prefix.parts.size() && match; ++i)
            match = sameComponent(prefix.parts[i], from.parts[i], fromWindows);
        if (match && (!best || prefix.parts.size() > (reverse ? best->local : best->daemon).parts.size()))
            best = &r;
    }
    if (!best)
        return std::nullopt;
    const Parsed &prefix = reverse ? best->local : best->daemon;
    Parsed out = reverse ? best->daemon : best->local;
    out.parts += from.parts.mid(prefix.parts.size());
    return format(out, toWindows);
}

std::optional<QString> PathMapper::toLocal(const QString &daemonPath) const
{
    if (m_identity)
        return daemonPath;
    return translate(parse(daemonPath, m_daemonWindows), m_daemonWindows, m_localWindows, m_rules,
                     false);
}

std::optional<QString> PathMapper::toDaemon(const QString &localPath) const
{
    if (m_identity)
        return localPath;
    return translate(parse(localPath, m_localWindows), m_localWindows, m_daemonWindows, m_rules,
                     true);
}

MappingCheck compareListings(const QList<MappingEntry> &daemon, const QList<MappingEntry> &local,
                             bool localExists, bool daemonIsWindows)
{
    if (!localExists)
        return MappingCheck::NotFound;
    auto key = [daemonIsWindows](const QString &name) {
        const QString n = name.normalized(QString::NormalizationForm_C);
        return daemonIsWindows ? n.toCaseFolded() : n;
    };
    QHash<QString, const MappingEntry *> localByName;
    for (const MappingEntry &e : local)
        localByName.insert(key(e.name), &e);
    if (daemon.isEmpty())
        return local.isEmpty() ? MappingCheck::Ok : MappingCheck::Partial;
    int matched = 0;
    for (const MappingEntry &d : daemon) {
        const MappingEntry *l = localByName.value(key(d.name));
        if (l && l->isDir == d.isDir && (d.isDir || l->size == d.size))
            ++matched;
    }
    if (matched == 0)
        return MappingCheck::Mismatch;
    if (matched == daemon.size() && local.size() == daemon.size())
        return MappingCheck::Ok;
    return MappingCheck::Partial;
}
