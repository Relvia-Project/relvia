// SPDX-License-Identifier: GPL-3.0-or-later

// Package daemon wires the daemon's components together.
package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/quic-go/quic-go"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/api"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/buildinfo"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/config"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/control"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/filelist"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/identity"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/logging"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/peer"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/remote"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/stats"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/store"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/tlsutil"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/transfer"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/winsvc"
	"git.drakia.xyz/Relvia/relvia/daemon/proto"
)

// streamUnknown resets a peer stream of a kind we don't serve.
const streamUnknown quic.StreamErrorCode = 1

// shutdownDelay gives the daemon.shutdown reply time to reach the client
// before sessions are closed.
const shutdownDelay = 200 * time.Millisecond

// Options configure Run.
type Options struct {
	Paths    config.Paths
	Config   config.Config
	Endpoint string // local control endpoint
	Log      *slog.Logger
	// LogLevel and LogTail, if set, let clients change the log level and
	// read recent lines (log.setLevel, log.tail).
	LogLevel *slog.LevelVar
	LogTail  *logging.Ring
	// LogLevelForced means the level was given on the command line, so a
	// level stored by log.setLevel is not applied at start.
	LogLevelForced bool

	// RemoteListen, if set, forces remote control on at this address
	// (--remote-listen / RELVIA_REMOTE_LISTEN, e.g. for Docker).
	RemoteListen string

	// PeerListen, if set, overrides the config's peer address
	// (--peer-listen / RELVIA_PEER_LISTEN; tests use 127.0.0.1:0).
	PeerListen string

	// UpdateURL, if set, replaces the update manifest's URL
	// (RELVIA_UPDATE_URL, honoured only by builds that aren't releases).
	UpdateURL string

	// Ready, if set, is called once the control endpoint is listening.
	Ready func()

	// Service means the daemon runs as the Windows service:
	// its endpoint is open to the members of winsvc.Group, and
	// daemon.shutdown is refused, as the service manager stops it.
	Service bool
	// serviceGroup, if set, replaces winsvc.Group's SID (tests).
	serviceGroup string

	// version, if set, replaces buildinfo.Version for the update check
	// (tests pretend to be a release).
	version string

	// beforeChunk, if set, is called before each chunk request from a
	// friend is served: tests hold uploads with it.
	beforeChunk func()
	// listServe, if set, is called when a friend asks for our file list:
	// before it's served (holding its slot), or once refused as busy.
	listServe func(busy bool)
	// listBatch, if set, is called before each batch of a friend's file
	// list is stored (full: part of a snapshot); an error fails the
	// transfer.
	listBatch func(full bool) error
}

type daemon struct {
	opts    Options
	started time.Time
	stop    context.CancelFunc
	// restarting makes Run start over once this run has stopped (after an
	// identity import).
	restarting atomic.Bool
	// setupDone: first-run setup was finished (daemon.setupComplete).
	setupDone atomic.Bool
}

// identityKeyFile is the identity key's file name in the data directory.
const identityKeyFile = "identity-key.pem"

// listenControl opens the local control endpoint: the service's shared
// pipe, or one only our user can reach.
func listenControl(opts Options) (net.Listener, error) {
	if !opts.Service {
		return control.ListenLocal(opts.Endpoint)
	}
	group := opts.serviceGroup
	if group == "" {
		var err error
		if group, err = winsvc.GroupSID(); err != nil {
			// Never fall back to a wider ACL.
			return nil, err
		}
	}
	return control.ListenShared(opts.Endpoint, group)
}

// Run starts the daemon and blocks until ctx is cancelled or a client calls
// daemon.shutdown.
func Run(ctx context.Context, opts Options) error {
	if opts.LogLevel == nil {
		opts.LogLevel = new(slog.LevelVar)
	}
	if opts.LogTail == nil {
		opts.LogTail = logging.NewRing(logging.RingLines)
	}
	for {
		restart, err := run(ctx, opts)
		if err != nil || !restart || ctx.Err() != nil {
			return err
		}
		opts.Log.Info("restarting")
		opts.Ready = nil // only the first run is waited for
	}
}

// restart stops this run after a moment (so replies reach clients) and
// starts another.
func (d *daemon) restart() {
	d.restarting.Store(true)
	time.AfterFunc(shutdownDelay, d.stop)
}

func run(ctx context.Context, opts Options) (restart bool, err error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	db, err := store.Open(ctx, filepath.Join(opts.Paths.DataDir, "relvia.db"))
	if err != nil {
		return false, err
	}
	defer db.Close()
	// Whatever gets started is stopped when run returns, on every path:
	// the context is cancelled, then each stop runs, in reverse order, so
	// nothing still writes to the database when it closes (deferred
	// above, so it runs after this). Each stop is registered once its
	// component exists, and is safe to call even if it never started.
	var stops []func()
	defer func() {
		cancel()
		for i := len(stops) - 1; i >= 0; i-- {
			stops[i]()
		}
	}()
	onStop := func(f func()) { stops = append(stops, f) }

	cert, err := tlsutil.LoadOrCreate(
		filepath.Join(opts.Paths.DataDir, "control-cert.pem"),
		filepath.Join(opts.Paths.DataDir, "control-key.pem"),
		"relvia-daemon")
	if err != nil {
		return false, fmt.Errorf("control certificate: %w", err)
	}

	id, err := identity.LoadOrCreate(filepath.Join(opts.Paths.DataDir, identityKeyFile))
	if err != nil {
		return false, fmt.Errorf("identity: %w", err)
	}

	d := &daemon{opts: opts, started: time.Now(), stop: cancel}
	srv := control.NewServer(opts.Log.With("component", "control"))
	onStop(srv.Wait) // last: handlers may use everything else
	d.register(srv)
	if err := d.registerLog(ctx, srv, db); err != nil {
		return false, err
	}
	if err := d.registerSetup(ctx, srv, db); err != nil {
		return false, err
	}
	registerFS(srv)
	st, err := stats.Load(ctx, opts.Log.With("component", "stats"), db)
	if err != nil {
		return false, err
	}
	registerStats(srv, st, db)
	onStop(st.Stop) // after everything it counts for

	name, acceptRequests, err := loadFriendSettings(ctx, db)
	if err != nil {
		return false, err
	}
	ns, err := loadNetSettings(ctx, db, opts.Config.Peer, opts.PeerListen)
	if err != nil {
		return false, err
	}
	fr := &friends{id: id, db: db, srv: srv}
	nsvc := &netsvc{db: db, srv: srv, fr: fr, settings: ns}
	// fl and dl are set before the peer manager starts, so its callbacks
	// see them.
	var fl *filelist.Service
	dl := &downloads{db: db, srv: srv, fr: fr, log: opts.Log.With("component", "transfer")}
	onStop(func() { fr.pm.Stop() })
	fr.pm = peer.New(peer.Options{
		Log:            opts.Log.With("component", "peer"),
		Identity:       id,
		Store:          db,
		Listen:         ns.listen,
		Version:        buildinfo.Version,
		Addresses:      ns.addresses,
		PortMapping:    ns.portMapping,
		LANDiscovery:   ns.lanDiscovery,
		Introductions:  ns.introductions,
		STUN:           ns.stun,
		STUNServers:    ns.stunServers,
		Relay:          ns.relay,
		RelayLimit:     ns.relayLimit,
		Relayed:        st.AddRelayed,
		Name:           name,
		AcceptRequests: acceptRequests,
		Features:       []string{filelist.Feature, transfer.Feature, transfer.SwarmFeature},
		OnEvent: func(ev peer.Event) {
			fr.onEvent(ev)
			switch ev.Kind {
			case peer.SessionStarted:
				fl.PeerConnected(ev.ID)
				dl.m.Schedule()
			case peer.SessionEnded:
				dl.m.PeerGone(ev.ID)
			case peer.FriendsChanged:
				fl.FriendsChanged()
				dl.friendsChanged()
			case peer.ReachabilityChanged:
				nsvc.reachabilityChanged()
			}
		},
		OnMessage: func(p identity.PeerID, env *pb.Envelope) {
			if !dl.m.HandleMessage(p, env) {
				fl.HandleMessage(p, env)
			}
		},
		OnStream: func(p identity.PeerID, first *pb.Envelope, st *quic.Stream) {
			if opts.beforeChunk != nil && first.GetChunkRequest() != nil {
				opts.beforeChunk()
			}
			if !fl.HandleStream(p, first, st) && !dl.up.HandleStream(p, first, st) {
				st.CancelRead(streamUnknown)
				st.CancelWrite(streamUnknown)
			}
		},
	})
	fr.register(srv)
	(&backups{fr: fr, dataDir: opts.Paths.DataDir, restart: d.restart}).register(srv)
	nsvc.register(srv)
	version := buildinfo.Version
	if opts.version != "" {
		version = opts.version
	}
	upd, err := newUpdates(ctx, db, srv, opts.Log.With("component", "update"), opts.Config.Update, opts.UpdateURL, version)
	if err != nil {
		return false, err
	}
	upd.register(srv)
	onStop(upd.stop)
	rescan, err := time.ParseDuration(opts.Config.Index.RescanInterval)
	if err != nil {
		return false, fmt.Errorf("config: index.rescan_interval: %w", err)
	}
	sh := newShares(ctx, db, srv, fr, opts.Log.With("component", "index"), opts.Config.Index.Ignore, opts.Config.Index.MaxWatches, rescan, opts.Paths)
	onStop(sh.stop)
	sh.register(srv)
	fl = filelist.New(ctx, filelist.Options{
		Log:     opts.Log.With("component", "filelist"),
		Store:   db,
		Peers:   fr.pm,
		Shares:  sh.all,
		Friends: fr.friendIDs,
		OnChange: func(p identity.PeerID) {
			dl.m.ListsChanged()
			srv.Broadcast("filelist.changed", api.FileListChanged{Friend: p.String()})
			if st, ok := fr.pm.Friend(p); ok {
				srv.Broadcast("friend.status", fr.toAPI(st))
			}
		},
		OnServe: func(_ identity.PeerID, busy bool) {
			if opts.listServe != nil {
				opts.listServe(busy)
			}
		},
		OnBatch: func(_ identity.PeerID, full bool) error {
			if opts.listBatch != nil {
				return opts.listBatch(full)
			}
			return nil
		},
	})
	onStop(fl.Stop)
	fr.fl = fl
	sh.onListChanged = fl.LocalChanged

	ts, err := loadDownloadSettings(ctx, db, opts.Config.Transfers)
	if err != nil {
		return false, err
	}
	dl.sh, dl.fl = sh, fl
	dl.transferSettings = ts
	dl.limits = transfer.NewLimits()
	dl.applyLimits(time.Now())
	dl.up = transfer.NewUploader(ctx, transfer.UploaderOptions{
		Log:      opts.Log.With("component", "upload"),
		Store:    db,
		Shares:   sh.all,
		IsFriend: fr.pm.IsFriend,
		Stale:    sh.stale,
		Partial: func(p identity.PeerID, root []byte, size int64) (transfer.PartialFile, bool) {
			return dl.m.Partial(p, root, size)
		},
		Limits: dl.limits,
		Slots:  ts.uploadSlots,
		Sent:   st.AddSent,
	})
	onStop(dl.up.Close)
	dl.m = transfer.NewManager(ctx, transfer.ManagerOptions{
		Log:            opts.Log.With("component", "download"),
		Store:          db,
		Peers:          fr.pm,
		Friends:        fr.friendIDs,
		MaxActive:      ts.maxActive,
		Limits:         dl.limits,
		HasComplete:    dl.up.Has,
		PartialVisible: dl.partialVisible,
		Completed: func(path string, _ int64, root, chunks []byte) {
			sh.addIndexed(context.WithoutCancel(ctx), path, root, chunks)
		},
		Changed:  dl.changed,
		Received: st.AddReceived,
	})
	// Before the shares stop: completed downloads are added to them.
	onStop(dl.m.Stop)
	dl.register(srv)
	registerFileLists(srv, fr, fl, dl)
	registerNews(srv, fr, fl, dl)
	rm := remote.New(remote.Options{
		Log:          opts.Log.With("component", "remote"),
		Store:        db,
		Server:       srv,
		Cert:         cert,
		ForcedListen: opts.RemoteListen,
	})
	rm.Register(srv)
	onStop(rm.Stop)

	l, err := listenControl(opts)
	if err != nil {
		return false, err
	}
	onStop(func() { l.Close() })
	st.Start(ctx)
	if err := rm.Start(ctx); err != nil {
		return false, err
	}
	if err := fr.pm.Start(ctx); err != nil {
		return false, fmt.Errorf("peer network: %w", err)
	}
	dl.applyFriendLimits()
	if err := sh.start(ctx); err != nil {
		return false, fmt.Errorf("shares: %w", err)
	}
	if err := fl.Start(); err != nil {
		return false, fmt.Errorf("file lists: %w", err)
	}
	if err := dl.m.Start(); err != nil {
		return false, fmt.Errorf("downloads: %w", err)
	}
	upd.start(ctx)
	var loops sync.WaitGroup
	loops.Add(2)
	go func() {
		defer loops.Done()
		dl.progressLoop(ctx)
	}()
	go func() {
		defer loops.Done()
		dl.scheduleLoop(ctx)
	}()
	onStop(loops.Wait)
	opts.Log.Info("relviad started",
		"version", buildinfo.Version, "pid", os.Getpid(),
		"endpoint", opts.Endpoint, "dataDir", opts.Paths.DataDir,
		"peerId", id.ID.Fingerprint())
	if opts.Ready != nil {
		opts.Ready()
	}

	err = srv.Serve(ctx, l, control.ServeOptions{Shared: opts.Service})
	if err != nil {
		return false, fmt.Errorf("control server: %w", err)
	}
	opts.Log.Info("relviad stopped")
	return d.restarting.Load(), nil
}

func (d *daemon) register(srv *control.Server) {
	srv.Register("daemon.status", func(context.Context, *control.Session, json.RawMessage) (any, error) {
		return d.status(), nil
	})
	srv.Register("daemon.shutdown", func(_ context.Context, s *control.Session, _ json.RawMessage) (any, error) {
		if d.opts.Service {
			return nil, &control.Error{Code: control.CodeInvalidRequest,
				Message: "the daemon runs as a Windows service: stop it in Services or with \"sc stop " + winsvc.Name + "\""}
		}
		d.opts.Log.Info("shutdown requested", "session", s.ID)
		time.AfterFunc(shutdownDelay, d.stop)
		return true, nil
	})
	// daemon.restart stops this run and starts another in the same process,
	// so it works wherever the daemon runs (the Windows service, systemd,
	// Docker) and keeps its command line. config.toml isn't read again.
	srv.Register("daemon.restart", func(_ context.Context, s *control.Session, _ json.RawMessage) (any, error) {
		d.opts.Log.Info("restart requested", "session", s.ID)
		d.restart()
		return true, nil
	})
	srv.Register("daemon.subscribe", func(_ context.Context, s *control.Session, p json.RawMessage) (any, error) {
		req, err := decodeSubscribe(p)
		if err != nil {
			return nil, err
		}
		return api.SubscribeResult{Topics: sorted(s.Subscribe(req.Topics))}, nil
	})
	srv.Register("daemon.unsubscribe", func(_ context.Context, s *control.Session, p json.RawMessage) (any, error) {
		req, err := decodeSubscribe(p)
		if err != nil {
			return nil, err
		}
		return api.SubscribeResult{Topics: sorted(s.Unsubscribe(req.Topics))}, nil
	})
}

func (d *daemon) status() api.Status {
	host, _ := os.Hostname()
	return api.Status{
		Version:       buildinfo.Version,
		APIVersion:    buildinfo.APIVersion,
		Features:      append([]string{}, buildinfo.APIFeatures...), // [] rather than null
		OS:            runtime.GOOS,
		Arch:          runtime.GOARCH,
		Hostname:      host,
		PID:           os.Getpid(),
		StartedAt:     d.started.UTC().Truncate(time.Second),
		UptimeSeconds: int64(time.Since(d.started).Seconds()),
		DataDir:       d.opts.Paths.DataDir,
		LogDir:        d.opts.Paths.LogDir,
		SetupDone:     d.setupDone.Load(),
		PathSeparator: string(os.PathSeparator),
		Service:       d.opts.Service,
	}
}

func decodeSubscribe(p json.RawMessage) (api.SubscribeParams, error) {
	var req api.SubscribeParams
	if len(p) == 0 {
		return req, control.InvalidParams("params required: {\"topics\": [...]}")
	}
	if err := json.Unmarshal(p, &req); err != nil {
		return req, control.InvalidParams("invalid params: %v", err)
	}
	return req, nil
}

func sorted(s []string) []string {
	slices.Sort(s)
	return s
}
