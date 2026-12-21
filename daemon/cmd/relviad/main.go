// SPDX-License-Identifier: GPL-3.0-or-later

// Command relviad is the Relvia daemon: it indexes shares, talks to friends
// and runs transfers. It is controlled by the GUI or the relvia CLI over a
// local JSON-RPC endpoint.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	// CA roots for the update check where the system has none (the
	// Docker image is built from scratch). Used only then.
	_ "golang.org/x/crypto/x509roots/fallback"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/buildinfo"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/config"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/control"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/daemon"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/instance"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/logging"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/update"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/winsvc"
)

// remoteListenEnv forces remote control on, e.g. in a Docker image.
const remoteListenEnv = "RELVIA_REMOTE_LISTEN"

// peerListenEnv overrides the peer (UDP) address from the config file.
const peerListenEnv = "RELVIA_PEER_LISTEN"

// downloadDirEnv is the download folder used until one is chosen, when the
// config file doesn't set one (e.g. /downloads in the Docker image).
const downloadDirEnv = "RELVIA_DOWNLOAD_DIR"

// updateURLEnv replaces the update manifest's URL, for testing. Release
// builds ignore it, so nothing can point them elsewhere.
const updateURLEnv = "RELVIA_UPDATE_URL"

func main() {
	var err error
	if len(os.Args) > 1 && os.Args[1] == "service" {
		err = serviceCommand(os.Args[2:])
	} else {
		err = run()
	}
	if errors.Is(err, flag.ErrHelp) {
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "relviad:", err)
		os.Exit(1)
	}
}

// daemonArgs are the command-line settings of a daemon.
type daemonArgs struct {
	home, endpoint, logLevel, remoteAddr, peerAddr string
	quiet                                          bool
	// service: run as the Windows service (PLAN.md §2b).
	service bool
}

func run() error {
	var (
		a           daemonArgs
		showVersion = flag.Bool("version", false, "print version and exit")
	)
	flag.StringVar(&a.home, "home", "", "use this directory for all daemon data (overrides "+config.HomeEnv+")")
	flag.StringVar(&a.endpoint, "endpoint", "", "local control endpoint (default: platform-specific)")
	flag.StringVar(&a.logLevel, "log-level", "", "log level: debug, info, warn, error (overrides config)")
	flag.StringVar(&a.remoteAddr, "remote-listen", "", "enable remote control on this address (e.g. :47531), overriding the saved setting (also "+remoteListenEnv+")")
	flag.StringVar(&a.peerAddr, "peer-listen", "", "UDP address for friend connections, overriding the config file (also "+peerListenEnv+")")
	flag.BoolVar(&a.quiet, "quiet", false, "don't log to stderr")
	flag.Usage = func() {
		fmt.Fprintf(flag.CommandLine.Output(), "Usage: relviad [flags]\n       relviad service run\n\nFlags:\n")
		flag.PrintDefaults()
	}
	flag.Parse()
	if *showVersion {
		fmt.Println("relviad", buildinfo.Version)
		return nil
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return runDaemon(ctx, a)
}

// runDaemon runs the daemon until ctx is cancelled or a client stops it.
func runDaemon(ctx context.Context, a daemonArgs) error {
	paths, err := config.ResolvePaths(a.home)
	if err != nil {
		return err
	}
	if err := paths.EnsureDirs(); err != nil {
		return err
	}

	// Take the lock before touching the log file, so a second instance can't
	// write into the running daemon's log.
	lock, err := instance.Acquire(paths.LockFile())
	if err != nil {
		return fmt.Errorf("%w (data dir %s)", err, paths.DataDir)
	}
	defer lock.Release()

	// Crash reports go to the log folder as well: started by the GUI, the
	// service manager or at sign-in, the daemon's stderr goes nowhere.
	prevCrash, crashErr := logging.CaptureCrashes(paths.LogDir)

	// Config warnings are collected until the logger exists.
	var warnings [][]any
	cfg, err := config.Load(paths.ConfigFile(), func(msg string, args ...any) {
		warnings = append(warnings, append([]any{msg}, args...))
	})
	if err != nil {
		return err
	}
	if a.logLevel != "" {
		cfg.Log.Level = a.logLevel
	}
	if dir := os.Getenv(downloadDirEnv); dir != "" && cfg.Transfers.DownloadDir == "" {
		cfg.Transfers.DownloadDir = dir
	}
	if a.service && cfg.Transfers.DownloadDir == "" {
		// Not the service account's own profile: the members of the
		// service's group can reach this one.
		cfg.Transfers.DownloadDir = winsvc.DownloadDir(paths.DataDir)
	}
	level, err := config.ParseLevel(cfg.Log.Level)
	if err != nil {
		return err
	}
	lg := logging.Setup(logging.Options{Level: level, LogDir: paths.LogDir, Stderr: !a.quiet})
	defer lg.Close()
	log := lg.Logger
	slog.SetDefault(log)
	for _, w := range warnings {
		log.Warn(w[0].(string), w[1:]...)
	}
	if crashErr != nil {
		log.Warn("crash reports may not be kept", "err", crashErr)
	}
	if prevCrash != "" {
		log.Warn("relviad crashed the last time it ran", "report", prevCrash)
	}

	ep := a.endpoint
	if ep == "" {
		ep = cfg.Control.Endpoint
	}
	if ep == "" {
		ep = control.DefaultEndpoint(paths)
	}

	rl := a.remoteAddr
	if rl == "" {
		rl = os.Getenv(remoteListenEnv)
	}
	pl := a.peerAddr
	if pl == "" {
		pl = os.Getenv(peerListenEnv)
	}
	var updateURL string
	if u := os.Getenv(updateURLEnv); u != "" {
		if update.IsRelease(buildinfo.Version) {
			log.Warn("ignoring " + updateURLEnv + " in a release build")
		} else {
			updateURL = u
		}
	}
	if err := daemon.Run(ctx, daemon.Options{
		Paths: paths, Config: cfg, Endpoint: ep, Log: log, LogLevel: lg.Level, LogTail: lg.Tail, LogLevelForced: a.logLevel != "",
		RemoteListen: rl, PeerListen: pl, UpdateURL: updateURL, Service: a.service,
	}); err != nil {
		log.Error("daemon failed", "err", err)
		return err
	}
	return nil
}
