// SPDX-License-Identifier: GPL-3.0-or-later

package daemon

import (
	"context"
	"encoding/json"

	"golang.org/x/sync/singleflight"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/api"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/control"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/stats"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/store"
)

// registerStats serves stats.get and stats.network.
func registerStats(srv *control.Server, s *stats.Stats, db *store.Store) {
	srv.Register("stats.get", func(context.Context, *control.Session, json.RawMessage) (any, error) {
		t := s.Totals()
		return api.Stats{Since: t.Since, SentBytes: t.Sent, ReceivedBytes: t.Received, RelayedBytes: t.Relayed,
			PeakSentPerSec: t.PeakSent, PeakReceivedPerSec: t.PeakReceived}, nil
	})
	// Slow with many files, so requests made meanwhile share one calculation.
	var size singleflight.Group
	srv.Register("stats.network", func(ctx context.Context, _ *control.Session, _ json.RawMessage) (any, error) {
		v, err, _ := size.Do("", func() (any, error) {
			files, bytes, err := db.NetworkSize(ctx)
			return api.NetworkSize{Files: files, Bytes: bytes}, err
		})
		return v, err
	})
}
