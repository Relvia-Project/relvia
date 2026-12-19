// SPDX-License-Identifier: GPL-3.0-or-later

package daemon

import (
	"context"
	"encoding/json"
	"log/slog"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/api"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/buildinfo"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/config"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/control"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/store"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/update"
)

const (
	// settingUpdateCheck turns the daily update check on ("true") or off;
	// until set, the config file's [update] check applies (default off).
	settingUpdateCheck = "update.check"
	// settingUpdateState keeps the checker's state (update.State, JSON)
	// between runs, so a restart neither forgets the result nor checks
	// again early.
	settingUpdateState = "update.state"
)

type updates struct {
	db      *store.Store
	srv     *control.Server
	log     *slog.Logger
	version string
	c       *update.Checker
}

// newUpdates loads the update setting and state and creates the checker
// (started by start).
func newUpdates(ctx context.Context, db *store.Store, srv *control.Server, log *slog.Logger,
	cfg config.UpdateConfig, manifestURL, version string) (*updates, error) {
	// Unlike the network switches, off unless turned on.
	on := cfg.Check != nil && *cfg.Check
	if v, set, err := db.Setting(ctx, settingUpdateCheck); err != nil {
		return nil, err
	} else if set {
		on = v == "true"
	}
	var st update.State
	if v, ok, err := db.Setting(ctx, settingUpdateState); err != nil {
		return nil, err
	} else if ok {
		if err := json.Unmarshal([]byte(v), &st); err != nil {
			log.Warn("ignoring unreadable update state", "error", err)
			st = update.State{}
		}
	}
	if manifestURL == "" {
		manifestURL = update.DefaultURL
	}
	u := &updates{db: db, srv: srv, log: log, version: version}
	var err error
	u.c, err = update.New(update.Options{
		URL: manifestURL, Version: version, Enabled: on, Initial: st, Log: log,
		Save: func(st update.State) {
			b, _ := json.Marshal(st)
			// The daemon's context may be ending; the state is still worth
			// keeping, and the store closes only after the checker stops.
			if err := db.SetSetting(context.Background(), settingUpdateState, string(b)); err != nil {
				log.Warn("couldn't save the update state", "error", err)
			}
		},
		Changed: func(update.State) { u.broadcast() },
	})
	if err != nil {
		return nil, err
	}
	return u, nil
}

func (u *updates) register(srv *control.Server) {
	srv.Register("update.status", func(context.Context, *control.Session, json.RawMessage) (any, error) {
		return u.status(), nil
	})
	srv.Register("update.setSettings", u.setSettings)
	srv.Register("update.checkNow", func(ctx context.Context, _ *control.Session, _ json.RawMessage) (any, error) {
		u.c.CheckNow(ctx)
		return u.status(), nil
	})
}

func (u *updates) setSettings(ctx context.Context, _ *control.Session, p json.RawMessage) (any, error) {
	var req api.UpdateSettings
	if err := control.DecodeParams(p, &req); err != nil {
		return nil, err
	}
	if req.Check != nil {
		v := "false"
		if *req.Check {
			v = "true"
		}
		if err := u.db.SetSetting(ctx, settingUpdateCheck, v); err != nil {
			return nil, err
		}
		u.c.SetEnabled(*req.Check)
		u.log.Info("update check", "on", *req.Check)
		u.broadcast()
	}
	return u.status(), nil
}

func (u *updates) broadcast() {
	u.srv.Broadcast("update.changed", u.status())
}

func (u *updates) status() api.UpdateStatus {
	st := u.c.State()
	on := u.c.Enabled()
	out := api.UpdateStatus{
		Check:       on,
		ManifestURL: u.c.URL(),
		Current:     u.version,
		Packaging:   buildinfo.Packaging,
		Latest:      st.Latest,
		Released:    st.Released,
		URL:         st.URL,
		Security:    st.Security,
		Available:   update.Newer(st.Latest, u.version),
		CheckedAt:   timeOrNil(st.CheckedAt),
		Error:       st.Error,
	}
	if st.Error != "" {
		out.ErrorAt = timeOrNil(st.AttemptAt)
	}
	if on {
		out.NextCheck = timeOrNil(u.c.Next())
	}
	return out
}

// start begins the schedule; stop ends it.
func (u *updates) start(ctx context.Context) { u.c.Start(ctx) }
func (u *updates) stop()                     { u.c.Stop() }
