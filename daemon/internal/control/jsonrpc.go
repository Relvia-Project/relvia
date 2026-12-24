// SPDX-License-Identifier: GPL-3.0-or-later

// Package control implements the daemon's JSON-RPC 2.0 control API: a
// newline-delimited JSON-RPC server, a matching client, and the local
// transports (named pipe on Windows, Unix socket elsewhere).
package control

import (
	"encoding/json"
	"fmt"
)

// MaxMessageSize bounds a single JSON-RPC line in either direction.
const MaxMessageSize = 8 << 20

// Standard JSON-RPC 2.0 error codes, plus application codes (-32000..-32099).
const (
	CodeParseError     = -32700
	CodeInvalidRequest = -32600
	CodeMethodNotFound = -32601
	CodeInvalidParams  = -32602
	CodeInternalError  = -32603

	CodeConnectionLost = -32000 // client side: the connection closed mid-call
	CodeNotFound       = -32011 // the friend, request or other object doesn't exist
	CodeNotReady       = -32012 // the answer is still being calculated: ask again
)

// Error is a JSON-RPC error object. Handlers return it to control the code
// sent to the client; any other error becomes CodeInternalError.
type Error struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

func (e *Error) Error() string { return fmt.Sprintf("rpc error %d: %s", e.Code, e.Message) }

// InvalidParams returns a CodeInvalidParams error.
func InvalidParams(format string, args ...any) *Error {
	return &Error{Code: CodeInvalidParams, Message: fmt.Sprintf(format, args...)}
}

// message is the union of request, response and notification, used when the
// kind isn't known yet.
type message struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *Error          `json:"error,omitempty"`
}

type outRequest struct {
	JSONRPC string `json:"jsonrpc"`
	ID      uint64 `json:"id"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

type outResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	// A successful nil result marshals to "null", which is non-empty, so it
	// is still emitted as required by the spec.
	Result json.RawMessage `json:"result,omitempty"`
	Error  *Error          `json:"error,omitempty"`
}

type outNotification struct {
	JSONRPC string `json:"jsonrpc"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

var nullID = json.RawMessage("null")

// encodeLine marshals v and appends the line terminator.
func encodeLine(v any) ([]byte, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}
