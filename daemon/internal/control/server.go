// SPDX-License-Identifier: GPL-3.0-or-later

package control

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"slices"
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
	handshakeTimeout   = 10 * time.Second // TLS handshake on remote sessions
	// A remote session that hasn't authenticated by then is closed.
	unauthenticatedTimeout = 20 * time.Second
	// Remote sessions not yet authenticated: at most this many at once, in
	// all and from one IP address, and lines (pairing, login) of at most
	// this many bytes. Connections beyond the limits are closed at once.
	maxUnauthenticated      = 16
	maxUnauthenticatedPerIP = 4
	maxUnauthenticatedLine  = 16 << 10
)

// errUnauthenticatedLine ends a session that sends a long line before
// authenticating.
var errUnauthenticatedLine = errors.New("line too long for an unauthenticated session")

// CodeUnauthorized is returned for methods that need an authorized session.
const CodeUnauthorized = -32010

// EventsDroppedMethod is the notification a session gets once its queue has
// drained after notifications were dropped for it (see Broadcast). It's sent
// whatever the session subscribed to, with EventsDropped as its params, so
// the client can reload what those topics describe.
const EventsDroppedMethod = "daemon.eventsDropped"

// EventsDropped is the params of daemon.eventsDropped.
type EventsDropped struct {
	Topics []string `json:"topics"` // sorted
}

type method struct {
	h      Handler
	public bool // callable before the session is authorized
}

// Server is a JSON-RPC 2.0 server over newline-delimited streams.
type Server struct {
	log *slog.Logger

	mu       sync.RWMutex
	methods  map[string]method
	sessions map[*Session]struct{}
	nextID   atomic.Uint64

	// Remote sessions not yet authenticated, in all and by IP address, and
	// their limits (the constants above; tests lower them).
	unauthMu       sync.Mutex
	unauthTotal    int
	unauthByIP     map[string]int
	unauthMax      int
	unauthMaxPerIP int
	unauthTimeout  time.Duration

	wg sync.WaitGroup
}

// NewServer creates a server with no methods.
func NewServer(log *slog.Logger) *Server {
	return &Server{
		log:            log,
		methods:        make(map[string]method),
		sessions:       make(map[*Session]struct{}),
		unauthByIP:     make(map[string]int),
		unauthMax:      maxUnauthenticated,
		unauthMaxPerIP: maxUnauthenticatedPerIP,
		unauthTimeout:  unauthenticatedTimeout,
	}
}

// admitUnauthenticated takes an unauthenticated session slot for a remote
// address, or returns false if there's none left. release gives it back;
// calling it more than once is fine.
func (s *Server) admitUnauthenticated(addr string) (release func(), ok bool) {
	ip := addr
	if h, _, err := net.SplitHostPort(addr); err == nil {
		ip = h
	}
	s.unauthMu.Lock()
	defer s.unauthMu.Unlock()
	if s.unauthTotal >= s.unauthMax || s.unauthByIP[ip] >= s.unauthMaxPerIP {
		return nil, false
	}
	s.unauthTotal++
	s.unauthByIP[ip]++
	return sync.OnceFunc(func() {
		s.unauthMu.Lock()
		defer s.unauthMu.Unlock()
		s.unauthTotal--
		if s.unauthByIP[ip]--; s.unauthByIP[ip] == 0 {
			delete(s.unauthByIP, ip)
		}
	}), true
}

// Register adds a method that requires an authorized session (always true
// for local sessions). Registering the same name twice panics.
func (s *Server) Register(name string, h Handler) { s.register(name, h, false) }

// RegisterPublic adds a method that unauthenticated remote sessions may
// call (pairing and login).
func (s *Server) RegisterPublic(name string, h Handler) { s.register(name, h, true) }

func (s *Server) register(name string, h Handler, public bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, dup := s.methods[name]; dup {
		panic("control: duplicate method " + name)
	}
	s.methods[name] = method{h: h, public: public}
}

// CloseSessions closes every session for which match returns true, e.g. all
// sessions of a revoked controller.
func (s *Server) CloseSessions(match func(*Session) bool) {
	s.mu.RLock()
	var victims []*Session
	for sess := range s.sessions {
		if match(sess) {
			victims = append(victims, sess)
		}
	}
	s.mu.RUnlock()
	for _, sess := range victims {
		sess.close()
	}
}

// ServeOptions describe a listener.
type ServeOptions struct {
	// Remote marks connections from the network: they start unauthorized,
	// may only call public methods until authorized, and are closed if they
	// don't authorize in time. Local connections are authorized by the OS
	// (socket permissions / pipe ACL).
	Remote bool
	// Shared marks a local endpoint that several OS users may use (the
	// Windows service's pipe): each session's user is looked up and
	// logged.
	Shared bool
}

// Serve accepts connections on l until ctx is cancelled or l fails. It
// returns nil on cancellation. Use Wait to wait for sessions to finish.
func (s *Server) Serve(ctx context.Context, l net.Listener, opts ServeOptions) error {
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
			s.serveConn(ctx, conn, opts)
		}()
	}
}

// Wait blocks until every session has ended.
func (s *Server) Wait() { s.wg.Wait() }

// Broadcast sends a notification to every session subscribed to the event's
// topic (the part of method before the first '.'). Delivery is best effort:
// a session whose queue is full misses the event, and gets a
// daemon.eventsDropped naming the topic once its queue has drained.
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
	if len(line) > MaxMessageSize {
		// Clients drop the connection over a line this long.
		s.log.Error("notification too large, not sent", "method", method, "bytes", len(line))
		return
	}
	for _, sess := range targets {
		if !sess.enqueue(line, false) && sess.markDropped(topic) {
			s.log.Debug("dropping notifications for slow client", "session", sess.ID, "topic", topic)
		}
	}
}

func (s *Server) serveConn(ctx context.Context, conn net.Conn, opts ServeOptions) {
	remote := opts.Remote
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	sess := &Session{
		ID:         s.nextID.Add(1),
		Remote:     remote,
		RemoteAddr: conn.RemoteAddr().String(),
		conn:       conn,
		out:        make(chan []byte, sessionQueueSize),
		kick:       make(chan struct{}, 1),
		done:       make(chan struct{}),
		topics:     make(map[string]bool),
		authorized: !remote,
	}
	log := s.log.With("session", sess.ID)
	if remote {
		log = log.With("remote", sess.RemoteAddr)
		release, ok := s.admitUnauthenticated(sess.RemoteAddr)
		if !ok {
			log.Debug("too many unauthenticated sessions; connection refused")
			conn.Close()
			return
		}
		defer release()
		sess.onAuthorize = release
		if tc, ok := conn.(*tls.Conn); ok {
			hctx, hcancel := context.WithTimeout(ctx, handshakeTimeout)
			err := tc.HandshakeContext(hctx)
			hcancel()
			if err != nil {
				log.Debug("TLS handshake failed", "err", err)
				conn.Close()
				return
			}
		}
		// Unauthenticated sessions don't get to linger.
		t := time.AfterFunc(s.unauthTimeout, func() {
			if !sess.Authorized() {
				log.Debug("closing unauthenticated session")
				sess.close()
			}
		})
		defer t.Stop()
	}
	s.mu.Lock()
	s.sessions[sess] = struct{}{}
	s.mu.Unlock()
	log.Debug("control session opened")

	defer func() {
		s.mu.Lock()
		delete(s.sessions, sess)
		s.mu.Unlock()
		log.Debug("control session closed")
	}()

	writerDone := make(chan struct{})
	// The writer gets the logger as it is now: the read loop below adds
	// the user to log once it knows it, which would race with a read here.
	go func(log *slog.Logger) {
		defer close(writerDone)
		sess.writeLoop(log)
	}(log)
	stop := context.AfterFunc(ctx, sess.close)
	defer stop()

	var inflight sync.WaitGroup
	sem := make(chan struct{}, maxInFlightPerConn)
	sc := bufio.NewScanner(conn)
	sc.Buffer(make([]byte, 4<<10), MaxMessageSize)
	sc.Split(sess.splitLines)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		if opts.Shared && !opts.Remote && sess.User == "" {
			// Windows lets a pipe server identify its client only once
			// it has read from the pipe.
			user, err := PeerUser(conn)
			if err != nil {
				user = "unknown"
				log.Warn("can't tell which user opened a control session", "err", err)
			}
			sess.User = user
			log = log.With("user", user)
			log.Info("control session opened by a local user")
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
	m, found := s.methods[msg.Method]
	s.mu.RUnlock()
	isNotification := msg.ID == nil

	if !found {
		if !isNotification {
			sess.respond(msg.ID, nil, &Error{Code: CodeMethodNotFound, Message: "method not found: " + msg.Method})
		}
		return
	}
	if !m.public && !sess.Authorized() {
		if !isNotification {
			sess.respond(msg.ID, nil, &Error{Code: CodeUnauthorized, Message: "not authorized"})
		}
		return
	}
	h := m.h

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
	ID         uint64
	Remote     bool   // connected over the network (TLS) rather than locally
	RemoteAddr string // peer address (meaningful for remote sessions)
	// User is the OS user of a local session on a shared endpoint
	// (DOMAIN\name), set once the session has sent its first message.
	User string

	conn      net.Conn
	out       chan []byte
	kick      chan struct{} // wakes the writer to report dropped notifications
	done      chan struct{}
	closeOnce sync.Once

	mu           sync.Mutex
	topics       map[string]bool
	dropped      map[string]bool // topics of notifications dropped since the last report
	authorized   bool
	controllerID string
	onAuthorize  func() // run once, when a remote session authorizes
}

// Authorized reports whether the session may call non-public methods.
func (s *Session) Authorized() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.authorized
}

// Authorize marks a remote session as belonging to a paired controller.
func (s *Session) Authorize(controllerID string) {
	s.mu.Lock()
	s.authorized = true
	s.controllerID = controllerID
	f := s.onAuthorize
	s.onAuthorize = nil
	s.mu.Unlock()
	if f != nil {
		f()
	}
}

// splitLines splits the input into lines like bufio.ScanLines, but allows
// only short lines until the session is authorized.
func (s *Session) splitLines(data []byte, atEOF bool) (int, []byte, error) {
	advance, token, err := bufio.ScanLines(data, atEOF)
	if len(token) > maxUnauthenticatedLine || (advance == 0 && len(data) > maxUnauthenticatedLine) {
		if !s.Authorized() {
			return 0, nil, errUnauthenticatedLine
		}
	}
	return advance, token, err
}

// ControllerID is the paired controller of an authorized remote session
// ("" for local sessions).
func (s *Session) ControllerID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.controllerID
}

// Close ends the session (after flushing queued replies).
func (s *Session) Close() { s.close() }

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
	if len(line) > MaxMessageSize {
		// The client would drop the connection over a line this long,
		// then likely ask again: a reconnect loop. Send an error instead.
		line, err = encodeLine(outResponse{JSONRPC: "2.0", ID: id, Error: &Error{
			Code: CodeInternalError, Message: fmt.Sprintf("result too large (%d bytes)", len(line))}})
		if err != nil {
			return
		}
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

// markDropped records that a notification on topic didn't fit in the queue.
// It reports whether that's the first topic dropped since the last report.
func (s *Session) markDropped(topic string) bool {
	s.mu.Lock()
	first := len(s.dropped) == 0
	if s.dropped == nil {
		s.dropped = make(map[string]bool)
	}
	s.dropped[topic] = true
	s.mu.Unlock()
	select {
	case s.kick <- struct{}{}:
	default:
	}
	return first
}

// takeDropped returns and forgets the topics of dropped notifications.
func (s *Session) takeDropped() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.dropped) == 0 {
		return nil
	}
	out := make([]string, 0, len(s.dropped))
	for t := range s.dropped {
		out = append(out, t)
	}
	clear(s.dropped)
	slices.Sort(out)
	return out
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
	// reportDropped sends daemon.eventsDropped once everything queued
	// before it is written, so the client's reload sees the changes those
	// lines (and the dropped ones) were about.
	reportDropped := func() bool {
		if len(s.out) > 0 {
			return true
		}
		topics := s.takeDropped()
		if topics == nil {
			return true
		}
		line, err := encodeLine(outNotification{JSONRPC: "2.0", Method: EventsDroppedMethod,
			Params: EventsDropped{Topics: topics}})
		return err != nil || write(line)
	}
	defer s.conn.Close()
	for {
		select {
		case b := <-s.out:
			if !write(b) || !reportDropped() {
				s.close()
				return
			}
		case <-s.kick:
			if !reportDropped() {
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

// Sessions returns the currently connected sessions.
func (s *Server) Sessions() []*Session {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]*Session, 0, len(s.sessions))
	for sess := range s.sessions {
		out = append(out, sess)
	}
	return out
}

// DecodeParams unmarshals required params into v, returning an
// InvalidParams error on failure.
func DecodeParams(p json.RawMessage, v any) error {
	if len(p) == 0 || string(p) == "null" {
		return InvalidParams("params required")
	}
	if err := json.Unmarshal(p, v); err != nil {
		return InvalidParams("invalid params: %v", err)
	}
	return nil
}
