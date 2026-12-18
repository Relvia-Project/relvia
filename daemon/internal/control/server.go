// SPDX-License-Identifier: GPL-3.0-or-later

package control

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Handler serves one method. params is the raw "params" value (may be nil).
// The returned value is marshalled as the result.
type Handler func(ctx context.Context, sess *Session, params json.RawMessage) (any, error)

const (
	sessionQueueSize   = 256              // outbound messages buffered per session
	maxInFlightPerConn = 32               // concurrently executing requests per session
	writeTimeout       = 30 * time.Second // a client that stops reading is dropped
)

// Server is a JSON-RPC 2.0 server over newline-delimited streams.
type Server struct {
	log *slog.Logger

	mu       sync.RWMutex
	methods  map[string]Handler
	sessions map[*Session]struct{}
	nextID   atomic.Uint64

	wg sync.WaitGroup
}

// NewServer creates a server with no methods.
func NewServer(log *slog.Logger) *Server {
	return &Server{
		log:      log,
		methods:  make(map[string]Handler),
		sessions: make(map[*Session]struct{}),
	}
}

// Register adds a method. Registering the same name twice panics.
func (s *Server) Register(method string, h Handler) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, dup := s.methods[method]; dup {
		panic("control: duplicate method " + method)
	}
	s.methods[method] = h
}

// Serve accepts connections on l until ctx is cancelled or l fails. It
// returns nil on cancellation. Use Wait to wait for sessions to finish.
func (s *Server) Serve(ctx context.Context, l net.Listener) error {
	stop := context.AfterFunc(ctx, func() { l.Close() })
	defer stop()
	for {
		conn, err := l.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			s.serveConn(ctx, conn)
		}()
	}
}

// Wait blocks until every session has ended.
func (s *Server) Wait() { s.wg.Wait() }

// Broadcast sends a notification to every session subscribed to the event's
// topic (the part of method before the first '.'). Delivery is best effort:
// a session whose queue is full misses the event.
func (s *Server) Broadcast(method string, params any) {
	topic, _, _ := strings.Cut(method, ".")
	s.mu.RLock()
	var targets []*Session
	for sess := range s.sessions {
		if sess.Subscribed(topic) {
			targets = append(targets, sess)
		}
	}
	s.mu.RUnlock()
	if len(targets) == 0 {
		return
	}
	line, err := encodeLine(outNotification{JSONRPC: "2.0", Method: method, Params: params})
	if err != nil {
		s.log.Error("encode notification", "method", method, "err", err)
		return
	}
	for _, sess := range targets {
		if !sess.enqueue(line, false) {
			s.log.Debug("dropped notification for slow client", "session", sess.ID, "method", method)
		}
	}
}

func (s *Server) serveConn(ctx context.Context, conn net.Conn) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	sess := &Session{
		ID:     s.nextID.Add(1),
		conn:   conn,
		out:    make(chan []byte, sessionQueueSize),
		done:   make(chan struct{}),
		topics: make(map[string]bool),
	}
	s.mu.Lock()
	s.sessions[sess] = struct{}{}
	s.mu.Unlock()
	log := s.log.With("session", sess.ID)
	log.Debug("control session opened")

	defer func() {
		s.mu.Lock()
		delete(s.sessions, sess)
		s.mu.Unlock()
		log.Debug("control session closed")
	}()

	writerDone := make(chan struct{})
	go func() {
		defer close(writerDone)
		sess.writeLoop(log)
	}()
	stop := context.AfterFunc(ctx, sess.close)
	defer stop()

	var inflight sync.WaitGroup
	sem := make(chan struct{}, maxInFlightPerConn)
	sc := bufio.NewScanner(conn)
	sc.Buffer(make([]byte, 64<<10), MaxMessageSize)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var msg message
		if err := json.Unmarshal(line, &msg); err != nil {
			code := CodeParseError
			if len(line) > 0 && line[0] == '[' {
				code = CodeInvalidRequest // batches are not supported
			}
			sess.respond(nullID, nil, &Error{Code: code, Message: "invalid JSON-RPC message"})
			continue
		}
		if msg.JSONRPC != "2.0" || msg.Method == "" {
			id := msg.ID
			if id == nil {
				id = nullID
			}
			sess.respond(id, nil, &Error{Code: CodeInvalidRequest, Message: "not a JSON-RPC 2.0 request"})
			continue
		}
		select {
		case sem <- struct{}{}:
		case <-sess.done:
		}
		if sess.isClosed() {
			break
		}
		inflight.Add(1)
		go func(msg message) {
			defer func() { <-sem; inflight.Done() }()
			s.dispatch(ctx, sess, log, msg)
		}(msg)
	}
	if err := sc.Err(); err != nil && !sess.isClosed() && !errors.Is(err, net.ErrClosed) {
		log.Debug("control session read error", "err", err)
	}
	// Let in-flight requests finish (their ctx is cancelled below if the
	// server is stopping), then flush and close.
	inflight.Wait()
	sess.close()
	<-writerDone
}

func (s *Server) dispatch(ctx context.Context, sess *Session, log *slog.Logger, msg message) {
	s.mu.RLock()
	h := s.methods[msg.Method]
	s.mu.RUnlock()
	isNotification := msg.ID == nil

	if h == nil {
		if !isNotification {
			sess.respond(msg.ID, nil, &Error{Code: CodeMethodNotFound, Message: "method not found: " + msg.Method})
		}
		return
	}

	result, err := func() (res any, err error) {
		defer func() {
			if r := recover(); r != nil {
				log.Error("panic in control handler", "method", msg.Method, "panic", r)
				err = &Error{Code: CodeInternalError, Message: "internal error"}
			}
		}()
		return h(ctx, sess, msg.Params)
	}()
	if isNotification {
		return
	}
	if err != nil {
		var rpcErr *Error
		if !errors.As(err, &rpcErr) {
			rpcErr = &Error{Code: CodeInternalError, Message: err.Error()}
		}
		sess.respond(msg.ID, nil, rpcErr)
		return
	}
	raw, err := json.Marshal(result)
	if err != nil {
		log.Error("encode result", "method", msg.Method, "err", err)
		sess.respond(msg.ID, nil, &Error{Code: CodeInternalError, Message: "could not encode result"})
		return
	}
	sess.respond(msg.ID, raw, nil)
}

// Session is one connected control client.
type Session struct {
	ID uint64

	conn      net.Conn
	out       chan []byte
	done      chan struct{}
	closeOnce sync.Once

	mu     sync.Mutex
	topics map[string]bool
}

// Subscribe adds event topics ("*" means all) and returns the current set.
func (s *Session) Subscribe(topics []string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, t := range topics {
		s.topics[t] = true
	}
	return s.topicsLocked()
}

// Unsubscribe removes event topics and returns the current set.
func (s *Session) Unsubscribe(topics []string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, t := range topics {
		delete(s.topics, t)
	}
	return s.topicsLocked()
}

func (s *Session) topicsLocked() []string {
	out := make([]string, 0, len(s.topics))
	for t := range s.topics {
		out = append(out, t)
	}
	return out
}

// Subscribed reports whether events on topic should be sent.
func (s *Session) Subscribed(topic string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.topics["*"] || s.topics[topic]
}

func (s *Session) respond(id json.RawMessage, result json.RawMessage, rpcErr *Error) {
	line, err := encodeLine(outResponse{JSONRPC: "2.0", ID: id, Result: result, Error: rpcErr})
	if err != nil {
		return
	}
	s.enqueue(line, true)
}

// enqueue queues a line for the writer. Responses block (bounded by the
// session closing); notifications are dropped if the queue is full.
func (s *Session) enqueue(line []byte, block bool) bool {
	if s.isClosed() {
		return false
	}
	if block {
		select {
		case s.out <- line:
			return true
		case <-s.done:
			return false
		}
	}
	select {
	case s.out <- line:
		return true
	default:
		return false
	}
}

func (s *Session) writeLoop(log *slog.Logger) {
	write := func(b []byte) bool {
		_ = s.conn.SetWriteDeadline(time.Now().Add(writeTimeout))
		if _, err := s.conn.Write(b); err != nil {
			log.Debug("control session write failed", "err", err)
			return false
		}
		return true
	}
	defer s.conn.Close()
	for {
		select {
		case b := <-s.out:
			if !write(b) {
				s.close()
				return
			}
		case <-s.done:
			// Flush what's already queued (e.g. the reply to daemon.shutdown).
			for {
				select {
				case b := <-s.out:
					if !write(b) {
						return
					}
				default:
					return
				}
			}
		}
	}
}

func (s *Session) close() {
	s.closeOnce.Do(func() {
		close(s.done)
		// Unblock the reader; the writer closes the conn after flushing.
		_ = s.conn.SetReadDeadline(time.Now())
	})
}

func (s *Session) isClosed() bool {
	select {
	case <-s.done:
		return true
	default:
		return false
	}
}
