// SPDX-License-Identifier: GPL-3.0-or-later

package daemon

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/api"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/update"
)

func TestUpdateCheck(t *testing.T) {
	var hits atomic.Int32
	var body atomic.Value
	body.Store(`{"version":"1.4.0","released":"2027-02-01","url":"/releases/1.4.0"}`)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Write([]byte(body.Load().(string)))
	}))
	t.Cleanup(srv.Close)

	dir := t.TempDir()
	asRelease := func(v string) func(*Options) {
		return func(o *Options) { o.UpdateURL = srv.URL + "/update/v1.json"; o.version = v }
	}
	c, stop := startDaemonWith(t, dir, "", asRelease("1.3.2"))

	st := call[api.UpdateStatus](t, c, "update.status", nil)
	if st.Check || st.Latest != "" || st.Available || st.CheckedAt != nil || st.NextCheck != nil {
		t.Fatalf("a new daemon: %+v", st)
	}
	if st.Current != "1.3.2" || st.ManifestURL != srv.URL+"/update/v1.json" {
		t.Errorf("a new daemon: %+v", st)
	}

	// Check Now works with the daily check off: the user asked.
	var n notifications
	n.attach(c)
	call[api.SubscribeResult](t, c, "daemon.subscribe", api.SubscribeParams{Topics: []string{"update"}})
	st = call[api.UpdateStatus](t, c, "update.checkNow", nil)
	if !st.Available || st.Latest != "1.4.0" || st.Released != "2027-02-01" || st.CheckedAt == nil || st.Error != "" {
		t.Fatalf("after checkNow: %+v", st)
	}
	if st.URL != srv.URL+"/releases/1.4.0" {
		t.Errorf("url %q", st.URL)
	}
	if hits.Load() != 1 {
		t.Errorf("%d requests", hits.Load())
	}
	eventually(t, "update.changed", func() bool {
		return n.has(func(m string, p json.RawMessage) bool {
			var ev api.UpdateStatus
			return m == "update.changed" && json.Unmarshal(p, &ev) == nil && ev.Latest == "1.4.0"
		})
	})

	// Turning the check on schedules one; it's kept across a restart.
	on := true
	st = call[api.UpdateStatus](t, c, "update.setSettings", api.UpdateSettings{Check: &on})
	if !st.Check || st.NextCheck == nil {
		t.Errorf("after turning it on: %+v", st)
	}
	stop()
	c, stop = startDaemonWith(t, dir, "", asRelease("1.3.2"))
	st = call[api.UpdateStatus](t, c, "update.status", nil)
	if !st.Check || st.Latest != "1.4.0" || !st.Available || st.CheckedAt == nil {
		t.Errorf("after a restart: %+v", st)
	}
	// The result from before the restart is recent, so the next scheduled
	// check is about a day off, not in a few minutes.
	if st.NextCheck == nil || st.NextCheck.Sub(*st.CheckedAt).Hours() < 20 {
		t.Errorf("next check %v after a check at %v", st.NextCheck, st.CheckedAt)
	}
	if hits.Load() != 1 {
		t.Errorf("a restart fetched again (%d requests)", hits.Load())
	}
	stop()

	// Updated to that release: nothing available.
	c, stop = startDaemonWith(t, dir, "", asRelease("1.4.0"))
	if st = call[api.UpdateStatus](t, c, "update.status", nil); st.Available {
		t.Errorf("running the latest release: %+v", st)
	}
	stop()

	// A build that isn't a release never reports an update.
	c, _ = startDaemonWith(t, dir, "", asRelease("0.0.0-dev"))
	if st = call[api.UpdateStatus](t, c, "update.status", nil); st.Available || st.Latest != "1.4.0" {
		t.Errorf("a dev build: %+v", st)
	}
	off := false
	if st = call[api.UpdateStatus](t, c, "update.setSettings", api.UpdateSettings{Check: &off}); st.Check || st.NextCheck != nil {
		t.Errorf("after turning it off: %+v", st)
	}
}

func TestUpdateCheckConfig(t *testing.T) {
	on := true
	c, _ := startDaemonWith(t, t.TempDir(), "", func(o *Options) {
		o.Config.Update.Check = &on
		o.UpdateURL = "http://127.0.0.1:1/never-fetched-this-soon"
	})
	st := call[api.UpdateStatus](t, c, "update.status", nil)
	if !st.Check {
		t.Error("[update] check = true in the config didn't turn the check on")
	}
	if !strings.HasPrefix(st.ManifestURL, "http://127.0.0.1:1/") {
		t.Errorf("manifest URL %q", st.ManifestURL)
	}

	// Without an override, release builds read the project's manifest.
	c = startDaemon(t, "")
	if st = call[api.UpdateStatus](t, c, "update.status", nil); st.ManifestURL != update.DefaultURL || st.Check {
		t.Errorf("defaults: %+v", st)
	}
}

func TestUpdateFeature(t *testing.T) {
	c := startDaemon(t, "")
	st := call[api.Status](t, c, "daemon.status", nil)
	found := false
	for _, f := range st.Features {
		found = found || f == "update"
	}
	if !found {
		t.Errorf("daemon.status features %v lack \"update\"", st.Features)
	}
}
