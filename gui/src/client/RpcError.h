// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include <QJsonValue>
#include <QString>

// A JSON-RPC error, either returned by the daemon or produced locally
// (connection lost, timeout).
struct RpcError
{
    enum Code : int {
        ParseError = -32700,
        InvalidRequest = -32600,
        MethodNotFound = -32601,
        InvalidParams = -32602,
        InternalError = -32603,

        NotReady = -32012, // still being calculated: ask again

        // Client-side codes.
        ConnectionLost = -32000,
        Timeout = -32001,
    };

    int code = 0;
    QString message;
    QJsonValue data;
};
