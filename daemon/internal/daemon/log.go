// SPDX-License-Identifier: GPL-3.0-or-later

package daemon

import (
	"context"
	"encoding/json"
	"log/slog"
	"strings"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/api"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/config"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/control"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/logging"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/store"
)

// settingLogLevel holds a log level chosen with log.setLevel. It wins over
// the config file, but not over --log-level on the command line.
const settingLogLevel = "log.level"

// levelName is the API name of a log level.
func levelName(l slog.Level) string {
	switch {
	case l <= slog.LevelDebug:
		return "debug"
	case l <= slog.LevelInfo:
		return "info"
	case l <= slog.LevelWarn:
		return "warn"
	}
	return "error"
}

// registerLog applies a stored log level and serves log.tail and
// log.setLevel.
func (d *daemon) registerLog(ctx context.Context, srv *control.Server, db *store.Store) error {
	lv, tail := d.opts.LogLevel, d.opts.LogTail
	if !d.opts.LogLevelForced {
		v, ok, err := db.Setting(ctx, settingLogLevel)
		if err != nil {
			return err
		}
		if ok {
			if l, err := config.ParseLevel(v); err == nil {
				lv.Set(l)
			}
		}
	}

	srv.Register("log.tail", func(_ context.Context, _ *control.Session, p json.RawMessage) (any, error) {
		var req api.LogTailParams
		if len(p) > 0 {
			var err error
			if req, err = decode[api.LogTailParams](p); err != nil {
				return nil, err
			}
		}
		if req.Max <= 0 || req.Max > logging.RingLines {
			req.Max = logging.RingLines
		}
		lines, next := tail.After(req.After, req.Max)
		out := api.LogTail{Lines: make([]api.LogLine, len(lines)), Next: next, Level: levelName(lv.Level())}
		for i, l := range lines {
			out.Lines[i] = api.LogLine{Seq: l.Seq, Text: l.Text}
		}
		return out, nil
	})
	srv.Register("log.setLevel", func(ctx context.Context, s *control.Session, p json.RawMessage) (any, error) {
		req, err := decode[api.LogLevelParams](p)
		if err != nil {
			return nil, err
		}
		l, err := config.ParseLevel(req.Level)
		if err != nil || strings.TrimSpace(req.Level) == "" {
			return nil, control.InvalidParams("level must be debug, info, warn or error")
		}
		if err := db.SetSetting(ctx, settingLogLevel, levelName(l)); err != nil {
			return nil, err
		}
		if lv.Level() != l {
			d.opts.Log.Info("log level changed", "level", levelName(l), "session", s.ID)
			lv.Set(l)
		}
		return api.LogTail{Lines: []api.LogLine{}, Level: levelName(l)}, nil
	})
	return nil
}
