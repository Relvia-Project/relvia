// SPDX-License-Identifier: GPL-3.0-or-later

package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/api"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/config"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/control"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/identity"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/index"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/store"
)

// progressInterval is how often index.progress is sent while indexing.
const progressInterval = 500 * time.Millisecond

// shares serves shares.* and index.*, and runs the indexer, watcher and
// periodic rescans.
type shares struct {
	db  *store.Store
	srv *control.Server
	fr  *friends
	log *slog.Logger
	ix  *index.Indexer
	w   *index.Watcher
	// rescan is the default full-rescan interval (0 = never), and ignore
	// the extra ignore patterns: from the config file, unless changed with
	// index.setSettings.
	rescan atomic.Int64 // time.Duration
	ignore []string     // guarded by mu
	// own: the daemon's data, config and log folders. Its files there are
	// never shared (see index.Options.OwnFiles).
	own config.Paths
	// onListChanged is called when what friends see may have changed:
	// files indexed or removed, or share settings.
	onListChanged func()

	wg sync.WaitGroup // the loops start runs

	mu       sync.Mutex
	cache    map[int64]store.Share
	lastFull map[int64]time.Time // last periodic full scan (or when added)
}

// rescanCheck is how often shares are checked for a due periodic rescan.
const rescanCheck = time.Minute

func newShares(ctx context.Context, db *store.Store, srv *control.Server, fr *friends, log *slog.Logger,
	ignore []string, maxWatches int, rescan time.Duration, own config.Paths) *shares {
	s := &shares{db: db, srv: srv, fr: fr, log: log, ignore: ignore, own: own, cache: map[int64]store.Share{},
		lastFull: map[int64]time.Time{}}
	s.rescan.Store(int64(rescan))
	s.ix = index.New(ctx, index.Options{
		Store:      db,
		Log:        log,
		Ignore:     ignore,
		OwnFiles:   []string{own.DataDir, own.ConfigDir},
		Exclude:    []string{own.LogDir},
		MaxWatches: maxWatches,
		OnDir: func(id int64, dir string) {
			if sh, ok := s.share(id); ok && sh.Watch {
				s.w.Add(id, dir)
			}
		},
	})
	s.w = index.NewWatcher(s.ix, s.share)
	return s
}

func (s *shares) register(srv *control.Server) {
	srv.Register("shares.list", s.list)
	srv.Register("shares.add", s.add)
	srv.Register("shares.remove", s.remove)
	srv.Register("shares.update", s.update)
	srv.Register("shares.rescan", s.rescanMethod)
	srv.Register("index.status", func(ctx context.Context, _ *control.Session, _ json.RawMessage) (any, error) {
		return s.status(ctx), nil
	})
	srv.Register("index.pause", func(ctx context.Context, _ *control.Session, _ json.RawMessage) (any, error) {
		s.ix.Pause()
		return s.status(ctx), nil
	})
	srv.Register("index.resume", func(ctx context.Context, _ *control.Session, _ json.RawMessage) (any, error) {
		s.ix.Resume()
		return s.status(ctx), nil
	})
	srv.Register("index.getSettings", func(context.Context, *control.Session, json.RawMessage) (any, error) {
		return s.settings(), nil
	})
	srv.Register("index.setSettings", s.setSettings)
}

const (
	settingIndexIgnore = "index.ignore"        // JSON list of patterns
	settingIndexRescan = "index.rescanMinutes" // 0 = never
	maxIgnorePatterns  = 200
)

// loadSettings applies index settings stored by index.setSettings over the
// config file's.
func (s *shares) loadSettings(ctx context.Context) error {
	if v, ok, err := s.db.Setting(ctx, settingIndexIgnore); err != nil {
		return err
	} else if ok {
		var pats []string
		if json.Unmarshal([]byte(v), &pats) == nil {
			s.mu.Lock()
			s.ignore = pats
			s.mu.Unlock()
			s.ix.SetIgnore(pats)
		}
	}
	if v, ok, err := s.db.Setting(ctx, settingIndexRescan); err != nil {
		return err
	} else if ok {
		if m, err := strconv.Atoi(v); err == nil && m >= 0 {
			s.rescan.Store(int64(time.Duration(m) * time.Minute))
		}
	}
	return nil
}

func (s *shares) settings() api.IndexSettings {
	s.mu.Lock()
	ignore := append([]string{}, s.ignore...)
	s.mu.Unlock()
	return api.IndexSettings{
		Ignore:        ignore,
		DefaultIgnore: append([]string{}, index.DefaultIgnore...),
		RescanMinutes: int(time.Duration(s.rescan.Load()) / time.Minute),
	}
}

func (s *shares) setSettings(ctx context.Context, _ *control.Session, p json.RawMessage) (any, error) {
	req, err := decode[api.IndexSettingsParams](p)
	if err != nil {
		return nil, err
	}
	var ignore []string
	if req.Ignore != nil {
		seen := map[string]bool{}
		for _, pat := range *req.Ignore {
			pat = strings.TrimSpace(pat)
			if pat == "" || seen[strings.ToLower(pat)] {
				continue
			}
			if !index.ValidPattern(pat) {
				return nil, control.InvalidParams("%q isn't a valid pattern: use a file or folder name with * ? or [...]", pat)
			}
			seen[strings.ToLower(pat)] = true
			ignore = append(ignore, pat)
		}
		if len(ignore) > maxIgnorePatterns {
			return nil, control.InvalidParams("at most %d patterns", maxIgnorePatterns)
		}
	}
	if req.RescanMinutes != nil && (*req.RescanMinutes < 0 || *req.RescanMinutes > 30*24*60) {
		return nil, control.InvalidParams("rescanMinutes must be between 0 (never) and 43200 (30 days)")
	}

	save := map[string]string{}
	if req.Ignore != nil {
		b, _ := json.Marshal(ignore)
		save[settingIndexIgnore] = string(b)
	}
	if req.RescanMinutes != nil {
		save[settingIndexRescan] = strconv.Itoa(*req.RescanMinutes)
	}
	if err := s.db.SetSettings(ctx, save); err != nil {
		return nil, err
	}
	if req.RescanMinutes != nil {
		s.rescan.Store(int64(time.Duration(*req.RescanMinutes) * time.Minute))
	}
	if req.Ignore != nil {
		s.mu.Lock()
		changed := !slices.Equal(s.ignore, ignore)
		s.ignore = ignore
		all := make([]store.Share, 0, len(s.cache))
		for _, sh := range s.cache {
			all = append(all, sh)
		}
		s.mu.Unlock()
		if changed {
			// Scan everything again: newly ignored files go, files no
			// longer ignored come in.
			s.ix.SetIgnore(ignore)
			for _, sh := range all {
				s.ix.Scan(sh, "")
			}
		}
	}
	out := s.settings()
	s.srv.Broadcast("index.settingsChanged", out)
	return out, nil
}

// start loads the shares, scans them all and runs the background loops.
func (s *shares) start(ctx context.Context) error {
	if err := s.loadSettings(ctx); err != nil {
		return err
	}
	all, err := s.db.Shares(ctx)
	if err != nil {
		return err
	}
	now := time.Now()
	s.mu.Lock()
	for _, sh := range all {
		s.cache[sh.ID] = sh
		s.lastFull[sh.ID] = now
	}
	s.mu.Unlock()
	for _, sh := range all {
		if sh.Watch {
			s.w.AddShare(sh)
		}
		s.ix.Scan(sh, "")
	}
	s.wg.Add(3)
	go func() {
		defer s.wg.Done()
		s.w.Run(ctx)
	}()
	go func() {
		defer s.wg.Done()
		s.progressLoop(ctx)
	}()
	go func() {
		defer s.wg.Done()
		t := time.NewTicker(rescanCheck)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-t.C:
				s.periodicRescans(now)
			}
		}
	}()
	return nil
}

// stop waits for the watcher, the loops and any scans to end, after the
// context given to newShares and start is cancelled. Nothing writes to
// the database for the shares afterwards.
func (s *shares) stop() {
	s.wg.Wait()
	s.ix.Wait()
}

// rescanInterval is a share's full-rescan interval (0 = never).
func (s *shares) rescanInterval(sh store.Share) time.Duration {
	if sh.RescanMinutes > 0 {
		return time.Duration(sh.RescanMinutes) * time.Minute
	}
	return time.Duration(s.rescan.Load())
}

// periodicRescans starts the full rescans that are due.
func (s *shares) periodicRescans(now time.Time) {
	var due []store.Share
	s.mu.Lock()
	for id, sh := range s.cache {
		if iv := s.rescanInterval(sh); iv > 0 && now.Sub(s.lastFull[id]) >= iv {
			s.lastFull[id] = now
			due = append(due, sh)
		}
	}
	s.mu.Unlock()
	for _, sh := range due {
		s.ix.Scan(sh, "")
	}
}

// watchState is a share's watch state for the API.
func (s *shares) watchState(sh store.Share) string {
	if !sh.Watch {
		return "off"
	}
	return s.w.State(sh.ID)
}

func (s *shares) listChanged() {
	if s.onListChanged != nil {
		s.onListChanged()
	}
}

// all returns every share.
func (s *shares) all() []store.Share {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]store.Share, 0, len(s.cache))
	for _, sh := range s.cache {
		out = append(out, sh)
	}
	return out
}

func (s *shares) share(id int64) (store.Share, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sh, ok := s.cache[id]
	return sh, ok
}

func (s *shares) scanAll() {
	for _, sh := range s.all() {
		s.ix.Scan(sh, "")
	}
}

func (s *shares) status(ctx context.Context) api.IndexStatus {
	st := s.ix.Status()
	rev, _ := s.db.Revision(ctx)
	out := api.IndexStatus{
		State:       st.State,
		FilesTotal:  st.FilesTotal,
		FilesDone:   st.FilesDone,
		BytesTotal:  st.BytesTotal,
		BytesDone:   st.BytesDone,
		BytesPerSec: st.BytesPerSec,
		EtaSeconds:  -1,
		CurrentPath: st.CurrentPath,
		Errors:      st.Errors,
		Revision:    rev,
	}
	if st.BytesPerSec > 0 && st.BytesTotal >= st.BytesDone {
		out.EtaSeconds = int64(float64(st.BytesTotal-st.BytesDone) / st.BytesPerSec)
	}
	return out
}

// progressLoop sends index.progress while there's work (and once when it
// stops), and share.listChanged when indexed files change.
func (s *shares) progressLoop(ctx context.Context) {
	t := time.NewTicker(progressInterval)
	defer t.Stop()
	var last api.IndexStatus
	errs := map[int64]string{}
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		st := s.status(ctx)
		if st.State != api.IndexIdle || st.State != last.State || st.Revision != last.Revision {
			if st != last {
				s.srv.Broadcast("index.progress", st)
			}
		}
		shareErrs := s.ix.Status().ShareErrors
		errsChanged := len(shareErrs) != len(errs)
		for k, v := range shareErrs {
			if errs[k] != v {
				errsChanged = true
			}
		}
		if st.Revision != last.Revision || errsChanged {
			s.srv.Broadcast("share.listChanged", struct{}{})
		}
		if st.Revision != last.Revision {
			s.listChanged()
		}
		errs = shareErrs
		last = st
	}
}

func (s *shares) list(ctx context.Context, _ *control.Session, _ json.RawMessage) (any, error) {
	all, err := s.db.Shares(ctx)
	if err != nil {
		return nil, err
	}
	totals, err := s.db.ShareTotals(ctx)
	if err != nil {
		return nil, err
	}
	errs := s.ix.Status().ShareErrors
	out := make([]api.Share, 0, len(all))
	for _, sh := range all {
		friends := make([]string, 0, len(sh.Friends))
		for _, f := range sh.Friends {
			friends = append(friends, f.String())
		}
		t := totals[sh.ID]
		out = append(out, api.Share{
			ID: sh.ID, Path: sh.Path, Name: sh.Name, AllFriends: sh.AllFriends, Friends: friends,
			Threads: sh.Threads, Files: t.Files, Bytes: t.Bytes, Error: errs[sh.ID],
			WatchEnabled: sh.Watch, Watch: s.watchState(sh), RescanMinutes: sh.RescanMinutes,
			DefaultRescanMinutes: int(time.Duration(s.rescan.Load()) / time.Minute),
			CreatedAt:            sh.CreatedAt.UTC(),
		})
	}
	return out, nil
}

func decode[T any](p json.RawMessage) (T, error) {
	var v T
	if len(p) == 0 {
		return v, control.InvalidParams("params required")
	}
	if err := json.Unmarshal(p, &v); err != nil {
		return v, control.InvalidParams("invalid params: %v", err)
	}
	return v, nil
}

func (s *shares) resolveFriends(ids []string) ([]identity.PeerID, error) {
	out := make([]identity.PeerID, 0, len(ids))
	known := s.fr.friendIDs()
	for _, id := range ids {
		// Any valid full ID is kept, friend or not (yet): visibility can
		// be set up before someone is added.
		if pid, err := identity.ParsePeerID(id); err == nil {
			out = append(out, pid)
			continue
		}
		pid, err := resolve(id, known)
		if err != nil {
			return nil, err
		}
		out = append(out, pid)
	}
	return out, nil
}

// samePath compares paths the way the daemon's filesystem usually does.
func samePath(a, b string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// within reports whether p is inside (or equal to) dir.
func within(p, dir string) bool {
	if samePath(p, dir) {
		return true
	}
	rel, err := filepath.Rel(dir, p)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

func (s *shares) add(ctx context.Context, _ *control.Session, p json.RawMessage) (any, error) {
	req, err := decode[api.ShareAddParams](p)
	if err != nil {
		return nil, err
	}
	sh := store.Share{
		Path: req.Path, Name: strings.TrimSpace(req.Name), AllFriends: req.AllFriends == nil || *req.AllFriends,
		Threads: max(req.Threads, 0), Watch: req.Watch == nil || *req.Watch, RescanMinutes: max(req.RescanMinutes, 0),
	}
	if sh.Friends, err = s.resolveFriends(req.Friends); err != nil {
		return nil, err
	}
	if sh, err = s.create(ctx, sh); err != nil {
		return nil, err
	}
	return s.one(ctx, sh.ID)
}

// create validates and stores a new share, and starts indexing it.
func (s *shares) create(ctx context.Context, sh store.Share) (store.Share, error) {
	if !filepath.IsAbs(sh.Path) {
		return sh, control.InvalidParams("path must be absolute")
	}
	path := filepath.Clean(sh.Path)
	info, err := os.Stat(path)
	if err != nil || !info.IsDir() {
		return sh, control.InvalidParams("not a folder: %s", path)
	}
	// A folder that holds them is fine: the daemon's files are skipped.
	if index.SameDir(path, s.own.DataDir) || index.SameDir(path, s.own.ConfigDir) {
		return sh, control.InvalidParams("%s is Relvia's own folder (its identity key and database); it can't be shared", path)
	}
	if index.Within(path, s.own.LogDir) {
		return sh, control.InvalidParams("%s holds Relvia's logs; it can't be shared", path)
	}
	existing, err := s.db.Shares(ctx)
	if err != nil {
		return sh, err
	}
	for _, e := range existing {
		if within(path, e.Path) {
			return sh, control.InvalidParams("%s is already shared (as part of %s)", path, e.Path)
		}
		if within(e.Path, path) {
			return sh, control.InvalidParams("%s contains the shared folder %s; remove that share first", path, e.Path)
		}
	}
	sh.Path, sh.CreatedAt = path, time.Now()
	if sh.Name == "" {
		sh.Name = filepath.Base(path)
		if sh.Name == string(filepath.Separator) || sh.Name == "." || strings.HasSuffix(sh.Name, ":\\") {
			sh.Name = strings.TrimRight(filepath.VolumeName(path), ":")
			if sh.Name == "" {
				sh.Name = "root"
			}
		}
	}
	if sh.Friends == nil {
		sh.Friends = []identity.PeerID{}
	}
	if sh.ID, err = s.db.AddShare(ctx, sh); err != nil {
		if errors.Is(err, store.ErrExists) {
			return sh, control.InvalidParams("%s is already shared", path)
		}
		return sh, err
	}
	s.mu.Lock()
	s.cache[sh.ID] = sh
	s.lastFull[sh.ID] = time.Now()
	s.mu.Unlock()
	s.log.Info("share added", "path", path, "id", sh.ID)
	if sh.Watch {
		s.w.AddShare(sh)
	}
	s.ix.Scan(sh, "")
	s.srv.Broadcast("share.listChanged", struct{}{})
	s.listChanged()
	return sh, nil
}

// containing returns the share a path is in (or is), if any.
func (s *shares) containing(p string) (store.Share, bool) {
	for _, sh := range s.all() {
		if within(p, sh.Path) {
			return sh, true
		}
	}
	return store.Share{}, false
}

// setVisibility shows a share to every friend or to nobody.
func (s *shares) setVisibility(ctx context.Context, id int64, all bool) error {
	sh, err := s.db.Share(ctx, id)
	if err != nil {
		return err
	}
	if sh.AllFriends == all && (all || len(sh.Friends) == 0) {
		return nil
	}
	sh.AllFriends, sh.Friends = all, []identity.PeerID{}
	if err := s.db.UpdateShare(ctx, sh); err != nil {
		return err
	}
	s.mu.Lock()
	s.cache[sh.ID] = sh
	s.mu.Unlock()
	s.srv.Broadcast("share.listChanged", struct{}{})
	s.listChanged()
	return nil
}

// addIndexed records a finished download in the index, if it landed in a
// share.
func (s *shares) addIndexed(ctx context.Context, p string, root, chunks []byte) {
	sh, ok := s.containing(p)
	if !ok {
		return
	}
	rel, err := filepath.Rel(sh.Path, p)
	if err != nil {
		return
	}
	if _, err := s.ix.AddFile(ctx, sh, filepath.ToSlash(rel), root, chunks); err != nil {
		s.log.Warn("index downloaded file", "path", p, "err", err)
	}
}

// stale rescans the folder of an indexed file that changed on disk.
func (s *shares) stale(shareID int64, relPath string) {
	if sh, ok := s.share(shareID); ok {
		s.ix.Scan(sh, store.ParentDir(relPath))
	}
}

func (s *shares) one(ctx context.Context, id int64) (api.Share, error) {
	l, err := s.list(ctx, nil, nil)
	if err != nil {
		return api.Share{}, err
	}
	for _, sh := range l.([]api.Share) {
		if sh.ID == id {
			return sh, nil
		}
	}
	return api.Share{}, control.InvalidParams("no such share: %d", id)
}

func (s *shares) remove(ctx context.Context, _ *control.Session, p json.RawMessage) (any, error) {
	req, err := decode[api.ShareIDParams](p)
	if err != nil {
		return nil, err
	}
	s.ix.Forget(req.ID)
	s.w.RemoveShare(req.ID)
	if err := s.db.DeleteShare(ctx, req.ID); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, control.InvalidParams("no such share: %d", req.ID)
		}
		return nil, err
	}
	s.mu.Lock()
	delete(s.cache, req.ID)
	delete(s.lastFull, req.ID)
	s.mu.Unlock()
	s.log.Info("share removed", "id", req.ID)
	s.srv.Broadcast("share.listChanged", struct{}{})
	s.listChanged()
	return true, nil
}

func (s *shares) update(ctx context.Context, _ *control.Session, p json.RawMessage) (any, error) {
	req, err := decode[api.ShareUpdateParams](p)
	if err != nil {
		return nil, err
	}
	sh, err := s.db.Share(ctx, req.ID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, control.InvalidParams("no such share: %d", req.ID)
		}
		return nil, err
	}
	if req.Name != nil {
		if n := strings.TrimSpace(*req.Name); n != "" {
			sh.Name = n
		}
	}
	if req.AllFriends != nil {
		sh.AllFriends = *req.AllFriends
	}
	if req.Friends != nil {
		if sh.Friends, err = s.resolveFriends(*req.Friends); err != nil {
			return nil, err
		}
	}
	if req.Threads != nil {
		sh.Threads = max(*req.Threads, 0)
	}
	wasWatched := sh.Watch
	if req.Watch != nil {
		sh.Watch = *req.Watch
	}
	if req.RescanMinutes != nil {
		sh.RescanMinutes = max(*req.RescanMinutes, 0)
	}
	if err := s.db.UpdateShare(ctx, sh); err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.cache[sh.ID] = sh
	s.mu.Unlock()
	switch {
	case wasWatched && !sh.Watch:
		s.w.RemoveShare(sh.ID)
	case !wasWatched && sh.Watch:
		// Start watching, and catch up on changes missed meanwhile (a full
		// scan also adds the per-folder watches on Linux).
		s.w.AddShare(sh)
		s.ix.Scan(sh, "")
	}
	s.srv.Broadcast("share.listChanged", struct{}{})
	s.listChanged()
	return s.one(ctx, sh.ID)
}

func (s *shares) rescanMethod(ctx context.Context, _ *control.Session, p json.RawMessage) (any, error) {
	var req api.ShareIDParams
	if len(p) > 0 && string(p) != "null" {
		if err := json.Unmarshal(p, &req); err != nil {
			return nil, control.InvalidParams("invalid params: %v", err)
		}
	}
	if req.ID == 0 {
		s.scanAll()
		return true, nil
	}
	sh, ok := s.share(req.ID)
	if !ok {
		return nil, control.InvalidParams("no such share: %d", req.ID)
	}
	s.ix.Scan(sh, "")
	return true, nil
}
