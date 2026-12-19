// SPDX-License-Identifier: GPL-3.0-or-later

package daemon

import (
	"context"
	"encoding/json"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/control"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/store"
)

// settingSetupDone records that first-run setup was finished (or skipped),
// so the GUI's setup wizard isn't offered again.
const settingSetupDone = "setup.done"

// registerSetup loads whether setup is done and serves daemon.setupComplete.
// A daemon that already has friends or shares (set up before the wizard
// existed, or by hand) counts as set up.
func (d *daemon) registerSetup(ctx context.Context, srv *control.Server, db *store.Store) error {
	_, done, err := db.Setting(ctx, settingSetupDone)
	if err != nil {
		return err
	}
	if !done {
		friends, err := db.Friends(ctx)
		if err != nil {
			return err
		}
		shares, err := db.Shares(ctx)
		if err != nil {
			return err
		}
		if len(friends) > 0 || len(shares) > 0 {
			if err := db.SetSetting(ctx, settingSetupDone, "1"); err != nil {
				return err
			}
			done = true
		}
	}
	d.setupDone.Store(done)

	srv.Register("daemon.setupComplete", func(ctx context.Context, _ *control.Session, _ json.RawMessage) (any, error) {
		if err := db.SetSetting(ctx, settingSetupDone, "1"); err != nil {
			return nil, err
		}
		d.setupDone.Store(true)
		return d.status(), nil
	})
	return nil
}
