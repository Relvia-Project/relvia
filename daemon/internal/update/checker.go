// SPDX-License-Identifier: GPL-3.0-or-later

package update

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"net/url"
	"sync"
	"time"
)

// Scheduling (PLAN.md Phase 7b).
const (
	// The first check comes a little after start (or after the check is
	// turned on), between firstDelayMin and firstDelayMax.
	firstDelayMin = 1 * time.Minute
	firstDelayMax = 5 * time.Minute
	// After a successful check, the next is interval ± jitter later.
	interval = 24 * time.Hour
	jitter   = 2 * time.Hour
	// After a failure, retryMin, doubling up to interval.
	retryMin = 1 * time.Hour
	// CheckNow fetches again only once this long has passed since the
	// last attempt.
	checkNowEvery = time.Minute
	// requestTimeout bounds one fetch, well within the GUI's 30 s call
	// timeout for update.checkNow.
	requestTimeout = 20 * time.Second
)

// State is what the checker knows. It is kept by the caller between runs
// (Options.Initial, Options.Save).
type State struct {
	// From the last manifest read ("" before the first success).
	Latest   string `json:"latest,omitempty"`
	Released string `json:"released,omitempty"`
	URL      string `json:"url,omitempty"`
	Security bool   `json:"security,omitempty"`
	// CheckedAt is the last successful check.
	CheckedAt time.Time `json:"checkedAt,omitzero"`
	// AttemptAt is the last attempt, successful or not; Error is its error
	// ("" if it succeeded) and Failures how many failed in a row.
	AttemptAt time.Time `json:"attemptAt,omitzero"`
	Error     string    `json:"error,omitempty"`
	Failures  int       `json:"failures,omitempty"`
	// Next is when the next scheduled check is due.
	Next time.Time `json:"next,omitzero"`
	// HTTP validators of the last manifest read.
	ETag         string `json:"etag,omitempty"`
	LastModified string `json:"lastModified,omitempty"`
}

// Options configure a Checker.
type Options struct {
	URL     string // the manifest (DefaultURL)
	Version string // this build's version, sent in the User-Agent
	Enabled bool   // whether scheduled checks run (SetEnabled changes it)
	Initial State
	Log     *slog.Logger
	// Client, if set, replaces the default HTTP client (tests).
	Client *http.Client
	// Save, if set, is called with the new state after each attempt, to
	// keep it. Changed, if set, is called after Save.
	Save    func(State)
	Changed func(State)
}

// Checker fetches the manifest on a schedule, and on request.
type Checker struct {
	opts   Options
	url    *url.URL
	client *http.Client
	wake   chan struct{}
	done   chan struct{}
	cancel context.CancelFunc

	check sync.Mutex // held during a fetch

	mu      sync.Mutex
	st      State
	enabled bool
	next    time.Time // when the loop fetches next (if enabled)
	started bool
}

// New returns a checker; Start starts its schedule.
func New(opts Options) (*Checker, error) {
	u, err := url.Parse(opts.URL)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return nil, fmt.Errorf("invalid update URL %q", opts.URL)
	}
	if opts.Log == nil {
		opts.Log = slog.New(slog.DiscardHandler)
	}
	client := opts.Client
	if client == nil {
		client = &http.Client{Timeout: requestTimeout}
	}
	// Never follow a redirect from https to http, nor too many.
	c := *client
	c.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return errors.New("too many redirects")
		}
		if via[0].URL.Scheme == "https" && req.URL.Scheme != "https" {
			return errors.New("redirected away from https")
		}
		return nil
	}
	return &Checker{opts: opts, url: u, client: &c, wake: make(chan struct{}, 1),
		done: make(chan struct{}), st: opts.Initial, enabled: opts.Enabled}, nil
}

// Start runs the schedule until ctx ends or Stop is called.
func (c *Checker) Start(ctx context.Context) {
	ctx, c.cancel = context.WithCancel(ctx)
	c.mu.Lock()
	c.started = true
	c.next = firstCheck(c.st.Next, time.Now(), rand.Int64N)
	c.mu.Unlock()
	go c.loop(ctx)
}

// Stop ends the schedule and waits for a fetch in progress. It is safe to
// call when Start wasn't.
func (c *Checker) Stop() {
	c.mu.Lock()
	started := c.started
	c.mu.Unlock()
	if !started {
		return
	}
	c.cancel()
	<-c.done
}

// State returns what the checker knows.
func (c *Checker) State() State {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.st
}

// Enabled reports whether scheduled checks are on.
func (c *Checker) Enabled() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.enabled
}

// Next is when the next scheduled check is due (if Enabled).
func (c *Checker) Next() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.next
}

// URL is the manifest's URL.
func (c *Checker) URL() string { return c.url.String() }

// SetEnabled turns scheduled checks on or off. Turning them on schedules
// the first a few minutes later, or when the last one planned was due if
// that's later.
func (c *Checker) SetEnabled(on bool) {
	c.mu.Lock()
	if on && !c.enabled {
		c.next = firstCheck(c.st.Next, time.Now(), rand.Int64N)
	}
	c.enabled = on
	c.mu.Unlock()
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

// CheckNow fetches the manifest at once (whether or not scheduled checks
// are on: the user asked) and returns the new state. Within a minute of
// the last attempt it returns that attempt's result instead.
func (c *Checker) CheckNow(ctx context.Context) State {
	c.check.Lock()
	defer c.check.Unlock()
	if st := c.State(); !st.AttemptAt.IsZero() && time.Since(st.AttemptAt) < checkNowEvery {
		return st
	}
	return c.fetchLocked(ctx)
}

func (c *Checker) loop(ctx context.Context) {
	defer close(c.done)
	for {
		c.mu.Lock()
		var timer *time.Timer
		var due <-chan time.Time
		if c.enabled {
			timer = time.NewTimer(time.Until(c.next))
			due = timer.C
		}
		c.mu.Unlock()
		select {
		case <-ctx.Done():
		case <-c.wake:
		case <-due:
			c.check.Lock()
			// CheckNow may have fetched meanwhile and moved next.
			c.mu.Lock()
			stillDue := c.enabled && !time.Now().Before(c.next)
			c.mu.Unlock()
			if stillDue {
				c.fetchLocked(ctx)
			}
			c.check.Unlock()
		}
		if timer != nil {
			timer.Stop()
		}
		if ctx.Err() != nil {
			return
		}
	}
}

// fetchLocked fetches the manifest and records the result. c.check is held.
func (c *Checker) fetchLocked(ctx context.Context) State {
	c.mu.Lock()
	st := c.st
	c.mu.Unlock()

	m, notModified, etag, lastMod, err := c.fetch(ctx, st)
	if ctx.Err() != nil {
		return st // shutting down: not an attempt worth keeping
	}
	now := time.Now()
	st.AttemptAt = now
	if err != nil {
		st.Error = err.Error()
		st.Failures++
		c.opts.Log.Info("update check failed", "error", err, "failures", st.Failures)
	} else {
		st.Error, st.Failures, st.CheckedAt = "", 0, now
		if !notModified {
			st.Latest, st.Released, st.URL, st.Security = m.Version, m.Released, m.URL, m.Security
			st.ETag, st.LastModified = etag, lastMod
		}
		c.opts.Log.Debug("update check", "latest", st.Latest, "notModified", notModified)
	}
	st.Next = now.Add(after(st.Failures, rand.Int64N))

	c.mu.Lock()
	c.st = st
	c.next = st.Next
	c.mu.Unlock()
	if c.opts.Save != nil {
		c.opts.Save(st)
	}
	if c.opts.Changed != nil {
		c.opts.Changed(st)
	}
	return st
}

func (c *Checker) fetch(ctx context.Context, st State) (m Manifest, notModified bool, etag, lastMod string, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.url.String(), nil)
	if err != nil {
		return m, false, "", "", err
	}
	req.Header.Set("User-Agent", "Relvia/"+c.opts.Version)
	req.Header.Set("Accept", "application/json")
	if st.Latest != "" { // only with a manifest to fall back on
		if st.ETag != "" {
			req.Header.Set("If-None-Match", st.ETag)
		}
		if st.LastModified != "" {
			req.Header.Set("If-Modified-Since", st.LastModified)
		}
	}
	resp, err := c.client.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return m, false, "", "", fmt.Errorf("couldn't reach %s: %w", c.url.Host, err)
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNotModified:
		return m, true, "", "", nil
	default:
		return m, false, "", "", fmt.Errorf("%s answered %s", c.url.Host, resp.Status)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, MaxManifestSize+1))
	if err != nil {
		return m, false, "", "", fmt.Errorf("couldn't read the manifest from %s: %w", c.url.Host, err)
	}
	if len(b) > MaxManifestSize {
		return m, false, "", "", fmt.Errorf("the manifest from %s is too large", c.url.Host)
	}
	// Links are checked against the URL we asked for, not where a
	// redirect ended up.
	m, err = ParseManifest(b, c.url)
	if err != nil {
		return m, false, "", "", err
	}
	return m, false, resp.Header.Get("ETag"), resp.Header.Get("Last-Modified"), nil
}

// firstCheck is when the first scheduled check after start (or after
// turning checks on) is due: a few minutes from now, or the check already
// planned if that's later.
func firstCheck(planned, now time.Time, randN func(int64) int64) time.Time {
	t := now.Add(firstDelayMin + time.Duration(randN(int64(firstDelayMax-firstDelayMin))))
	// A plan further off than the longest wait means the clock went
	// back: ignore it.
	if planned.After(t) && !planned.After(now.Add(interval+jitter)) {
		return planned
	}
	return t
}

// after is how long after an attempt the next is due, given how many have
// failed in a row.
func after(failures int, randN func(int64) int64) time.Duration {
	if failures == 0 {
		return interval - jitter + time.Duration(randN(int64(2*jitter)))
	}
	d := retryMin
	for i := 1; i < failures && d < interval; i++ {
		d *= 2
	}
	return min(d, interval)
}
