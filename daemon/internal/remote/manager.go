// SPDX-License-Identifier: GPL-3.0-or-later

package remote

import (
	"context"
	"crypto/subtle"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/api"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/control"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/store"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/tlsutil"
)

// DefaultListen is the default remote control address (all interfaces).
const DefaultListen = ":47531"

const (
	settingEnabled = "remote.enabled"
	settingListen  = "remote.listen"

	failurePause   = time.Second // slows down guessing on each failure
	maxNameLen     = 64
	revokeDelay    = 200 * time.Millisecond // lets the revoke reply reach its caller
	loginFailMax   = 10
	loginFailReset = 5 * time.Minute
)

// Options configure a Manager.
type Options struct {
	Log    *slog.Logger
	Store  *store.Store
	Server *control.Server
	Cert   tls.Certificate
	// ForcedListen, if set (--remote-listen / RELVIA_REMOTE_LISTEN), enables
	// the listener on that address and locks the configuration.
	ForcedListen string
}

// Manager runs the remote control listener and serves pairing, login and
// controller management.
type Manager struct {
	opts        Options
	fingerprint []byte
	codes       *Codes
	logins      *failureLimiter

	// cfgMu serializes Start, Stop and configure; mu guards the fields and is
	// released briefly while waiting for a listener to stop.
	cfgMu    sync.Mutex
	mu       sync.Mutex
	ctx      context.Context // daemon lifetime
	enabled  bool
	listen   string
	listener net.Listener
	stop     context.CancelFunc
	served   chan struct{}
	lastErr  string
}

// New creates a manager; call Register, then Start.
func New(opts Options) *Manager {
	return &Manager{
		opts:        opts,
		fingerprint: tlsutil.Fingerprint(opts.Cert),
		codes:       NewCodes(),
		logins:      newFailureLimiter(loginFailMax, loginFailReset),
		listen:      DefaultListen,
	}
}

// Start loads the saved configuration and starts the listener if enabled.
// A listener that fails to start is reported in remote.status, not fatal.
func (m *Manager) Start(ctx context.Context) error {
	m.cfgMu.Lock()
	defer m.cfgMu.Unlock()
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ctx = ctx
	if m.opts.ForcedListen != "" {
		m.enabled, m.listen = true, m.opts.ForcedListen
	} else {
		if v, ok, err := m.opts.Store.Setting(ctx, settingEnabled); err != nil {
			return err
		} else if ok {
			m.enabled = v == "true"
		}
		if v, ok, err := m.opts.Store.Setting(ctx, settingListen); err != nil {
			return err
		} else if ok && v != "" {
			m.listen = v
		}
	}
	if m.enabled {
		if err := m.startLocked(); err != nil {
			m.opts.Log.Error("remote control listener failed", "listen", m.listen, "err", err)
		}
	}
	return nil
}

// Stop shuts the listener down and waits for it.
func (m *Manager) Stop() {
	m.cfgMu.Lock()
	defer m.cfgMu.Unlock()
	m.mu.Lock()
	defer m.mu.Unlock()
	m.stopLocked()
}

func (m *Manager) startLocked() error {
	l, err := control.ListenTLS(m.listen, m.opts.Cert)
	if err != nil {
		m.lastErr = err.Error()
		return err
	}
	m.lastErr = ""
	ctx, cancel := context.WithCancel(m.ctx)
	served := make(chan struct{})
	m.listener, m.stop, m.served = l, cancel, served
	addr := l.Addr().String()
	if !isLoopback(addr) && !isPrivate(addr) {
		m.opts.Log.Warn("remote control is listening on a public address; prefer a VPN", "address", addr)
	}
	m.opts.Log.Info("remote control listening", "address", addr,
		"fingerprint", tlsutil.FormatFingerprint(m.fingerprint))
	go func() {
		defer close(served)
		if err := m.opts.Server.Serve(ctx, l, control.ServeOptions{Remote: true}); err != nil {
			m.opts.Log.Error("remote control listener stopped", "err", err)
			m.mu.Lock()
			m.lastErr = err.Error()
			m.mu.Unlock()
		}
	}()
	return nil
}

func (m *Manager) stopLocked() {
	if m.listener == nil {
		return
	}
	m.stop()
	served := m.served
	m.listener, m.stop, m.served = nil, nil, nil
	// Serve closes the listener on cancel; wait for the accept loop to end
	// (without holding up on sessions, which are closed separately).
	m.mu.Unlock()
	<-served
	m.mu.Lock()
	m.opts.Server.CloseSessions(func(s *control.Session) bool { return s.Remote })
}

// Register adds the remote control methods to the server.
func (m *Manager) Register(srv *control.Server) {
	srv.RegisterPublic("pair.prove", m.pairProve)
	srv.RegisterPublic("auth.login", m.login)
	srv.Register("remote.status", func(context.Context, *control.Session, json.RawMessage) (any, error) {
		return m.status(), nil
	})
	srv.Register("remote.configure", m.configure)
	srv.Register("remote.createPairingCode", m.createPairingCode)
	srv.Register("controllers.list", m.listControllers)
	srv.Register("controllers.revoke", m.revokeController)
	srv.Register("controllers.rename", m.renameController)
}

func (m *Manager) status() api.RemoteStatus {
	m.mu.Lock()
	defer m.mu.Unlock()
	st := api.RemoteStatus{
		Enabled:              m.enabled,
		Listen:               m.listen,
		Listening:            m.listener != nil,
		Error:                m.lastErr,
		ManagedByCommandLine: m.opts.ForcedListen != "",
		Fingerprint:          tlsutil.FormatFingerprint(m.fingerprint),
		ActivePairingCodes:   m.codes.Active(),
	}
	if m.listener != nil {
		st.Address = m.listener.Addr().String()
	}
	return st
}

func (m *Manager) configure(ctx context.Context, _ *control.Session, p json.RawMessage) (any, error) {
	var req api.RemoteConfigureParams
	if err := control.DecodeParams(p, &req); err != nil {
		return nil, err
	}
	if m.opts.ForcedListen != "" {
		return nil, &control.Error{Code: control.CodeInvalidRequest,
			Message: "remote control is managed by the daemon's command line (--remote-listen)"}
	}
	m.cfgMu.Lock()
	defer m.cfgMu.Unlock()
	listen := strings.TrimSpace(req.Listen)
	if listen == "" {
		listen = DefaultListen
	}
	if err := validateListen(listen); err != nil {
		return nil, control.InvalidParams("%v", err)
	}

	m.mu.Lock()
	prevEnabled, prevListen := m.enabled, m.listen
	changed := req.Enabled != m.enabled || listen != m.listen || (req.Enabled && m.listener == nil)
	if changed {
		m.stopLocked()
		m.enabled, m.listen = req.Enabled, listen
		if req.Enabled {
			if err := m.startLocked(); err != nil {
				// Restore the previous working state.
				m.enabled, m.listen = prevEnabled, prevListen
				if prevEnabled {
					_ = m.startLocked()
				}
				m.mu.Unlock()
				return nil, &control.Error{Code: control.CodeInvalidParams, Message: err.Error()}
			}
		} else {
			m.lastErr = ""
		}
	}
	m.mu.Unlock()

	if err := m.opts.Store.SetSetting(ctx, settingEnabled, strconv.FormatBool(req.Enabled)); err != nil {
		return nil, err
	}
	if err := m.opts.Store.SetSetting(ctx, settingListen, listen); err != nil {
		return nil, err
	}
	m.opts.Server.Broadcast("remote.statusChanged", nil)
	return m.status(), nil
}

func (m *Manager) createPairingCode(_ context.Context, s *control.Session, _ json.RawMessage) (any, error) {
	code, exp := m.codes.Create()
	m.opts.Log.Info("pairing code created", "session", s.ID, "expires", exp.Format(time.RFC3339))
	m.mu.Lock()
	listening := m.listener != nil
	m.mu.Unlock()
	m.opts.Server.Broadcast("remote.statusChanged", nil)
	return api.PairingCode{Code: code, ExpiresAt: exp.UTC().Truncate(time.Second), Listening: listening}, nil
}

func (m *Manager) pairProve(ctx context.Context, s *control.Session, p json.RawMessage) (any, error) {
	if !s.Remote {
		return nil, &control.Error{Code: control.CodeInvalidRequest, Message: "pairing is only used by remote connections"}
	}
	if s.Authorized() {
		return nil, &control.Error{Code: control.CodeInvalidRequest, Message: "session is already authorized"}
	}
	var req api.PairProveParams
	if err := control.DecodeParams(p, &req); err != nil {
		return nil, err
	}
	proof, err := base64.StdEncoding.DecodeString(req.Proof)
	if err != nil {
		return nil, control.InvalidParams("proof is not base64")
	}

	from := s.RemoteAddr
	if host, _, err := net.SplitHostPort(from); err == nil {
		from = host
	}
	code, ok, revokedBy := m.codes.Redeem(proof, m.fingerprint, from)
	if !ok {
		m.opts.Log.Warn("pairing attempt failed", "remote", s.RemoteAddr)
		if revokedBy != nil {
			var sources []string
			for _, f := range revokedBy {
				sources = append(sources, fmt.Sprintf("%s (%d)", f.Addr, f.Attempts))
			}
			m.opts.Log.Warn("too many failed pairing attempts; all pairing codes revoked",
				"from", strings.Join(sources, ", "))
		}
		time.Sleep(failurePause)
		// One attempt per connection.
		time.AfterFunc(revokeDelay, s.Close)
		return nil, &control.Error{Code: control.CodeUnauthorized,
			Message: "the pairing code is wrong or has expired"}
	}

	token, hash := NewToken()
	c := store.Controller{
		ID:         NewControllerID(),
		Name:       cleanName(req.Name),
		TokenHash:  hash,
		CreatedAt:  time.Now().UTC(),
		LastSeenAt: time.Now().UTC(),
		LastAddr:   s.RemoteAddr,
	}
	if err := m.opts.Store.AddController(ctx, c); err != nil {
		return nil, err
	}
	s.Authorize(c.ID)
	m.opts.Log.Info("controller paired", "id", c.ID, "name", c.Name, "remote", s.RemoteAddr)
	m.opts.Server.Broadcast("remote.controllersChanged", nil)
	m.opts.Server.Broadcast("remote.statusChanged", nil)
	return api.PairProveResult{
		ControllerID: c.ID,
		Token:        token,
		DaemonProof:  base64.StdEncoding.EncodeToString(DaemonProof(code, m.fingerprint)),
	}, nil
}

func (m *Manager) login(ctx context.Context, s *control.Session, p json.RawMessage) (any, error) {
	if !s.Remote {
		return nil, &control.Error{Code: control.CodeInvalidRequest, Message: "login is only used by remote connections"}
	}
	var req api.LoginParams
	if err := control.DecodeParams(p, &req); err != nil {
		return nil, err
	}
	if m.logins.Blocked(s.RemoteAddr) {
		return nil, &control.Error{Code: control.CodeUnauthorized,
			Message: "too many failed attempts from this address; try again later"}
	}
	c, err := m.opts.Store.Controller(ctx, req.ControllerID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	if err != nil || subtle.ConstantTimeCompare(c.TokenHash, HashToken(req.Token)) != 1 {
		m.logins.Fail(s.RemoteAddr)
		m.opts.Log.Warn("controller login failed", "controller", req.ControllerID, "remote", s.RemoteAddr)
		time.Sleep(failurePause)
		return nil, &control.Error{Code: control.CodeUnauthorized,
			Message: "this computer is not paired with the daemon (it may have been revoked)"}
	}
	s.Authorize(c.ID)
	if err := m.opts.Store.TouchController(ctx, c.ID, s.RemoteAddr, time.Now()); err != nil {
		m.opts.Log.Warn("record controller login", "err", err)
	}
	m.opts.Log.Info("controller connected", "id", c.ID, "name", c.Name, "remote", s.RemoteAddr)
	m.opts.Server.Broadcast("remote.controllersChanged", nil)
	return true, nil
}

func (m *Manager) listControllers(ctx context.Context, s *control.Session, _ json.RawMessage) (any, error) {
	list, err := m.opts.Store.Controllers(ctx)
	if err != nil {
		return nil, err
	}
	connected := map[string]bool{}
	for _, sess := range m.opts.Server.Sessions() {
		if id := sess.ControllerID(); id != "" {
			connected[id] = true
		}
	}
	out := make([]api.Controller, 0, len(list))
	for _, c := range list {
		ac := api.Controller{
			ID:        c.ID,
			Name:      c.Name,
			CreatedAt: c.CreatedAt,
			LastAddr:  c.LastAddr,
			Connected: connected[c.ID],
			Current:   c.ID == s.ControllerID(),
		}
		if !c.LastSeenAt.IsZero() {
			t := c.LastSeenAt
			ac.LastSeenAt = &t
		}
		out = append(out, ac)
	}
	return out, nil
}

func (m *Manager) revokeController(ctx context.Context, s *control.Session, p json.RawMessage) (any, error) {
	var req api.ControllerIDParams
	if err := control.DecodeParams(p, &req); err != nil {
		return nil, err
	}
	if err := m.opts.Store.DeleteController(ctx, req.ID); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, control.InvalidParams("no controller with id %q", req.ID)
		}
		return nil, err
	}
	m.opts.Log.Info("controller revoked", "id", req.ID, "by", s.ID)
	// Delay so that a controller revoking itself still gets the reply.
	time.AfterFunc(revokeDelay, func() {
		m.opts.Server.CloseSessions(func(sess *control.Session) bool { return sess.ControllerID() == req.ID })
	})
	m.opts.Server.Broadcast("remote.controllersChanged", nil)
	return true, nil
}

func (m *Manager) renameController(ctx context.Context, _ *control.Session, p json.RawMessage) (any, error) {
	var req api.ControllerRenameParams
	if err := control.DecodeParams(p, &req); err != nil {
		return nil, err
	}
	if err := m.opts.Store.RenameController(ctx, req.ID, cleanName(req.Name)); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, control.InvalidParams("no controller with id %q", req.ID)
		}
		return nil, err
	}
	m.opts.Server.Broadcast("remote.controllersChanged", nil)
	return true, nil
}

func cleanName(s string) string {
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, strings.TrimSpace(s))
	for len(s) > maxNameLen || !utf8.ValidString(s) {
		_, size := utf8.DecodeLastRuneInString(s)
		s = s[:len(s)-size]
	}
	if s == "" {
		return "Unnamed computer"
	}
	return s
}

func validateListen(addr string) error {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("listen address %q: %v (expected host:port, e.g. :47531)", addr, err)
	}
	if n, err := strconv.Atoi(port); err != nil || n < 0 || n > 65535 {
		return fmt.Errorf("listen address %q: invalid port", addr)
	}
	if host != "" && net.ParseIP(host) == nil {
		return fmt.Errorf("listen address %q: host must be an IP address or empty", addr)
	}
	return nil
}

func addrIP(addr string) net.IP {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return nil
	}
	return net.ParseIP(host)
}

func isLoopback(addr string) bool {
	ip := addrIP(addr)
	return ip != nil && ip.IsLoopback()
}

func isPrivate(addr string) bool {
	ip := addrIP(addr)
	// Unspecified (0.0.0.0 / ::) is "all interfaces": typical for a NAS on a
	// LAN, not worth a warning.
	return ip != nil && (ip.IsPrivate() || ip.IsUnspecified() || ip.IsLinkLocalUnicast())
}
