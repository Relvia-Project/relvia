// SPDX-License-Identifier: GPL-3.0-or-later

// Package peer runs the friend-to-friend network: a QUIC endpoint whose TLS
// layer accepts only pinned friend keys, the control stream (hello, ping,
// profile updates), reconnecting to friends, and friend requests.
package peer

import (
	"context"
	"crypto/ed25519"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/quic-go/quic-go"
	"golang.org/x/time/rate"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/identity"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/portmap"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/store"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/stun"
	"git.drakia.xyz/Relvia/relvia/daemon/proto"
)

const (
	// ALPN identifies the protocol; new capabilities go in Hello.features.
	ALPN = "relvia/1"
	// ProtocolVersion is sent in Hello.
	ProtocolVersion = 1
	// DefaultListen is the default peer port (UDP, all interfaces).
	DefaultListen = ":47530"

	helloTimeout = 10 * time.Second
	dialTimeout  = 10 * time.Second
	dialStagger  = 250 * time.Millisecond
	// maxNameAddrs caps how many addresses of one DNS name are tried.
	maxNameAddrs = 4
	backoffMin   = 2 * time.Second
	backoffMax   = 5 * time.Minute
	// Friends who have been away for longAway are tried less often: each
	// attempt sends about 15 KB to every address we know, which adds up
	// for someone who may never come back. When they do, they dial us too.
	longAway       = 24 * time.Hour
	backoffMaxAway = 30 * time.Minute
	// After a friend recorded our connection as a friend request, retry
	// now and then: they connect to us once they accept if they can, but
	// behind NAT only our retry gets through. Each retry just refreshes the
	// request, and the receiver rate-limits them. The longer it goes
	// unanswered, the longer the pause, up to requestRetryMax.
	requestRetry    = time.Minute
	requestRetryMax = 15 * time.Minute

	requestBurst    = 10
	requestInterval = 6 * time.Second
)

// Close codes sent with CONNECTION_CLOSE.
const (
	codeNormal          quic.ApplicationErrorCode = 0
	codeDuplicate       quic.ApplicationErrorCode = 1 // another connection to the same peer won
	codeRequestRecorded quic.ApplicationErrorCode = 2 // not friends yet; saved as a friend request
	codeNotFriends      quic.ApplicationErrorCode = 3
	codeProtocol        quic.ApplicationErrorCode = 4
	codeShutdown        quic.ApplicationErrorCode = 5
	codeIncompatible    quic.ApplicationErrorCode = 6 // their protocol version is newer than ours
)

// streamRefused resets a stream nobody handles.
const streamRefused quic.StreamErrorCode = 1

var (
	errDuplicate       = errors.New("duplicate connection")
	errRequestRecorded = errors.New("waiting for them to accept your friend request")
	errNotFriends      = errors.New("not friends")
	errRefused         = errors.New("they refused the connection (they may not have added you yet, or don't accept friend requests)")
	errOlderPeer       = errors.New("they run an older Relvia that can't talk to this one; they need to update")
	errNoAddresses     = errors.New("no known address")

	// ErrSelf is returned when adding our own code.
	ErrSelf = errors.New("that is your own friend code")
	// ErrExists is returned when adding someone who is already a friend.
	ErrExists = errors.New("already a friend")
	// ErrNotFound is returned for an unknown friend or request.
	ErrNotFound = errors.New("no such friend or request")
)

// State is a friend's connection state.
type State string

const (
	Offline    State = "offline"
	Connecting State = "connecting"
	Online     State = "online"
)

// EventKind says what changed.
type EventKind int

const (
	FriendChanged       EventKind = iota // a friend's state or profile
	FriendsChanged                       // friends were added, removed or blocked
	RequestsChanged                      // a friend request arrived or was handled
	BlockedChanged                       // the deny list changed
	SessionStarted                       // a friend connected (sent after FriendChanged)
	SessionEnded                         // a friend's connection ended
	ReachabilityChanged                  // our reachability, addresses or network settings
	SuggestionsChanged                   // friends suggested people, or that was handled
)

// Event reports a change to the daemon (which forwards it to the GUI).
type Event struct {
	Kind EventKind
	ID   identity.PeerID
}

// Options configure a Manager.
type Options struct {
	Log      *slog.Logger
	Identity *identity.Identity
	Store    *store.Store
	// Listen is the UDP address for incoming and outgoing connections.
	Listen string
	// Addresses are added to the friend code before the detected ones,
	// e.g. a DDNS name or a forwarded public address.
	Addresses      []string
	Name           string
	AcceptRequests bool
	// OnEvent is called (never with internal locks held) when something
	// changes.
	OnEvent func(Event)
	// Features are added to Hello, telling friends what we support.
	Features []string
	// Version is our software version, sent in Hello for display.
	Version string
	// OnMessage receives control-stream messages the manager doesn't
	// handle itself. It runs on the session's reader and must not block.
	OnMessage func(peer identity.PeerID, env *pb.Envelope)
	// OnStream serves a stream a friend opened, given its first frame. It
	// owns the stream and runs on its own goroutine.
	OnStream func(peer identity.PeerID, first *pb.Envelope, st *quic.Stream)

	// PortMapping asks the router to forward the peer port (UPnP, PCP,
	// NAT-PMP). Never done for a loopback listen address.
	PortMapping bool
	// LANDiscovery finds friends on the local network by multicast
	// beacons. Never done for a loopback listen address.
	LANDiscovery bool
	// LANPort is the discovery port (0: DefaultLANPort).
	LANPort int
	// Introductions lets mutual friends introduce us, and us them.
	Introductions bool
	// STUN asks public STUN servers where they see the peer socket.
	// STUNServers are the ones asked (nil: DefaultSTUNServers). From a
	// loopback listen address only loopback servers are asked.
	STUN        bool
	STUNServers []string
	// Relay relays connections between friends who can't reach each other
	// otherwise, within RelayLimit bytes per second over all of them (0: no
	// cap).
	Relay      bool
	RelayLimit int64
	// Relayed, if set, is told of the bytes relayed between friends as they
	// pass, each counted once. It must not block.
	Relayed func(n int)
	// PortMap adjusts port mapping (tests); Port and OnChange are set by
	// the manager.
	PortMap portmap.Options

	// For tests: which addresses count as public, and our interface
	// addresses.
	isPublic   func(netip.Addr) bool
	localAddrs func() []localAddr
	// canDial, in tests, refuses direct dials to some addresses.
	canDial func(netip.AddrPort) bool
	// lookupIP, in tests, resolves DNS names instead of the system.
	lookupIP func(ctx context.Context, host string) ([]netip.Addr, error)
	// protocolVersion, in tests, replaces ProtocolVersion in our Hello.
	protocolVersion uint32
	// withoutFeatures, in tests, leaves these out of our Hello, as an
	// older version would.
	withoutFeatures []string
}

// FriendStatus is a friend with their live connection state.
type FriendStatus struct {
	store.Friend
	State       State
	Address     string // remote address of the live connection
	ConnectedAt time.Time
	RTT         time.Duration
	// Via says how the live connection was made: "direct", "incoming",
	// "lan", "introduced" (by IntroducedBy) or "relayed" (by RelayedBy).
	Via          string
	IntroducedBy identity.PeerID
	RelayedBy    identity.PeerID
	// RequestSent means our last attempt reached them but they haven't
	// added us yet: it was recorded as a friend request. RequestVia is the
	// friend who passed it on, when it got there through one (zero when
	// our own connection reached them).
	RequestSent bool
	RequestVia  identity.PeerID
	LastError   string
	// Version is their software version, while connected ("" if they
	// don't send it).
	Version string
	// Their reachability, as they last told us.
	Reach     Class
	ReachPort PortState
	// Unreachable explains, for a friend we can't reach, why a direct
	// connection doesn't work ("" when there's nothing specific to say).
	Unreachable string
}

type friend struct {
	rec         store.Friend
	sess        *session
	dialing     bool
	requestSent bool
	requestVia  identity.PeerID
	lastErr     string
	// incompatible: lastErr is that they speak a newer protocol, so they
	// were reached and there's no reachability to explain.
	incompatible bool
	wake         chan struct{}
	stop         context.CancelFunc

	// LAN discovery: where a beacon from them came from.
	lanAddr netip.AddrPort
	lanAt   time.Time
	// Introductions: our last attempt (A side) and whether a friend could
	// introduce us; who introduced them to us last (C side).
	introAt    time.Time
	introTried bool
	introFound bool
	introBy    identity.PeerID
	introByAt  time.Time
	// Relays (A side): our last attempt, whether it found a relay, and how
	// many friends who relay were online for it.
	relayAt      time.Time
	relayTried   bool
	relayFound   bool
	relayHelpers int
	// Requests passed on by friends (A side): our last attempt.
	forwardAt time.Time
}

// Manager owns the peer endpoint and the in-memory trust state.
type Manager struct {
	// beforeHello, in tests, runs just before the Hello reply on a
	// connection a friend dialed, with the session already registered.
	beforeHello atomic.Pointer[func(identity.PeerID)]

	opts      Options
	log       *slog.Logger
	cert      tls.Certificate
	quicConf  *quic.Config
	reqLimit  *bucket
	udp       *net.UDPConn
	tr        *quic.Transport
	ln        *quic.Listener
	listenErr error

	// opMu serializes changes to who is a friend or blocked (add, remove,
	// block, ...), so they can write the store without holding mu: mu
	// guards memory only and is never held across a database write, which
	// can wait seconds behind another writer. Under opMu, a friend found
	// in m.friends stays there. Lock order: opMu, reqMu, mu.
	opMu sync.Mutex
	// reqMu orders changes to the friend-request list (requests.go).
	reqMu sync.Mutex
	// floodLogged is when noteRequestFlood last logged (UnixNano).
	floodLogged atomic.Int64

	// listenOn is the address to listen on: opts.Listen until Rebind
	// changes it. Under mu.
	listenOn string

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
	// handlers counts running OnStream calls, so Stop returns only after
	// they have: callers close what the handlers use (the database, the
	// uploader) right after Stop. Added to under mu, before Stop's cancel
	// is seen there (see trackHandler).
	handlers sync.WaitGroup

	features   []string
	isPublic   func(netip.Addr) bool
	localAddrs func() []localAddr
	introLimit *bucket

	mu             sync.Mutex
	name           string
	acceptRequests bool
	friends        map[identity.PeerID]*friend
	blocked        map[identity.PeerID]bool

	// Reachability (see reachmgr.go), under mu.
	manual        []string
	portMapping   bool
	lanDiscovery  bool
	introductions bool
	mapper        *portmap.Mapper
	mapping       portmap.Status
	lan           *lanDiscovery
	dialBack      portTest // over IPv4
	dialBack6     portTest // over IPv6
	netChanges    uint64   // network changes and moves to another port
	probes        map[uint64]*probeWait
	reach         Reachability
	advertised    []string
	codeReach     CodeReach // how far the advertised addresses reach
	reachTimer    *time.Timer
	reachStale    bool // reach is about to be recomputed
	relays        map[uint64]*introRelay
	introWaits    map[uint64]chan introResponse
	// STUN (see stun.go), under mu.
	stunOn      bool
	stunServers []string
	stun        STUNStatus
	stunCtx     context.Context // of the running query loop
	stunCancel  context.CancelFunc
	stunWaits   map[stun.TxID]chan stunAnswer
	stunWake    chan struct{}
	// Relays (see relay.go): relayOn and relayLimit under mu.
	relayOn         bool
	relayLimit      int64
	relayLim        *rate.Limiter
	relayOfferLimit *bucket
	circuits        map[*circuit]struct{}
	// Friend requests passed on by friends (see forward.go), under mu.
	forwards     map[uint64]*pendingForward
	forwardWaits map[uint64]forwardWaiter
	forwardPairs map[[2]identity.PeerID]time.Time
	forwardLimit *bucket
	// Friend suggestions waiting for an answer (see suggest.go), under mu.
	suggestWaits map[uint64]forwardWaiter
	requestFloor map[identity.PeerID]time.Time
}

// New creates a manager; call Start to bring it up.
func New(opts Options) *Manager {
	if opts.Listen == "" {
		opts.Listen = DefaultListen
	}
	if opts.isPublic == nil {
		opts.isPublic = isPublicAddr
	}
	if opts.localAddrs == nil {
		opts.localAddrs = interfaceAddrs
	}
	features := slices.Clone(opts.Features)
	features = append(features, FeatureReach, FeatureIntro, FeatureRelay, FeatureRequest, FeatureSuggest)
	features = slices.DeleteFunc(features, func(f string) bool { return slices.Contains(opts.withoutFeatures, f) })
	return &Manager{
		opts:       opts,
		listenOn:   opts.Listen,
		log:        opts.Log,
		features:   features,
		isPublic:   opts.isPublic,
		localAddrs: opts.localAddrs,
		introLimit: newBucket(introBurst, introInterval),
		quicConf: &quic.Config{
			HandshakeIdleTimeout: dialTimeout,
			MaxIdleTimeout:       60 * time.Second,
			KeepAlivePeriod:      20 * time.Second,
			MaxIncomingStreams:   256,
		},
		reqLimit:        newBucket(requestBurst, requestInterval),
		name:            identity.CleanName(opts.Name),
		acceptRequests:  opts.AcceptRequests,
		friends:         make(map[identity.PeerID]*friend),
		blocked:         make(map[identity.PeerID]bool),
		manual:          slices.Clone(opts.Addresses),
		portMapping:     opts.PortMapping,
		lanDiscovery:    opts.LANDiscovery,
		introductions:   opts.Introductions,
		mapping:         portmap.Status{State: portmap.StateOff},
		reach:           initialReach(),
		probes:          make(map[uint64]*probeWait),
		relays:          make(map[uint64]*introRelay),
		introWaits:      make(map[uint64]chan introResponse),
		stunOn:          opts.STUN,
		stunServers:     slices.Clone(opts.STUNServers),
		stunWaits:       make(map[stun.TxID]chan stunAnswer),
		stunWake:        make(chan struct{}, 1),
		relayOn:         opts.Relay,
		relayLimit:      max(opts.RelayLimit, 0),
		relayLim:        rate.NewLimiter(relayRate(opts.RelayLimit), relayBurst),
		relayOfferLimit: newBucket(introBurst, introInterval),
		circuits:        make(map[*circuit]struct{}),
		forwards:        make(map[uint64]*pendingForward),
		forwardWaits:    make(map[uint64]forwardWaiter),
		suggestWaits:    make(map[uint64]forwardWaiter),
		forwardPairs:    make(map[[2]identity.PeerID]time.Time),
		forwardLimit:    newBucket(introBurst, introInterval),
		requestFloor:    make(map[identity.PeerID]time.Time),
	}
}

func initialReach() Reachability {
	r := Reachability{Class: ClassUnknown, Port: PortUnknown}
	r.explain("")
	return r
}

// Start loads friends, opens the UDP endpoint and starts connecting. A
// failure to bind the port is logged and reported by ListenError, not
// returned: the daemon stays controllable so the user can fix it.
func (m *Manager) Start(ctx context.Context) error {
	m.ctx, m.cancel = context.WithCancel(ctx)
	cert, err := m.opts.Identity.TLSCertificate()
	if err != nil {
		return err
	}
	m.cert = cert
	friends, err := m.opts.Store.Friends(ctx)
	if err != nil {
		return err
	}
	blocked, err := m.opts.Store.BlockedPeers(ctx)
	if err != nil {
		return err
	}
	m.mu.Lock()
	for _, b := range blocked {
		m.blocked[b.ID] = true
	}
	for _, f := range friends {
		m.friends[f.ID] = &friend{rec: f, wake: make(chan struct{}, 1)}
	}
	m.mu.Unlock()

	m.wg.Add(2)
	go m.watchNetwork()
	go m.sweepRequests()
	if err := m.listen(); err != nil {
		m.mu.Lock()
		m.listenErr = err
		m.mu.Unlock()
		m.log.Error("cannot open the peer port; friends can't connect", "listen", m.listenSpec(), "err", err)
		return nil
	}
	m.log.Info("peer endpoint listening", "address", m.ListenAddress(),
		"id", m.opts.Identity.ID.Fingerprint())
	m.startEndpoint()
	return nil
}

// startEndpoint starts accepting, dialing friends and the reachability
// helpers on a freshly opened socket.
func (m *Manager) startEndpoint() {
	ln := m.listener()
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		m.acceptLoop(ln)
	}()
	m.mu.Lock()
	for _, f := range m.friends {
		m.startLoopLocked(f)
	}
	m.startMapperLocked()
	m.startLANLocked()
	m.startSTUNLocked()
	m.mu.Unlock()
	m.reachChanged()
}

// listenSpec is the address the endpoint is to listen on.
func (m *Manager) listenSpec() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.listenOn
}

func (m *Manager) listen() error {
	udp, tr, ln, err := m.open(m.listenSpec())
	if err != nil {
		return err
	}
	m.mu.Lock()
	m.udp, m.tr, m.ln = udp, tr, ln
	m.mu.Unlock()
	return nil
}

func (m *Manager) open(listen string) (*net.UDPConn, *quic.Transport, *quic.Listener, error) {
	addr, err := net.ResolveUDPAddr("udp", listen)
	if err != nil {
		return nil, nil, nil, err
	}
	udp, err := net.ListenUDP("udp", addr)
	if err != nil {
		return nil, nil, nil, err
	}
	tr := &quic.Transport{Conn: udp}
	ln, err := tr.Listen(m.serverTLS(), m.quicConf)
	if err != nil {
		tr.Close()
		udp.Close()
		return nil, nil, nil, err
	}
	return udp, tr, ln, nil
}

// Rebind moves the peer endpoint to a new address. Live connections are
// closed and friends are dialed again from the new port. If the new
// address can't be opened, nothing changes.
func (m *Manager) Rebind(listen string) error {
	if listen == "" {
		listen = DefaultListen
	}
	if m.ctx == nil || m.ctx.Err() != nil {
		return errors.New("not running")
	}
	if cur := m.listenAddr(); cur.IsValid() {
		if want, err := net.ResolveUDPAddr("udp", listen); err == nil && want.AddrPort() == cur {
			return nil
		}
	}
	udp, tr, ln, err := m.open(listen)
	if err != nil {
		return err
	}
	m.stopMapper()
	m.stopLAN()
	m.stopSTUN()
	m.mu.Lock()
	oldUDP, oldTR, oldLN := m.udp, m.tr, m.ln
	m.udp, m.tr, m.ln, m.listenErr = udp, tr, ln, nil
	m.listenOn = listen
	var sessions []*session
	for _, f := range m.friends {
		if f.stop != nil {
			f.stop()
			f.stop = nil
		}
		if f.sess != nil {
			sessions = append(sessions, f.sess)
		}
	}
	m.resetPortTestsLocked()
	m.mu.Unlock()
	for _, s := range sessions {
		s.close(codeNormal, "moving to a new port")
	}
	if oldLN != nil {
		oldLN.Close()
		oldTR.Close()
		oldUDP.Close()
	}
	m.log.Info("peer endpoint moved", "address", m.ListenAddress())
	m.startEndpoint()
	return nil
}

func (m *Manager) listener() *quic.Listener {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.ln
}

func (m *Manager) transport() *quic.Transport {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.tr
}

// listenAddr is the bound peer socket's address (invalid if none).
func (m *Manager) listenAddr() netip.AddrPort {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.udp == nil {
		return netip.AddrPort{}
	}
	return listenAddrPort(m.udp)
}

// Stop closes every connection (telling friends we're going) and the
// endpoint.
func (m *Manager) Stop() {
	if m.cancel == nil {
		return
	}
	m.cancel()
	m.stopMapper()
	m.stopLAN()
	m.stopSTUN()
	m.mu.Lock()
	if m.reachTimer != nil {
		m.reachTimer.Stop()
	}
	var sessions []*session
	for _, f := range m.friends {
		if f.stop != nil {
			f.stop()
		}
		if f.sess != nil {
			sessions = append(sessions, f.sess)
		}
	}
	var circuits []*circuit
	for c := range m.circuits {
		circuits = append(circuits, c)
	}
	m.mu.Unlock()
	for _, c := range circuits {
		c.stop()
	}
	for _, s := range sessions {
		s.close(codeShutdown, "shutting down")
	}
	if ln := m.listener(); ln != nil {
		ln.Close()
	}
	m.wg.Wait()
	// The sessions are closed, so handlers' stream reads and writes fail
	// and they return.
	m.handlers.Wait()
	m.mu.Lock()
	tr, udp := m.tr, m.udp
	m.mu.Unlock()
	if tr != nil {
		tr.Close()
		udp.Close()
	}
}

// ListenAddress is the bound peer address ("" if not listening).
func (m *Manager) ListenAddress() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.udp == nil {
		return ""
	}
	return m.udp.LocalAddr().String()
}

// ListenError explains why the peer port isn't open (nil if it is).
func (m *Manager) ListenError() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.listenErr
}

// Addresses lists the addresses put in our friend code and Hello: the
// manual ones, then the public ones friends and the router see us at,
// then our interface addresses.
func (m *Manager) Addresses() []string {
	m.mu.Lock()
	manual, external := slices.Clone(m.manual), slices.Clone(m.reach.External)
	advertised := slices.Clone(m.advertised)
	udp := m.udp
	m.mu.Unlock()
	if advertised != nil {
		return advertised
	}
	if udp == nil {
		return manual
	}
	return advertisedAddresses(listenAddrPort(udp), manual, external, m.localAddrs())
}

// CodeReach says how far the addresses in our friend code reach.
func (m *Manager) CodeReach() CodeReach {
	m.mu.Lock()
	defer m.mu.Unlock()
	switch {
	case m.codeReach != "":
		return m.codeReach
	case m.udp != nil:
		return CodeSearching // just started
	}
	return CodeLocal
}

// Name is our display name.
func (m *Manager) Name() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.name
}

// SetName changes our display name and tells connected friends.
func (m *Manager) SetName(name string) {
	m.mu.Lock()
	m.name = identity.CleanName(name)
	sessions := m.sessionsLocked()
	m.mu.Unlock()
	m.broadcastProfile(sessions)
}

// AcceptRequests reports whether unknown peers may send friend requests.
func (m *Manager) AcceptRequests() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.acceptRequests
}

// SetAcceptRequests turns friend requests on or off.
func (m *Manager) SetAcceptRequests(on bool) {
	m.mu.Lock()
	m.acceptRequests = on
	m.mu.Unlock()
}

// FriendCode returns our current friend code.
func (m *Manager) FriendCode() (string, error) {
	return m.opts.Identity.FriendCode(m.Name(), m.Addresses(), time.Now())
}

func (m *Manager) emit(ev Event) {
	if m.opts.OnEvent != nil {
		m.opts.OnEvent(ev)
	}
}

func (m *Manager) sessionsLocked() []*session {
	var out []*session
	for _, f := range m.friends {
		if f.sess != nil {
			out = append(out, f.sess)
		}
	}
	return out
}

func (m *Manager) broadcastProfile(sessions []*session) {
	if len(sessions) == 0 {
		return
	}
	env := &pb.Envelope{Msg: &pb.Envelope_ProfileUpdate{ProfileUpdate: &pb.ProfileUpdate{
		DisplayName: m.Name(),
		Addresses:   identity.AddressesToProto(m.Addresses()),
	}}}
	for _, s := range sessions {
		go s.send(env)
	}
}

// --- Messaging -------------------------------------------------------------

// ErrOffline is returned when a friend has no live connection.
var ErrOffline = errors.New("friend is not connected")

func (m *Manager) session(id identity.PeerID) *session {
	m.mu.Lock()
	defer m.mu.Unlock()
	if f, ok := m.friends[id]; ok {
		return f.sess
	}
	return nil
}

// directSession is a friend's session unless it is relayed.
func (m *Manager) directSession(id identity.PeerID) *session {
	if s := m.session(id); s != nil && !s.relayed() {
		return s
	}
	return nil
}

// Send sends a message on a friend's control stream.
func (m *Manager) Send(id identity.PeerID, env *pb.Envelope) error {
	s := m.session(id)
	if s == nil {
		return ErrOffline
	}
	return s.send(env)
}

// OpenStream opens a new stream to a connected friend.
func (m *Manager) OpenStream(ctx context.Context, id identity.PeerID) (*quic.Stream, error) {
	s := m.session(id)
	if s == nil {
		return nil, ErrOffline
	}
	return s.conn.OpenStreamSync(ctx)
}

// HasFeature reports whether a connected friend announced a feature.
func (m *Manager) HasFeature(id identity.PeerID, feature string) bool {
	s := m.session(id)
	return s != nil && slices.Contains(s.features, feature)
}

// RTT is a connected friend's latest ping round trip (0 if unknown).
func (m *Manager) RTT(id identity.PeerID) time.Duration {
	if s := m.session(id); s != nil {
		return s.RTT()
	}
	return 0
}

// Online lists the friends connected now.
func (m *Manager) Online() []identity.PeerID {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []identity.PeerID
	for id, f := range m.friends {
		if f.sess != nil {
			out = append(out, id)
		}
	}
	return out
}

// --- Friend list -----------------------------------------------------------

func (m *Manager) statusLocked(f *friend) FriendStatus {
	st := FriendStatus{Friend: f.rec, State: Offline, RequestSent: f.requestSent, RequestVia: f.requestVia, LastError: f.lastErr}
	st.Addresses = slices.Clone(f.rec.Addresses)
	st.Reach = classFromProto(pb.ReachClass(f.rec.ReachClass))
	st.ReachPort = portFromProto(pb.PortStatus(f.rec.ReachPort))
	switch {
	case f.sess != nil:
		st.State = Online
		st.Address = f.sess.remoteAddr
		st.ConnectedAt = f.sess.connectedAt
		st.RTT = f.sess.RTT()
		st.Via, st.IntroducedBy = f.sess.via, f.sess.introducedBy
		st.Version = f.sess.version
		if f.sess.relayed() {
			st.Address, st.RelayedBy = "", f.sess.relayedBy
		}
		st.RequestSent, st.RequestVia, st.LastError = false, identity.PeerID{}, ""
	case f.dialing:
		st.State = Connecting
	}
	if f.sess == nil && f.lastErr != "" && !f.requestSent && !f.incompatible {
		noAddrs := len(f.rec.Addresses) == 0 && !f.lanAddr.IsValid()
		st.Unreachable = unreachableReason(m.reach, st.Reach, st.ReachPort, noAddrs, f.introTried, f.introFound)
		if st.Unreachable != "" {
			st.Unreachable += relayNote(f.relayTried, f.relayFound, f.relayHelpers)
		}
	}
	return st
}

// Friends lists every friend with their connection state.
func (m *Manager) Friends() []FriendStatus {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]FriendStatus, 0, len(m.friends))
	for _, f := range m.friends {
		out = append(out, m.statusLocked(f))
	}
	slices.SortFunc(out, func(a, b FriendStatus) int {
		if c := a.AddedAt.Compare(b.AddedAt); c != 0 {
			return c
		}
		return a.ID.Compare(b.ID)
	})
	return out
}

// IsFriend reports whether id is a friend. Unlike Friend it builds no
// status, so paths that ask per request (every chunk served) use it.
func (m *Manager) IsFriend(id identity.PeerID) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, ok := m.friends[id]
	return ok
}

// FriendIDs lists every friend's ID, in no particular order: the cheap
// form of Friends for code that needs only who they are.
func (m *Manager) FriendIDs() []identity.PeerID {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]identity.PeerID, 0, len(m.friends))
	for id := range m.friends {
		out = append(out, id)
	}
	return out
}

// Friend returns one friend.
func (m *Manager) Friend(id identity.PeerID) (FriendStatus, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	f, ok := m.friends[id]
	if !ok {
		return FriendStatus{}, false
	}
	return m.statusLocked(f), true
}

// AddFriend trusts the key in a friend code and starts connecting to it.
// Any pending request or block for that key is cleared.
func (m *Manager) AddFriend(ctx context.Context, code *identity.FriendCode, nickname string) (FriendStatus, error) {
	if code.ID == m.opts.Identity.ID {
		return FriendStatus{}, ErrSelf
	}
	return m.add(ctx, store.Friend{
		ID:        code.ID,
		PublicKey: code.PublicKey,
		Name:      code.DisplayName,
		Nickname:  identity.CleanName(nickname),
		Addresses: code.Addresses,
		AddedAt:   time.Now().UTC(),
	})
}

// AcceptRequest makes a pending requester a friend and connects to them.
func (m *Manager) AcceptRequest(ctx context.Context, id identity.PeerID) (FriendStatus, error) {
	r, err := m.opts.Store.FriendRequest(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return FriendStatus{}, ErrNotFound
	}
	if err != nil {
		return FriendStatus{}, err
	}
	var suggestedBy identity.PeerID
	if r.Introduced {
		suggestedBy = r.Via
	}
	return m.add(ctx, store.Friend{
		ID:        r.ID,
		PublicKey: r.PublicKey,
		Name:      r.Name,
		Addresses: r.Addresses,
		AddedAt:   time.Now().UTC(),
		LastAddr:  r.LastAddr,
		// Only an introduction is a friend's doing.
		SuggestedBy: suggestedBy,
	})
}

func (m *Manager) add(ctx context.Context, rec store.Friend) (FriendStatus, error) {
	var st FriendStatus
	var wasBlocked bool
	err := func() error {
		m.opMu.Lock()
		defer m.opMu.Unlock()
		if m.IsFriend(rec.ID) {
			return ErrExists
		}
		// Under reqMu until the friend is in memory, so a connection from
		// them in between doesn't leave a request behind (saveRequest
		// checks).
		m.reqMu.Lock()
		defer m.reqMu.Unlock()
		if err := m.opts.Store.AddFriend(ctx, rec); err != nil {
			if errors.Is(err, store.ErrExists) {
				return ErrExists
			}
			return err
		}
		m.mu.Lock()
		defer m.mu.Unlock()
		wasBlocked = m.blocked[rec.ID]
		delete(m.blocked, rec.ID)
		f := &friend{rec: rec, wake: make(chan struct{}, 1)}
		m.friends[rec.ID] = f
		m.startLoopLocked(f)
		st = m.statusLocked(f)
		return nil
	}()
	if err != nil {
		return FriendStatus{}, err
	}
	m.log.Info("friend added", "peer", rec.ID.Fingerprint(), "name", rec.Name)
	m.emit(Event{Kind: FriendsChanged, ID: rec.ID})
	m.emit(Event{Kind: RequestsChanged, ID: rec.ID}) // a request for this key is gone
	m.emit(Event{Kind: SuggestionsChanged, ID: rec.ID})
	if wasBlocked {
		m.emit(Event{Kind: BlockedChanged, ID: rec.ID})
	}
	return st, nil
}

// RemoveFriend stops trusting a friend and drops their connection at once.
func (m *Manager) RemoveFriend(ctx context.Context, id identity.PeerID) error {
	var s *session
	err := func() error {
		m.opMu.Lock()
		defer m.opMu.Unlock()
		if !m.IsFriend(id) {
			return ErrNotFound
		}
		// Under reqMu, so nothing they suggest in between is saved after
		// DeleteFriend dropped their suggestions.
		m.reqMu.Lock()
		defer m.reqMu.Unlock()
		if err := m.opts.Store.DeleteFriend(ctx, id); err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
		m.mu.Lock()
		s = m.dropLocked(m.friends[id])
		m.raiseRequestFloorLocked(id, time.Now())
		m.mu.Unlock()
		return nil
	}()
	if err != nil {
		return err
	}
	closeSession(s, codeNotFriends)
	m.log.Info("friend removed", "peer", id.Fingerprint())
	m.emit(Event{Kind: FriendsChanged, ID: id})
	m.emit(Event{Kind: SuggestionsChanged, ID: id})
	return nil
}

// dropLocked forgets a friend in memory and stops dialing them. It returns
// their session, which the caller closes after unlocking (closing waits for
// the connection to wind down).
func (m *Manager) dropLocked(f *friend) *session {
	delete(m.friends, f.rec.ID)
	if f.stop != nil {
		f.stop()
	}
	return f.sess
}

func closeSession(s *session, code quic.ApplicationErrorCode) {
	if s != nil {
		s.close(code, "")
	}
}

// updateFriend saves a change to a friend with write, then applies it in
// memory with apply (called under mu).
func (m *Manager) updateFriend(id identity.PeerID, write func() error, apply func(*friend)) error {
	err := func() error {
		m.opMu.Lock()
		defer m.opMu.Unlock()
		if !m.IsFriend(id) {
			return ErrNotFound
		}
		if err := write(); err != nil {
			return err
		}
		m.mu.Lock()
		apply(m.friends[id])
		m.mu.Unlock()
		return nil
	}()
	if err == nil {
		m.emit(Event{Kind: FriendChanged, ID: id})
	}
	return err
}

// RenameFriend sets our local nickname for a friend ("" clears it).
func (m *Manager) RenameFriend(ctx context.Context, id identity.PeerID, nickname string) error {
	nickname = identity.CleanName(nickname)
	return m.updateFriend(id,
		func() error { return m.opts.Store.SetFriendNickname(ctx, id, nickname) },
		func(f *friend) { f.rec.Nickname = nickname })
}

// SetFriendLimits sets a friend's speed limits, bytes per second (0:
// none). Applying them is up to the caller.
func (m *Manager) SetFriendLimits(ctx context.Context, id identity.PeerID, upload, download int64) error {
	return m.updateFriend(id,
		func() error { return m.opts.Store.SetFriendLimits(ctx, id, upload, download) },
		func(f *friend) { f.rec.UploadLimit, f.rec.DownloadLimit = upload, download })
}

// Block puts a friend or requester on the deny list: they are removed and
// their future requests are silently dropped.
func (m *Manager) Block(ctx context.Context, id identity.PeerID) error {
	var sess *session
	var isFriend bool
	err := func() error {
		m.opMu.Lock()
		defer m.opMu.Unlock()
		// Under reqMu until the block is in memory, so a request from them
		// in between isn't saved after Store.Block removed theirs.
		m.reqMu.Lock()
		defer m.reqMu.Unlock()
		var b store.BlockedPeer
		m.mu.Lock()
		f, ok := m.friends[id]
		if ok {
			b = store.BlockedPeer{ID: id, PublicKey: f.rec.PublicKey, Name: f.rec.Name}
		}
		m.mu.Unlock()
		isFriend = ok
		if !isFriend {
			r, err := m.opts.Store.FriendRequest(ctx, id)
			if errors.Is(err, store.ErrNotFound) {
				return ErrNotFound
			}
			if err != nil {
				return err
			}
			b = store.BlockedPeer{ID: id, PublicKey: r.PublicKey, Name: r.Name}
		}
		b.BlockedAt = time.Now().UTC()
		if err := m.opts.Store.Block(ctx, b); err != nil {
			return err
		}
		m.mu.Lock()
		m.blocked[id] = true
		m.raiseRequestFloorLocked(id, time.Now())
		if isFriend {
			sess = m.dropLocked(f)
		}
		m.mu.Unlock()
		return nil
	}()
	if err != nil {
		return err
	}
	closeSession(sess, codeNotFriends)
	m.log.Info("peer blocked", "peer", id.Fingerprint())
	if isFriend {
		m.emit(Event{Kind: FriendsChanged, ID: id})
	} else {
		m.emit(Event{Kind: RequestsChanged, ID: id})
	}
	m.emit(Event{Kind: BlockedChanged, ID: id})
	m.emit(Event{Kind: SuggestionsChanged, ID: id})
	return nil
}

// Unblock removes a key from the deny list.
func (m *Manager) Unblock(ctx context.Context, id identity.PeerID) error {
	m.opMu.Lock()
	err := m.opts.Store.Unblock(ctx, id)
	if err == nil {
		m.mu.Lock()
		delete(m.blocked, id)
		m.mu.Unlock()
	}
	m.opMu.Unlock()
	if errors.Is(err, store.ErrNotFound) {
		return ErrNotFound
	}
	if err == nil {
		m.emit(Event{Kind: BlockedChanged, ID: id})
	}
	return err
}

// RejectRequest discards a pending request, and ignores their retries for
// rejectedFor (Block stops them for good).
func (m *Manager) RejectRequest(ctx context.Context, id identity.PeerID) error {
	// Under reqMu, so a retry in between can't save the request again.
	m.reqMu.Lock()
	err := m.opts.Store.RejectFriendRequest(ctx, id, time.Now())
	m.reqMu.Unlock()
	if errors.Is(err, store.ErrNotFound) {
		return ErrNotFound
	}
	if err == nil {
		m.mu.Lock()
		m.raiseRequestFloorLocked(id, time.Now())
		m.mu.Unlock()
		m.emit(Event{Kind: RequestsChanged, ID: id})
	}
	return err
}

// --- TLS -------------------------------------------------------------------

// serverTLS accepts friends, and strangers only while friend requests are
// on (those connections can do nothing but leave a request).
func (m *Manager) serverTLS() *tls.Config {
	return &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{m.cert},
		ClientAuth:   tls.RequireAnyClientCert,
		NextProtos:   []string{ALPN},
		VerifyPeerCertificate: func(raw [][]byte, _ [][]*x509.Certificate) error {
			pub, err := identity.PeerKey(raw)
			if err != nil {
				return err
			}
			id := identity.IDFromKey(pub)
			if id == m.opts.Identity.ID {
				return errors.New("connection from our own key")
			}
			m.mu.Lock()
			_, isFriend := m.friends[id]
			accepting, blocked := m.acceptRequests, m.blocked[id]
			m.mu.Unlock()
			if !isFriend && (!accepting || blocked) {
				// Not worth more than debug: anyone can knock. But it's
				// the only trace of a friend request that never arrived.
				reason := "friend requests are off"
				if blocked {
					reason = "blocked"
				}
				m.log.Debug("refused a stranger's connection", "peer", id.Fingerprint(), "reason", reason)
				return errNotFriends
			}
			if !isFriend && !m.reqLimit.allow() {
				m.noteRequestFlood()
				return errors.New("too many friend requests")
			}
			return nil
		},
	}
}

// clientTLS accepts only the expected friend's key.
func (m *Manager) clientTLS(expected ed25519.PublicKey) *tls.Config {
	return &tls.Config{
		MinVersion:         tls.VersionTLS13,
		Certificates:       []tls.Certificate{m.cert},
		NextProtos:         []string{ALPN},
		ServerName:         "relvia",
		InsecureSkipVerify: true, // replaced by the key pin below
		VerifyPeerCertificate: func(raw [][]byte, _ [][]*x509.Certificate) error {
			pub, err := identity.PeerKey(raw)
			if err != nil {
				return err
			}
			if !pub.Equal(expected) {
				return errors.New("peer presented a different key")
			}
			return nil
		},
	}
}

func connPeerKey(conn *quic.Conn) (ed25519.PublicKey, error) {
	certs := conn.ConnectionState().TLS.PeerCertificates
	raw := make([][]byte, len(certs))
	for i, c := range certs {
		raw[i] = c.Raw
	}
	return identity.PeerKey(raw)
}

// --- Hello -----------------------------------------------------------------

func (m *Manager) hello(conn *quic.Conn) *pb.Envelope {
	h := &pb.Hello{
		ProtocolVersion: ProtocolVersion,
		DisplayName:     m.Name(),
		Addresses:       identity.AddressesToProto(m.Addresses()),
		Features:        m.features,
		ClientVersion:   m.opts.Version,
	}
	if m.opts.protocolVersion != 0 {
		h.ProtocolVersion = m.opts.protocolVersion
	}
	if _, relayed := conn.RemoteAddr().(relayAddr); !relayed {
		if a, err := identity.ParseAddress(addrString(conn.RemoteAddr())); err == nil {
			h.ObservedAddress = a
		}
	}
	return &pb.Envelope{Msg: &pb.Envelope_Hello{Hello: h}}
}

// readFirst reads the first frame on a connection's control stream.
func readFirst(st *quic.Stream) (*pb.Envelope, error) {
	st.SetReadDeadline(time.Now().Add(helloTimeout))
	defer st.SetReadDeadline(time.Time{})
	return readFrame(st)
}

func readHello(st *quic.Stream) (*pb.Hello, error) {
	env, err := readFirst(st)
	if err != nil {
		return nil, err
	}
	h := env.GetHello()
	if h == nil {
		return nil, errors.New("expected Hello")
	}
	return h, nil
}

// newerProtocolError is a Hello from a peer speaking a newer protocol than
// ours. Versions only go up for changes old peers can't follow (new
// features are announced in Hello.features instead), so there's no talking
// to them.
type newerProtocolError struct{ theirs uint32 }

func (e *newerProtocolError) Error() string {
	return fmt.Sprintf("they run a newer Relvia (protocol version %d; this one speaks %d); update Relvia to connect",
		e.theirs, ProtocolVersion)
}

// checkProtocol refuses a Hello whose protocol version is newer than ours.
func checkProtocol(h *pb.Hello) error {
	if h.ProtocolVersion > ProtocolVersion {
		return &newerProtocolError{h.ProtocolVersion}
	}
	return nil
}

// closeReason maps a remote CONNECTION_CLOSE to one of our errors.
func closeReason(err error) error {
	var ae *quic.ApplicationError
	if errors.As(err, &ae) && ae.Remote {
		switch ae.ErrorCode {
		case codeDuplicate:
			return errDuplicate
		case codeRequestRecorded:
			return errRequestRecorded
		case codeNotFriends:
			return errNotFriends
		case codeIncompatible:
			return errOlderPeer
		}
	}
	var te *quic.TransportError
	if errors.As(err, &te) && te.Remote && te.ErrorCode.IsCryptoError() {
		return errRefused
	}
	return err
}

// --- Incoming --------------------------------------------------------------

func (m *Manager) acceptLoop(ln *quic.Listener) {
	for {
		conn, err := ln.Accept(m.ctx)
		if err != nil {
			return
		}
		m.wg.Add(1)
		go func() {
			defer m.wg.Done()
			m.handleIncoming(conn)
		}()
	}
}

func (m *Manager) handleIncoming(conn *quic.Conn) {
	m.handleIncomingConn(conn, nil)
}

// handleIncomingConn serves a connection a friend dialed: directly, or
// over a relay path (link).
func (m *Manager) handleIncomingConn(conn *quic.Conn, link *relayLink) {
	pub, err := connPeerKey(conn)
	if err != nil {
		conn.CloseWithError(codeProtocol, "")
		return
	}
	id := identity.IDFromKey(pub)
	ctx, cancel := context.WithTimeout(m.ctx, helloTimeout)
	st, err := conn.AcceptStream(ctx)
	cancel()
	if err != nil {
		conn.CloseWithError(codeProtocol, "no control stream")
		return
	}
	env, err := readFirst(st)
	if err != nil {
		conn.CloseWithError(codeProtocol, "bad hello")
		return
	}
	m.mu.Lock()
	_, isFriend := m.friends[id]
	m.mu.Unlock()
	if p := env.GetDialBackProbe(); p != nil {
		// A friend testing whether fresh connections reach us.
		if isFriend && link == nil {
			m.probeArrived(id, p.Nonce)
		}
		conn.CloseWithError(codeNormal, "")
		return
	}
	h := env.GetHello()
	if h == nil {
		conn.CloseWithError(codeProtocol, "expected Hello")
		return
	}
	if err := checkProtocol(h); err != nil {
		conn.CloseWithError(codeIncompatible, "")
		if isFriend {
			m.refused(id, err)
		}
		return
	}
	if !isFriend {
		if link != nil {
			// A friend request needs a direct connection.
			m.log.Debug("refused a stranger's relayed connection", "peer", id.Fingerprint(),
				"name", identity.CleanName(h.DisplayName), "by", link.by.Fingerprint())
			conn.CloseWithError(codeNotFriends, "")
			return
		}
		m.recordRequest(conn, pub, h)
		return
	}
	via := "incoming"
	if link != nil {
		via = "relayed"
	}
	_, _ = m.register(id, conn, st, h, false, via, link)
}

// recordRequest saves a stranger's connection as a friend request.
func (m *Manager) recordRequest(conn *quic.Conn, pub ed25519.PublicKey, h *pb.Hello) {
	id := identity.IDFromKey(pub)
	m.mu.Lock()
	allowed := m.acceptRequests && !m.blocked[id]
	m.mu.Unlock()
	if !allowed {
		conn.CloseWithError(codeNotFriends, "")
		return
	}
	r := store.FriendRequest{
		ID:         id,
		PublicKey:  pub,
		Name:       identity.CleanName(h.DisplayName),
		Addresses:  identity.AddressesFromProto(h.Addresses),
		ReceivedAt: time.Now().UTC(),
		LastAddr:   addrString(conn.RemoteAddr()),
	}
	saved, isNew, err := m.saveRequest(m.ctx, r)
	if errors.Is(err, errRequestRejected) {
		m.log.Debug("ignored a friend request rejected before", "peer", id.Fingerprint(), "name", r.Name)
		conn.CloseWithError(codeRequestRecorded, "friend request recorded")
		return
	}
	if err != nil {
		m.log.Error("store friend request", "err", err)
	}
	if !saved || err != nil {
		conn.CloseWithError(codeNotFriends, "")
		return
	}
	if isNew {
		m.log.Info("friend request received", "peer", id.Fingerprint(), "name", r.Name, "addr", r.LastAddr)
	}
	conn.CloseWithError(codeRequestRecorded, "friend request recorded")
	m.emit(Event{Kind: RequestsChanged, ID: id})
}

// --- Sessions --------------------------------------------------------------

// preferNew decides a duplicate-connection race: a direct connection beats
// a relayed one; otherwise keep the connection dialed by the peer with the
// higher ID, so both sides pick the same one. Between two connections from
// the same dialer, the newer one wins (the old one is probably dead).
func preferNew(newS, oldS *session) bool {
	if newS.relayed() != oldS.relayed() {
		return !newS.relayed()
	}
	dn, do := newS.dialer(), oldS.dialer()
	if dn == do {
		return true
	}
	return dn.Compare(do) > 0
}

// register turns an authenticated connection with a received Hello into
// the friend's session. For incoming connections it sends our Hello reply.
// link is the relay path of a relayed connection (nil for a direct one).
func (m *Manager) register(id identity.PeerID, conn *quic.Conn, st *quic.Stream, h *pb.Hello, outgoing bool, via string, link *relayLink) (*session, error) {
	s := newSession(m, id, conn, st, outgoing, h.Features)
	s.via = via
	s.version = identity.CleanName(h.ClientVersion) // as untrusted as a name
	if link != nil {
		s.relayedBy = link.by
	}
	if h.ObservedAddress != nil && link == nil {
		if a, err := identity.FormatAddress(h.ObservedAddress); err == nil {
			if ap, err := netip.ParseAddrPort(a); err == nil {
				s.observed = netip.AddrPortFrom(ap.Addr().Unmap(), ap.Port())
			}
		}
	}
	name := identity.CleanName(h.DisplayName)
	addrs := identity.AddressesFromProto(h.Addresses)

	m.mu.Lock()
	if m.ctx.Err() != nil {
		// Stopping: Stop has already collected the sessions to close.
		m.mu.Unlock()
		conn.CloseWithError(codeShutdown, "shutting down")
		return nil, m.ctx.Err()
	}
	f, ok := m.friends[id]
	if !ok {
		m.mu.Unlock()
		conn.CloseWithError(codeNotFriends, "")
		return nil, errNotFriends
	}
	old := f.sess
	if old != nil && !preferNew(s, old) {
		m.mu.Unlock()
		conn.CloseWithError(codeDuplicate, "duplicate connection")
		return nil, errDuplicate
	}
	f.sess = s
	f.requestSent, f.requestVia, f.lastErr, f.incompatible = false, identity.PeerID{}, "", false
	if link == nil && (!outgoing || via == "introduced") && f.introBy != (identity.PeerID{}) && time.Since(f.introByAt) < 2*dialTimeout {
		s.via, s.introducedBy = "introduced", f.introBy
	}
	fails := f.rec.ReachFails
	f.rec.ReachFails = 0
	if name != "" {
		f.rec.Name = name
	}
	if len(addrs) > 0 {
		f.rec.Addresses = addrs
	}
	if link == nil {
		// A relayed connection's address is no use for dialing them.
		f.rec.LastAddr = s.remoteAddr
	}
	f.rec.LastSeenAt = s.connectedAt.UTC()
	rec := f.rec
	m.wakeSuggestedLocked(id)
	if link == nil {
		// Their loop may be sleeping between attempts. A relayed session
		// doesn't wake it: it would only try a direct connection at once.
		select {
		case f.wake <- struct{}{}:
		default:
		}
	}
	m.mu.Unlock()

	if old != nil {
		old.close(codeDuplicate, "duplicate connection")
	}
	if !outgoing {
		// Other goroutines can already reach the session (through
		// m.friends), but their messages wait until this is sent: Hello
		// must be the first message the dialer reads.
		if h := m.beforeHello.Load(); h != nil {
			(*h)(s.peer)
		}
		if err := s.sendHello(m.hello(conn)); err != nil {
			s.close(codeProtocol, "")
		}
	}
	if link != nil {
		s.log.Info("friend connected", "outgoing", outgoing, "relayedBy", link.by.Fingerprint())
	} else {
		s.log.Info("friend connected", "outgoing", outgoing)
	}
	if err := m.opts.Store.UpdateFriendProfile(m.ctx, id, rec.Name, rec.Addresses); err != nil && m.ctx.Err() == nil {
		s.log.Warn("save friend profile", "err", err)
	}
	if err := m.opts.Store.TouchFriend(m.ctx, id, rec.LastAddr, rec.LastSeenAt); err != nil && m.ctx.Err() == nil {
		s.log.Warn("save friend last seen", "err", err)
	}
	if fails != 0 {
		_ = m.opts.Store.SetFriendFails(m.ctx, id, 0)
	}
	m.wg.Add(2)
	go func() {
		defer m.wg.Done()
		s.run()
		m.sessionEnded(s)
	}()
	go func() {
		defer m.wg.Done()
		m.sendIntroductions(s)
	}()
	m.emit(Event{Kind: FriendChanged, ID: id})
	m.emit(Event{Kind: SessionStarted, ID: id})
	m.sessionReach(s)
	return s, nil
}

func (m *Manager) sessionEnded(s *session) {
	m.mu.Lock()
	f, ok := m.friends[s.peer]
	current := ok && f.sess == s
	var lastAddr string
	if current {
		f.sess = nil
		f.rec.LastSeenAt = time.Now().UTC()
		lastAddr = f.rec.LastAddr
	}
	m.mu.Unlock()
	if !current {
		return
	}
	s.log.Info("friend disconnected")
	if m.ctx.Err() == nil {
		_ = m.opts.Store.TouchFriend(m.ctx, s.peer, lastAddr, time.Now().UTC())
	}
	m.emit(Event{Kind: FriendChanged, ID: s.peer})
	m.emit(Event{Kind: SessionEnded, ID: s.peer})
	m.reachChanged() // one observation fewer
}

func (m *Manager) sessionUpdated(s *session) {
	m.emit(Event{Kind: FriendChanged, ID: s.peer})
}

func (m *Manager) profileReceived(s *session, name string, addrs []*pb.Address) {
	name = identity.CleanName(name)
	list := identity.AddressesFromProto(addrs)
	m.mu.Lock()
	f, ok := m.friends[s.peer]
	if !ok || f.sess != s {
		m.mu.Unlock()
		return
	}
	if name != "" {
		f.rec.Name = name
	}
	if len(list) > 0 {
		f.rec.Addresses = list
	}
	rec := f.rec
	m.mu.Unlock()
	_ = m.opts.Store.UpdateFriendProfile(m.ctx, s.peer, rec.Name, rec.Addresses)
	m.emit(Event{Kind: FriendChanged, ID: s.peer})
}

// --- Outgoing --------------------------------------------------------------

func (m *Manager) startLoopLocked(f *friend) {
	if m.tr == nil || m.ctx == nil || m.ctx.Err() != nil {
		return
	}
	ctx, cancel := context.WithCancel(m.ctx)
	f.stop = cancel
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		m.runFriend(ctx, f)
	}()
}

func jitter(d time.Duration) time.Duration {
	return d/2 + rand.N(d)
}

// nextBackoff returns the backoff that follows cur for a friend we're not
// connected to. Someone we never reached counts as away since we added them.
func nextBackoff(cur time.Duration, rec store.Friend, now time.Time) time.Duration {
	since := rec.LastSeenAt
	if since.IsZero() {
		since = rec.AddedAt
	}
	limit := backoffMax
	if now.Sub(since) >= longAway {
		limit = backoffMaxAway
	}
	return min(cur*2, limit)
}

// nextRequestRetry returns the pause before the retry after next, when cur
// is the one before the next: someone who hasn't answered our friend request
// for a while is unlikely to do so this minute.
func nextRequestRetry(cur time.Duration) time.Duration {
	return min(cur*2, requestRetryMax)
}

// runFriend keeps one friend connected: it waits while a session is up and
// otherwise dials with exponential backoff, up to a longer pause for friends
// who have been away for long.
func (m *Manager) runFriend(ctx context.Context, f *friend) {
	backoff, reqRetry := backoffMin, requestRetry
	sleep := func(d time.Duration) bool {
		t := time.NewTimer(d)
		defer t.Stop()
		select {
		case <-t.C:
		case <-f.wake:
			backoff, reqRetry = backoffMin, requestRetry
		case <-ctx.Done():
			return false
		}
		return true
	}
	for ctx.Err() == nil {
		m.mu.Lock()
		s := f.sess
		m.mu.Unlock()
		if s != nil {
			if s.relayed() {
				if m.waitRelayed(ctx, f, s) {
					m.tryUpgrade(ctx, f)
					continue
				}
				if ctx.Err() != nil {
					return
				}
			} else {
				select {
				case <-s.done:
				case <-ctx.Done():
					return
				}
			}
			backoff, reqRetry = backoffMin, requestRetry
			// A short random pause, so both sides don't redial in lockstep.
			if !sleep(jitter(time.Second)) {
				return
			}
			continue
		}

		m.setDialing(f, true, nil)
		err := m.dialFriend(ctx, f)
		if err != nil && introducible(err) && f.rec.SuggestedBy != (identity.PeerID{}) {
			// They probably haven't added us yet: rather than ask all our
			// friends about them, have whoever suggested them pass on our
			// request. (SuggestedBy never changes.)
			if ferr := m.tryForwardRequest(ctx, f); ferr != nil {
				err = ferr
			}
		}
		if err != nil && introducible(err) {
			failed := false
			if ierr, tried := m.tryIntroduction(ctx, f); tried {
				if ierr == nil {
					err = nil
				} else {
					failed = true
				}
			}
			if err != nil {
				// No direct path at all: a friend may relay us.
				if rerr, tried := m.tryRelay(ctx, f); tried && rerr == nil {
					err, failed = nil, false
				}
			}
			if err != nil {
				// We can't reach them, and maybe never have: a friend of
				// both may pass our friend request on.
				if ferr := m.tryForwardRequest(ctx, f); ferr != nil {
					err, failed = ferr, false
				}
			}
			if failed {
				m.countFailure(f)
			}
		}
		if ctx.Err() != nil {
			return
		}
		m.setDialing(f, false, err)
		switch {
		case err == nil:
			continue
		case errors.Is(err, errDuplicate):
			// The other connection is (about to be) registered.
			if !sleep(jitter(time.Second)) {
				return
			}
			continue
		case errors.Is(err, errRequestRecorded):
			wait := jitter(reqRetry)
			reqRetry = nextRequestRetry(reqRetry)
			if !sleep(wait) {
				return
			}
			continue
		}
		wait := jitter(backoff)
		m.mu.Lock()
		backoff = nextBackoff(backoff, f.rec, time.Now())
		m.mu.Unlock()
		if !sleep(wait) {
			return
		}
	}
}

// refused records that we turned down a friend's connection, for their
// status.
func (m *Manager) refused(id identity.PeerID, err error) {
	m.mu.Lock()
	f, ok := m.friends[id]
	changed := ok && f.sess == nil && (f.lastErr != err.Error() || !f.incompatible)
	if changed {
		f.requestSent, f.requestVia, f.lastErr, f.incompatible = false, identity.PeerID{}, err.Error(), true
	}
	m.mu.Unlock()
	if changed {
		m.emit(Event{Kind: FriendChanged, ID: id})
	}
}

func (m *Manager) setDialing(f *friend, dialing bool, err error) {
	m.mu.Lock()
	if m.friends[f.rec.ID] != f {
		m.mu.Unlock()
		return
	}
	changed := f.dialing != dialing
	f.dialing = dialing
	if !dialing {
		req := errors.Is(err, errRequestRecorded)
		var msg string
		if err != nil && !errors.Is(err, errDuplicate) && !req {
			msg = err.Error()
		}
		var np *newerProtocolError
		incompatible := errors.As(err, &np)
		var via identity.PeerID
		var fe *forwardedError
		if errors.As(err, &fe) {
			via = fe.by
		}
		changed = changed || f.requestSent != req || f.requestVia != via || f.lastErr != msg || f.incompatible != incompatible
		if f.sess == nil {
			f.requestSent, f.requestVia, f.lastErr, f.incompatible = req, via, msg, incompatible
		}
	}
	id := f.rec.ID
	m.mu.Unlock()
	if changed {
		m.emit(Event{Kind: FriendChanged, ID: id})
	}
}

type dialResult struct {
	conn   *quic.Conn
	target string // the friend's address, as listed
	ip     string // which of its addresses, if target is a DNS name
	err    error
}

// dialFriend tries every known address of a friend at once (staggered) and
// keeps the first connection that completes the handshake.
func (m *Manager) dialFriend(ctx context.Context, f *friend) error {
	m.mu.Lock()
	var lan string
	if f.lanAddr.IsValid() && time.Since(f.lanAt) < lanFresh {
		lan = f.lanAddr.String()
	}
	targets := dialTargets(lan, f.rec.LastAddr, f.rec.Addresses)
	m.mu.Unlock()
	if len(targets) == 0 {
		return errNoAddresses
	}
	via := "direct"
	if lan != "" {
		via = "lan" // when that address wins; see dialAddrs
	}
	return m.dialAddrs(ctx, f, targets, via, lan)
}

// dialAddrs tries the given addresses of a friend at once (staggered),
// keeps the first connection that completes the handshake and registers
// it. A DNS name counts as all of its addresses, since often only one of
// them works (IPv4 forwarded on the router, IPv6 blocked). A connection made
// to lanTarget is recorded as via "lan", others as via.
func (m *Manager) dialAddrs(ctx context.Context, f *friend, targets []string, via, lanTarget string) error {
	m.mu.Lock()
	pub := ed25519.PublicKey(f.rec.PublicKey)
	id := f.rec.ID
	m.mu.Unlock()
	if len(targets) == 0 {
		return errNoAddresses
	}

	dctx, cancel := context.WithTimeout(ctx, dialTimeout)
	results := make(chan dialResult, len(targets)*maxNameAddrs)
	// An address listed both as an IP and through a name is dialed once, as
	// the IP: that needs no lookup, and lanTarget is one.
	claimed := newDialClaims(targets)
	var wg sync.WaitGroup
	for i, target := range targets {
		wg.Go(func() {
			m.dialTarget(dctx, target, time.Duration(i)*dialStagger, pub, claimed, results)
		})
	}
	go func() {
		wg.Wait()
		close(results)
	}()
	var conn *quic.Conn
	var connAddr string
	var errs []error
	for r := range results {
		if r.err == nil {
			conn, connAddr = r.conn, r.target
			break
		}
		label := r.target
		if r.ip != "" {
			label += " (" + r.ip + ")"
		}
		errs = append(errs, fmt.Errorf("%s: %w", label, closeReason(r.err)))
	}
	cancel()
	go func() {
		for r := range results {
			if r.conn != nil {
				r.conn.CloseWithError(codeNormal, "")
			}
		}
	}()
	if conn == nil {
		return summarizeDialErrors(errs)
	}
	if lanTarget != "" && connAddr != lanTarget && via == "lan" {
		via = "direct"
	}
	if m.directSession(id) != nil {
		// A connection from them (or another attempt of ours) got there
		// first; keep it rather than replace it.
		conn.CloseWithError(codeNormal, "")
		return nil
	}
	return m.handshake(ctx, id, conn, via, nil)
}

// handshake exchanges Hellos on a connection we dialed and registers it.
func (m *Manager) handshake(ctx context.Context, id identity.PeerID, conn *quic.Conn, via string, link *relayLink) error {
	st, err := conn.OpenStreamSync(ctx)
	if err != nil {
		conn.CloseWithError(codeProtocol, "")
		return closeReason(err)
	}
	if err := writeFrame(st, m.hello(conn)); err != nil {
		conn.CloseWithError(codeProtocol, "")
		return closeReason(err)
	}
	h, err := readHello(st)
	if err != nil {
		conn.CloseWithError(codeProtocol, "")
		return closeReason(err)
	}
	if err := checkProtocol(h); err != nil {
		conn.CloseWithError(codeIncompatible, "")
		return err
	}
	_, err = m.register(id, conn, st, h, true, via, link)
	return err
}

// dialClaims are the addresses one dialAddrs call has taken on already.
type dialClaims struct {
	mu   sync.Mutex
	seen map[netip.AddrPort]bool
}

// newDialClaims claims the targets that are IP addresses.
func newDialClaims(targets []string) *dialClaims {
	c := &dialClaims{seen: map[netip.AddrPort]bool{}}
	for _, t := range targets {
		if ap, err := netip.ParseAddrPort(t); err == nil {
			c.claim(ap)
		}
	}
	return c
}

// claim reports whether ap was still free.
func (c *dialClaims) claim(ap netip.AddrPort) bool {
	ap = netip.AddrPortFrom(ap.Addr().Unmap(), ap.Port())
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.seen[ap] {
		return false
	}
	c.seen[ap] = true
	return true
}

// dialTarget dials one of a friend's addresses after delay and sends the
// outcome to results; for a DNS name, one for each address dialed. Names
// are resolved during the delay, so a slow DNS server holds up only them.
func (m *Manager) dialTarget(ctx context.Context, target string, delay time.Duration, pub ed25519.PublicKey, claimed *dialClaims, results chan<- dialResult) {
	start := time.NewTimer(delay)
	defer start.Stop()
	wait := func(t *time.Timer) bool {
		select {
		case <-t.C:
			return true
		case <-ctx.Done():
			results <- dialResult{target: target, err: ctx.Err()}
			return false
		}
	}
	if ap, err := netip.ParseAddrPort(target); err == nil {
		if wait(start) {
			conn, err := m.dial(ctx, ap, pub)
			results <- dialResult{conn: conn, target: target, err: err}
		}
		return
	}
	aps, err := m.resolveTarget(ctx, target)
	if err != nil {
		results <- dialResult{target: target, err: err}
		return
	}
	if !wait(start) {
		return
	}
	var wg sync.WaitGroup
	defer wg.Wait()
	dialed := false
	for _, ap := range aps {
		if !claimed.claim(ap) {
			continue
		}
		if dialed && !wait(time.NewTimer(dialStagger)) {
			return
		}
		dialed = true
		wg.Go(func() {
			conn, err := m.dial(ctx, ap, pub)
			results <- dialResult{conn: conn, target: target, ip: ap.Addr().String(), err: err}
		})
	}
}

// resolveTarget looks up the addresses to dial for a DNS name and port.
func (m *Manager) resolveTarget(ctx context.Context, target string) ([]netip.AddrPort, error) {
	host, portStr, err := net.SplitHostPort(target)
	if err != nil {
		return nil, err
	}
	port, err := strconv.ParseUint(portStr, 10, 16)
	if err != nil {
		return nil, err
	}
	lookup := m.opts.lookupIP
	if lookup == nil {
		lookup = func(ctx context.Context, host string) ([]netip.Addr, error) {
			return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		}
	}
	ips, err := lookup(ctx, host)
	if err != nil {
		return nil, err
	}
	local := m.listenAddr().Addr()
	ips = pickDialAddrs(ips, local)
	if len(ips) == 0 {
		return nil, fmt.Errorf("%s has no address of the same IP version as our socket (%s)", host, local)
	}
	aps := make([]netip.AddrPort, len(ips))
	for i, ip := range ips {
		aps[i] = netip.AddrPortFrom(ip, uint16(port))
	}
	return aps, nil
}

func (m *Manager) dial(ctx context.Context, ap netip.AddrPort, pub ed25519.PublicKey) (*quic.Conn, error) {
	if local := m.listenAddr().Addr(); !canSendTo(local, ap.Addr()) {
		return nil, fmt.Errorf("not of the same IP version as our socket (%s)", local)
	}
	if m.opts.canDial != nil && !m.opts.canDial(ap) {
		return nil, errors.New("blocked (test)")
	}
	tr := m.transport()
	if tr == nil {
		return nil, errors.New("not listening")
	}
	return tr.Dial(ctx, net.UDPAddrFromAddrPort(ap), m.clientTLS(pub), m.quicConf)
}

// canSendTo reports whether a socket bound to local can send to ip: always
// if it's bound to :: (dual-stack), else if they're the same IP version.
func canSendTo(local, ip netip.Addr) bool {
	local = local.Unmap()
	dualStack := !local.IsValid() || (local.IsUnspecified() && local.Is6())
	return dualStack || ip.Unmap().Is4() == local.Is4()
}

// pickDialAddrs picks which of a DNS name's addresses to dial from a socket
// bound to local, and in which order: at most maxNameAddrs of those it can
// send to, alternating between IPv6 and IPv4 so that neither version uses
// up the limit. The resolver's first choice stays first.
func pickDialAddrs(ips []netip.Addr, local netip.Addr) []netip.Addr {
	var first, second []netip.Addr // of the first address's version, and the other
	for _, ip := range ips {
		ip = ip.Unmap()
		if !canSendTo(local, ip) || slices.Contains(first, ip) || slices.Contains(second, ip) {
			continue
		}
		if len(first) == 0 || first[0].Is4() == ip.Is4() {
			first = append(first, ip)
		} else {
			second = append(second, ip)
		}
	}
	var out []netip.Addr
	for i := range max(len(first), len(second)) {
		if i < len(first) {
			out = append(out, first[i])
		}
		if i < len(second) {
			out = append(out, second[i])
		}
	}
	return out[:min(len(out), maxNameAddrs)]
}

// summarizeDialErrors prefers a meaningful answer over timeouts on other
// addresses: a refusal says that one address did reach them. Otherwise it
// keeps every address's reason, which is all there is to go on when none
// worked.
func summarizeDialErrors(errs []error) error {
	for _, want := range []error{errRequestRecorded, errNotFriends, errDuplicate} {
		for _, e := range errs {
			if errors.Is(e, want) {
				return want
			}
		}
	}
	for _, e := range errs {
		if errors.Is(e, errRefused) {
			return e
		}
	}
	if len(errs) == 1 {
		return errs[0]
	}
	reasons := make([]string, len(errs))
	for i, e := range errs {
		reasons[i] = e.Error()
	}
	return fmt.Errorf("could not reach any of %d addresses (%s)", len(errs), strings.Join(reasons, "; "))
}
