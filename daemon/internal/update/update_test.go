// SPDX-License-Identifier: GPL-3.0-or-later

package update

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestParseVersion(t *testing.T) {
	for _, tc := range []struct {
		in string
		ok bool
	}{
		{"1.2.3", true}, {"0.0.0", true}, {"10.20.30", true}, {"1000000.0.0", true},
		{"0.0.0-dev", false}, {"1.2.3-rc1", false}, {"v1.2.3", false}, {"1.2", false},
		{"1.2.3.4", false}, {"01.2.3", false}, {"1..3", false}, {"1.2.+3", false},
		{"1.2.-3", false}, {"1000001.0.0", false}, {"99999999999999999999.0.0", false},
		{"", false}, {"1.2.3 ", false}, {"１.2.3", false},
	} {
		if _, ok := ParseVersion(tc.in); ok != tc.ok {
			t.Errorf("ParseVersion(%q) ok = %v, want %v", tc.in, ok, tc.ok)
		}
	}
}

func TestNewer(t *testing.T) {
	for _, tc := range []struct {
		latest, current string
		want            bool
	}{
		{"1.2.4", "1.2.3", true},
		{"1.3.0", "1.2.9", true},
		{"2.0.0", "1.99.99", true},
		{"1.10.0", "1.9.0", true}, // numeric, not text
		{"1.2.3", "1.2.3", false},
		{"1.2.2", "1.2.3", false},
		{"1.2.4", "0.0.0-dev", false}, // dev builds never report an update
		{"1.2.4", "1.2.3-rc1", false},
		{"", "1.2.3", false},
	} {
		if got := Newer(tc.latest, tc.current); got != tc.want {
			t.Errorf("Newer(%q, %q) = %v, want %v", tc.latest, tc.current, got, tc.want)
		}
	}
}

func TestParseManifest(t *testing.T) {
	base, _ := url.Parse("https://relvia.drakai.xyz/update/v1.json")
	const download = "https://relvia.drakai.xyz/download"
	for _, tc := range []struct {
		name, in string
		want     Manifest
		err      string
	}{
		{"full", `{"version":"1.4.0","released":"2027-02-01","url":"https://relvia.drakai.xyz/releases/1.4.0","security":true,"future":[1,2]}`,
			Manifest{Version: "1.4.0", Released: "2027-02-01", URL: "https://relvia.drakai.xyz/releases/1.4.0", Security: true}, ""},
		{"minimal", `{"version":"1.4.0"}`, Manifest{Version: "1.4.0", URL: download}, ""},
		{"host case", `{"version":"1.4.0","url":"https://Relvia.Drakai.XYZ/x"}`, Manifest{Version: "1.4.0", URL: "https://relvia.drakai.xyz/x"}, ""},
		{"foreign host", `{"version":"1.4.0","url":"https://evil.example/relvia"}`, Manifest{Version: "1.4.0", URL: download}, ""},
		{"lookalike host", `{"version":"1.4.0","url":"https://relvia.drakai.xyz.evil.example/"}`, Manifest{Version: "1.4.0", URL: download}, ""},
		{"user info", `{"version":"1.4.0","url":"https://relvia.drakai.xyz@evil.example/"}`, Manifest{Version: "1.4.0", URL: download}, ""},
		{"other scheme", `{"version":"1.4.0","url":"http://relvia.drakai.xyz/x"}`, Manifest{Version: "1.4.0", URL: download}, ""},
		{"javascript", `{"version":"1.4.0","url":"javascript:alert(1)"}`, Manifest{Version: "1.4.0", URL: download}, ""},
		{"relative", `{"version":"1.4.0","url":"/releases/1.4.0"}`, Manifest{Version: "1.4.0", URL: "https://relvia.drakai.xyz/releases/1.4.0"}, ""},
		{"relative path", `{"version":"1.4.0","url":"../releases/1.4.0"}`, Manifest{Version: "1.4.0", URL: "https://relvia.drakai.xyz/releases/1.4.0"}, ""},
		{"scheme-relative", `{"version":"1.4.0","url":"//evil.example/x"}`, Manifest{Version: "1.4.0", URL: download}, ""},
		{"bad date", `{"version":"1.4.0","released":"Feb 1"}`, Manifest{Version: "1.4.0", URL: download}, ""},
		{"no version", `{"url":"https://relvia.drakai.xyz/"}`, Manifest{}, "no version"},
		{"prerelease", `{"version":"1.4.0-rc1"}`, Manifest{}, "isn't MAJOR.MINOR.PATCH"},
		{"version type", `{"version":140}`, Manifest{}, "invalid manifest"},
		{"not json", `<html>`, Manifest{}, "invalid manifest"},
	} {
		got, err := ParseManifest([]byte(tc.in), base)
		if tc.err != "" {
			if err == nil || !strings.Contains(err.Error(), tc.err) {
				t.Errorf("%s: err = %v, want %q", tc.name, err, tc.err)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: %v", tc.name, err)
		} else if got != tc.want {
			t.Errorf("%s: got %+v, want %+v", tc.name, got, tc.want)
		}
	}
}

func FuzzParseManifest(f *testing.F) {
	f.Add([]byte(`{"version":"1.4.0","released":"2027-02-01","url":"https://relvia.drakai.xyz/r","security":true}`))
	f.Add([]byte(`{"version":"1.4.0","url":"https://x@relvia.drakai.xyz/"}`))
	f.Add([]byte(`{"version":"01.2.3"}`))
	base, _ := url.Parse(DefaultURL)
	f.Fuzz(func(t *testing.T, b []byte) {
		m, err := ParseManifest(b, base)
		if err != nil {
			return
		}
		if !IsRelease(m.Version) {
			t.Fatalf("accepted version %q", m.Version)
		}
		u, err := url.Parse(m.URL)
		if err != nil || u.Scheme != "https" || u.Host != base.Host || u.User != nil {
			t.Fatalf("accepted url %q", m.URL)
		}
	})
}

func TestSchedule(t *testing.T) {
	lo := func(int64) int64 { return 0 }
	hi := func(n int64) int64 { return n - 1 }
	if d := after(0, lo); d != 22*time.Hour {
		t.Errorf("after success, lowest = %v", d)
	}
	if d := after(0, hi); d <= 25*time.Hour || d >= 26*time.Hour {
		t.Errorf("after success, highest = %v", d)
	}
	for failures, want := range map[int]time.Duration{1: time.Hour, 2: 2 * time.Hour, 3: 4 * time.Hour,
		5: 16 * time.Hour, 6: 24 * time.Hour, 50: 24 * time.Hour} {
		if d := after(failures, lo); d != want {
			t.Errorf("after %d failures = %v, want %v", failures, d, want)
		}
	}

	now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	if got := firstCheck(time.Time{}, now, lo); got != now.Add(time.Minute) {
		t.Errorf("first check, nothing planned = %v", got.Sub(now))
	}
	if got := firstCheck(time.Time{}, now, hi); got.Sub(now) >= 5*time.Minute {
		t.Errorf("first check, latest = %v", got.Sub(now))
	}
	if got := firstCheck(now.Add(-time.Hour), now, lo); got != now.Add(time.Minute) {
		t.Errorf("an overdue plan should wait for the first delay, got %v", got.Sub(now))
	}
	if got := firstCheck(now.Add(10*time.Hour), now, lo); got != now.Add(10*time.Hour) {
		t.Errorf("a later plan should be kept, got %v", got.Sub(now))
	}
	if got := firstCheck(now.Add(26*time.Hour-time.Second), now, lo); got != now.Add(26*time.Hour-time.Second) {
		t.Errorf("a plan at the longest wait should be kept, got %v", got.Sub(now))
	}
	if got := firstCheck(now.Add(30*24*time.Hour), now, lo); got != now.Add(time.Minute) {
		t.Errorf("a plan from a clock that went back should be ignored, got %v", got.Sub(now))
	}
}

// manifestServer serves body with an ETag, counting requests and recording
// the last request's headers.
type manifestServer struct {
	*httptest.Server
	mu     sync.Mutex
	body   string
	status int
	hits   int
	last   http.Header
}

func newManifestServer(t *testing.T, body string) *manifestServer {
	s := &manifestServer{body: body, status: http.StatusOK}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.hits++
		s.last = r.Header.Clone()
		if s.status != http.StatusOK {
			w.WriteHeader(s.status)
			return
		}
		etag := `"` + s.body[:min(len(s.body), 20)] + `"`
		if r.Header.Get("If-None-Match") == etag {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", etag)
		w.Write([]byte(s.body))
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *manifestServer) set(status int, body string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.status, s.body = status, body
}

func (s *manifestServer) stats() (int, http.Header) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.hits, s.last
}

func newTestChecker(t *testing.T, u string, initial State) (*Checker, *[]State) {
	t.Helper()
	var saved []State
	c, err := New(Options{URL: u, Version: "1.2.3", Initial: initial, Save: func(st State) { saved = append(saved, st) }})
	if err != nil {
		t.Fatal(err)
	}
	return c, &saved
}

// age moves the last attempt back, so CheckNow fetches again.
func (c *Checker) age() {
	c.mu.Lock()
	c.st.AttemptAt = c.st.AttemptAt.Add(-checkNowEvery)
	c.mu.Unlock()
}

func TestCheckNow(t *testing.T) {
	ctx := context.Background()
	srv := newManifestServer(t, `{"version":"1.4.0","url":"https://evil.example/"}`)
	c, saved := newTestChecker(t, srv.URL+"/update/v1.json", State{})

	st := c.CheckNow(ctx)
	if st.Latest != "1.4.0" || st.Error != "" || st.CheckedAt.IsZero() || st.ETag == "" {
		t.Fatalf("first check: %+v", st)
	}
	if st.URL != srv.URL+"/download" {
		t.Errorf("a foreign url should fall back to the download page, got %q", st.URL)
	}
	if d := time.Until(st.Next); d < 21*time.Hour || d > 27*time.Hour {
		t.Errorf("next check in %v", d)
	}
	hits, hdr := srv.stats()
	if ua := hdr.Get("User-Agent"); ua != "Relvia/1.2.3" {
		t.Errorf("User-Agent %q", ua)
	}
	if hdr.Get("If-None-Match") != "" || hdr.Get("Cookie") != "" {
		t.Errorf("unexpected headers on the first request: %v", hdr)
	}
	if len(*saved) != 1 {
		t.Errorf("saved %d times", len(*saved))
	}

	// Within a minute: no new request.
	c.CheckNow(ctx)
	if n, _ := srv.stats(); n != hits {
		t.Errorf("CheckNow fetched again within a minute")
	}

	// Not modified: the validators are sent, and the manifest kept.
	c.age()
	st = c.CheckNow(ctx)
	if _, hdr = srv.stats(); hdr.Get("If-None-Match") == "" {
		t.Error("validators not sent")
	}
	if st.Latest != "1.4.0" || st.Error != "" {
		t.Errorf("after 304: %+v", st)
	}

	// Failures keep the last manifest and count up.
	srv.set(http.StatusInternalServerError, "")
	c.age()
	st = c.CheckNow(ctx)
	if st.Latest != "1.4.0" || st.Failures != 1 || !strings.Contains(st.Error, "500") {
		t.Errorf("after a 500: %+v", st)
	}
	if d := time.Until(st.Next); d < 50*time.Minute || d > time.Hour {
		t.Errorf("retry in %v", d)
	}
	srv.set(http.StatusOK, `{"version":"1.4.0-rc1"}`)
	c.age()
	if st = c.CheckNow(ctx); st.Failures != 2 || st.Latest != "1.4.0" {
		t.Errorf("after a bad manifest: %+v", st)
	}
	srv.set(http.StatusOK, `{"version":"1.5.0"}`+strings.Repeat(" ", MaxManifestSize))
	c.age()
	if st = c.CheckNow(ctx); st.Failures != 3 || !strings.Contains(st.Error, "too large") {
		t.Errorf("after an oversized manifest: %+v", st)
	}

	// A new release.
	srv.set(http.StatusOK, `{"version":"1.5.0","security":true}`)
	c.age()
	if st = c.CheckNow(ctx); st.Latest != "1.5.0" || !st.Security || st.Failures != 0 || st.Error != "" {
		t.Errorf("after a new release: %+v", st)
	}
}

func TestCheckUnreachable(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	u := srv.URL
	srv.Close()
	c, _ := newTestChecker(t, u+"/v1.json", State{Latest: "1.4.0", ETag: `"x"`})
	st := c.CheckNow(context.Background())
	if st.Failures != 1 || !strings.Contains(st.Error, "couldn't reach") || st.Latest != "1.4.0" {
		t.Errorf("%+v", st)
	}
}

func TestNoRedirectToHTTP(t *testing.T) {
	plain := newManifestServer(t, `{"version":"1.4.0"}`)
	tls := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, plain.URL, http.StatusFound)
	}))
	t.Cleanup(tls.Close)
	c, err := New(Options{URL: tls.URL, Version: "1.2.3", Client: tls.Client()})
	if err != nil {
		t.Fatal(err)
	}
	st := c.CheckNow(context.Background())
	if st.Failures != 1 || !strings.Contains(st.Error, "https") {
		t.Errorf("%+v", st)
	}
	if n, _ := plain.stats(); n != 0 {
		t.Error("followed a redirect from https to http")
	}
}

func TestScheduledCheck(t *testing.T) {
	srv := newManifestServer(t, `{"version":"1.4.0"}`)
	changed := make(chan State, 4)
	c, err := New(Options{URL: srv.URL, Version: "1.2.3", Changed: func(st State) { changed <- st }})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c.Start(ctx)
	defer c.Stop()

	// Off: nothing is fetched even when due.
	c.mu.Lock()
	c.next = time.Now()
	c.mu.Unlock()
	c.SetEnabled(false)
	time.Sleep(50 * time.Millisecond)
	if n, _ := srv.stats(); n != 0 {
		t.Fatal("fetched while off")
	}

	// On: the first check waits a few minutes...
	c.SetEnabled(true)
	c.mu.Lock()
	wait := time.Until(c.next)
	c.next = time.Now() // ...which the test doesn't.
	c.mu.Unlock()
	if wait < 55*time.Second || wait > 5*time.Minute {
		t.Errorf("first check in %v", wait)
	}
	c.SetEnabled(true) // wakes the loop to see the new time
	select {
	case st := <-changed:
		if st.Latest != "1.4.0" {
			t.Errorf("%+v", st)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("scheduled check didn't run")
	}
	c.Stop()
}
