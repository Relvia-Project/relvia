// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include <QDateTime>
#include <QJsonObject>
#include <QList>
#include <QString>
#include <QStringList>

// Mirrors of daemon/internal/api friend and identity types.

// identity.get
struct Identity
{
    QString id;
    QString fingerprint;
    QString name;
    QString friendCode;
    QStringList addresses;
    // How far those reach: searching (the daemon is still finding our
    // internet address), local (only our own network) or internet ("" from
    // older daemons).
    QString codeReach;
    QString listenAddress;
    QString listenError;

    bool isValid() const { return !id.isEmpty(); }
    bool isFindingAddress() const { return codeReach == QLatin1String("searching"); }
    bool isCodeLocal() const { return codeReach == QLatin1String("local"); }
    static Identity fromJson(const QJsonObject &o);
};

// identity.import's answer: what a backup holds and what importing it does.
struct IdentityImport
{
    bool needsPassphrase = false; // encrypted, and no passphrase was given
    QString id;
    QString fingerprint;
    QString name;
    QDateTime createdAt;
    int friends = 0;    // in the backup
    int newFriends = 0; // not friends here yet
    int blocked = 0;
    bool same = false;       // the daemon has this identity already
    bool restarting = false; // the daemon restarts to use it

    static IdentityImport fromJson(const QJsonObject &o);
};

// friends.list entry / friend.status event
struct Friend
{
    QString id;
    QString fingerprint;
    QString name;     // the name they chose
    QString nickname; // our local name for them
    QString state;    // offline, connecting, online
    QString address;  // live connection
    QStringList addresses;
    double latencyMs = -1; // < 0: not measured
    QDateTime connectedAt;
    QDateTime lastSeenAt;
    QDateTime addedAt;
    bool requestSent = false;
    // The friend who passed our request on, when our own connection didn't
    // reach them ("" otherwise, and from older daemons).
    QString requestVia;
    // The friend who introduced them to us ("" if none). introducedBy, below,
    // is about the connection instead.
    QString suggestedBy;
    QString lastError;
    QString version; // their Relvia version, while online ("" if unknown)
    // Our copy of their file list.
    qint64 sharedFiles = 0;
    qint64 sharedBytes = 0;
    QString listState; // none, syncing, synced, error
    QString listError;
    QDateTime listSyncedAt;
    // Speed limits for this friend, bytes per second (0: none).
    qint64 uploadLimit = 0;
    qint64 downloadLimit = 0;
    // Their reachability as they last told us: reach is unknown, public,
    // mapped, nat, symmetric or cgnat; reachPort unknown, open, mapped or
    // closed.
    QString reach;
    QString reachPort;
    // How the live connection was made: direct, incoming, lan, introduced
    // (by the friend introducedBy) or relayed (through the friend
    // relayedBy).
    QString via;
    QString introducedBy;
    QString relayedBy;
    // Why a direct connection to them doesn't work ("" if nothing specific).
    QString unreachable;
    int failedAttempts = 0;

    QString displayName() const { return nickname.isEmpty() ? name : nickname; }
    // The nickname followed by the name they chose, "Bobby (Bob)", so a
    // nickname can't be mistaken for their own name. For friend lists and
    // pickers; sentences use displayName().
    QString fullName() const;
    bool isOnline() const { return state == QLatin1String("online"); }
    bool isConnecting() const { return state == QLatin1String("connecting"); }
    static Friend fromJson(const QJsonObject &o);
};

// friends.requests entry
struct FriendRequest
{
    QString id;
    QString fingerprint;
    QString name;
    QStringList addresses;
    QString address; // where the last direct attempt came from ("" if none)
    // When it first arrived; from older daemons, the latest attempt.
    QDateTime receivedAt;
    // The friend who passed the request on, when it came through one ("" if
    // it came directly, and from older daemons).
    QString via;
    // Whether that friend introduced us to them, rather than just passing on
    // their request, and what they wrote about it; and what the requester
    // wrote.
    bool introduced = false;
    QString note;
    QString message;

    // Their name, or who they are if they gave none.
    QString displayName() const { return name.isEmpty() ? fingerprint : name; }
    static FriendRequest fromJson(const QJsonObject &o);
};

// friends.suggestions entry: someone our friends want to introduce us to
struct Suggestion
{
    struct From
    {
        QString by; // the friend's ID
        QString note;
        QDateTime receivedAt;
    };

    QString id;
    QString fingerprint;
    QString name;
    QList<From> from; // newest first

    QString displayName() const { return name.isEmpty() ? fingerprint : name; }
    static Suggestion fromJson(const QJsonObject &o);
};

// friends.blocked entry
struct BlockedPeer
{
    QString id;
    QString fingerprint;
    QString name;
    QDateTime blockedAt;

    static BlockedPeer fromJson(const QJsonObject &o);
};

// friends.parseCode
struct FriendCodeInfo
{
    QString id;
    QString fingerprint;
    QString name;
    QStringList addresses;
    QDateTime createdAt;
    bool isSelf = false;
    bool isFriend = false;
    bool isBlocked = false;
    bool hasRequest = false;

    static FriendCodeInfo fromJson(const QJsonObject &o);
};

namespace FriendCodes {
// True if the text contains something that looks like a friend code, so the
// UI can tell "nothing pasted yet" from "damaged code".
bool looksLikeCode(const QString &text);
// What to tell the user, next to their own code, about where it works ("" if
// there's nothing to say).
QString reachNote(const Identity &identity);
} // namespace FriendCodes
