// SPDX-License-Identifier: GPL-3.0-or-later
#include "client/Friends.h"

#include <QCoreApplication>
#include <QJsonArray>

using namespace Qt::StringLiterals;

IdentityImport IdentityImport::fromJson(const QJsonObject &o)
{
    IdentityImport r;
    r.needsPassphrase = o.value("needsPassphrase"_L1).toBool();
    r.id = o.value("id"_L1).toString();
    r.fingerprint = o.value("fingerprint"_L1).toString();
    r.name = o.value("name"_L1).toString();
    r.createdAt = QDateTime::fromString(o.value("createdAt"_L1).toString(), Qt::ISODateWithMs);
    r.friends = o.value("friends"_L1).toInt();
    r.newFriends = o.value("newFriends"_L1).toInt();
    r.blocked = o.value("blocked"_L1).toInt();
    r.same = o.value("same"_L1).toBool();
    r.restarting = o.value("restarting"_L1).toBool();
    return r;
}

namespace {

QDateTime time(const QJsonObject &o, QLatin1StringView key)
{
    const QString s = o.value(key).toString();
    return s.isEmpty() ? QDateTime() : QDateTime::fromString(s, Qt::ISODateWithMs);
}

QStringList strings(const QJsonObject &o, QLatin1StringView key)
{
    QStringList out;
    const QJsonArray a = o.value(key).toArray();
    for (const QJsonValue &v : a)
        out.append(v.toString());
    return out;
}

} // namespace

Identity Identity::fromJson(const QJsonObject &o)
{
    Identity i;
    i.id = o.value("id"_L1).toString();
    i.fingerprint = o.value("fingerprint"_L1).toString();
    i.name = o.value("name"_L1).toString();
    i.friendCode = o.value("friendCode"_L1).toString();
    i.addresses = strings(o, "addresses"_L1);
    i.codeReach = o.value("codeReach"_L1).toString();
    i.listenAddress = o.value("listenAddress"_L1).toString();
    i.listenError = o.value("listenError"_L1).toString();
    return i;
}

QString Friend::fullName() const
{
    if (nickname.isEmpty() || name.isEmpty() || nickname == name)
        return displayName();
    return QCoreApplication::translate("Friend", "%1 (%2)", "nickname (their own name)")
        .arg(nickname, name);
}

Friend Friend::fromJson(const QJsonObject &o)
{
    Friend f;
    f.id = o.value("id"_L1).toString();
    f.fingerprint = o.value("fingerprint"_L1).toString();
    f.name = o.value("name"_L1).toString();
    f.nickname = o.value("nickname"_L1).toString();
    f.state = o.value("state"_L1).toString();
    f.address = o.value("address"_L1).toString();
    f.addresses = strings(o, "addresses"_L1);
    f.latencyMs = o.contains("latencyMs"_L1) ? o.value("latencyMs"_L1).toDouble() : -1;
    f.connectedAt = time(o, "connectedAt"_L1);
    f.lastSeenAt = time(o, "lastSeenAt"_L1);
    f.addedAt = time(o, "addedAt"_L1);
    f.requestSent = o.value("requestSent"_L1).toBool();
    f.requestVia = o.value("requestVia"_L1).toString();
    f.suggestedBy = o.value("suggestedBy"_L1).toString();
    f.lastError = o.value("lastError"_L1).toString();
    f.version = o.value("version"_L1).toString();
    f.sharedFiles = o.value("sharedFiles"_L1).toInteger();
    f.sharedBytes = o.value("sharedBytes"_L1).toInteger();
    f.listState = o.value("listState"_L1).toString(u"none"_s);
    f.listError = o.value("listError"_L1).toString();
    f.listSyncedAt = time(o, "listSyncedAt"_L1);
    f.uploadLimit = o.value("uploadLimit"_L1).toInteger();
    f.downloadLimit = o.value("downloadLimit"_L1).toInteger();
    f.reach = o.value("reach"_L1).toString(u"unknown"_s);
    f.reachPort = o.value("reachPort"_L1).toString(u"unknown"_s);
    f.via = o.value("via"_L1).toString();
    f.introducedBy = o.value("introducedBy"_L1).toString();
    f.relayedBy = o.value("relayedBy"_L1).toString();
    f.unreachable = o.value("unreachable"_L1).toString();
    f.failedAttempts = o.value("failedAttempts"_L1).toInt();
    return f;
}

FriendRequest FriendRequest::fromJson(const QJsonObject &o)
{
    FriendRequest r;
    r.id = o.value("id"_L1).toString();
    r.fingerprint = o.value("fingerprint"_L1).toString();
    r.name = o.value("name"_L1).toString();
    r.addresses = strings(o, "addresses"_L1);
    r.address = o.value("address"_L1).toString();
    r.receivedAt = time(o, "firstReceivedAt"_L1);
    if (!r.receivedAt.isValid())
        r.receivedAt = time(o, "receivedAt"_L1);
    r.via = o.value("via"_L1).toString();
    r.introduced = o.value("introduced"_L1).toBool();
    r.note = o.value("note"_L1).toString();
    r.message = o.value("message"_L1).toString();
    return r;
}

Suggestion Suggestion::fromJson(const QJsonObject &o)
{
    Suggestion s;
    s.id = o.value("id"_L1).toString();
    s.fingerprint = o.value("fingerprint"_L1).toString();
    s.name = o.value("name"_L1).toString();
    const QJsonArray from = o.value("from"_L1).toArray();
    for (const QJsonValue &v : from) {
        const QJsonObject f = v.toObject();
        s.from.append({f.value("by"_L1).toString(), f.value("note"_L1).toString(), time(f, "receivedAt"_L1)});
    }
    return s;
}

BlockedPeer BlockedPeer::fromJson(const QJsonObject &o)
{
    BlockedPeer b;
    b.id = o.value("id"_L1).toString();
    b.fingerprint = o.value("fingerprint"_L1).toString();
    b.name = o.value("name"_L1).toString();
    b.blockedAt = time(o, "blockedAt"_L1);
    return b;
}

FriendCodeInfo FriendCodeInfo::fromJson(const QJsonObject &o)
{
    FriendCodeInfo i;
    i.id = o.value("id"_L1).toString();
    i.fingerprint = o.value("fingerprint"_L1).toString();
    i.name = o.value("name"_L1).toString();
    i.addresses = strings(o, "addresses"_L1);
    i.createdAt = time(o, "createdAt"_L1);
    i.isSelf = o.value("isSelf"_L1).toBool();
    i.isFriend = o.value("isFriend"_L1).toBool();
    i.isBlocked = o.value("isBlocked"_L1).toBool();
    i.hasRequest = o.value("hasRequest"_L1).toBool();
    return i;
}

bool FriendCodes::looksLikeCode(const QString &text)
{
    return text.contains("relvia1:"_L1, Qt::CaseInsensitive);
}

QString FriendCodes::reachNote(const Identity &identity)
{
    if (identity.isFindingAddress())
        return QCoreApplication::translate("FriendCodes", "Finding your internet address… "
                                                          "Wait a moment before you send this code.");
    // Not only on the own network: a mutual friend passes requests on.
    if (identity.isCodeLocal())
        return QCoreApplication::translate("FriendCodes",
                                           "This code has no internet address where friends can reach you. Right now "
                                           "it only works for people on your own network, or who have a friend in "
                                           "common with you.");
    return {};
}
