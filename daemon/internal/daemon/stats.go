// SPDX-License-Identifier: GPL-3.0-or-later

package daemon

import (
	"context"
	"encoding/json"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/api"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/control"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/stats"
)

// registerStats serves stats.get.
func registerStats(srv *control.Server, s *stats.Stats) {
	srv.Register("stats.get", func(context.Context, *control.Session, json.RawMessage) (any, error) {
		t := s.Totals()
		return api.Stats{Since: t.Since, SentBytes: t.Sent, ReceivedBytes: t.Received, RelayedBytes: t.Relayed,
			PeakSentPerSec: t.PeakSent, PeakReceivedPerSec: t.PeakReceived}, nil
	})
}
