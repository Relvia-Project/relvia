// SPDX-License-Identifier: GPL-3.0-or-later

package daemon

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/hex"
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
	"time"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/api"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/config"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/control"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/filelist"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/identity"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/index"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/store"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/transfer"
)

const (
	settingDownloadDir    = "transfers.downloadDir"
	settingShareDownloads = "transfers.shareDownloads"
	settingMaxActive      = "transfers.maxActive"
	settingUploadLimit    = "transfers.uploadLimit"
	settingDownloadLimit  = "transfers.downloadLimit"
	settingUploadSlots    = "transfers.uploadSlots"
	settingAltUpload      = "transfers.altUploadLimit"
	settingAltDownload    = "transfers.altDownloadLimit"
	settingSchedule       = "transfers.schedule"

	// detailCells is the default chunk map size of downloads.detail.
	detailCells = 1024

	// maxFolderFiles caps one folder download.
	maxFolderFiles = 100_000
	// downloadProgressEvery and uploadProgressEvery pace the progress
	// events.
	downloadProgressEvery = 500 * time.Millisecond
	uploadProgressEvery   = time.Second
	// maxStateEvents: a change to more downloads at once (pausing a big
	// folder, say) sends one download.listChanged instead of a
	// download.state per download. Thousands of those would overflow a
	// session's queue, and a client reloads the list faster than it
	// applies them one by one.
	maxStateEvents = 32
)

// downloads serves downloads.* and uploads.list, and keeps the download
// folder a share.
type downloads struct {
	db     *store.Store
	srv    *control.Server
	fr     *friends
	sh     *shares
	fl     *filelist.Service
	m      *transfer.Manager
	up     *transfer.Uploader
	limits *transfer.Limits
	log    *slog.Logger

	mu sync.Mutex
	transferSettings
	shareError string
	altActive  bool // the alternate limits apply now

	// evMu orders download.state events against downloads.list pages, so
	// a client loading pages knows which events are newer (see seq).
	evMu     sync.Mutex
	seq      int64 // of the last download.state event
	revision int64 // bumped with each download.listChanged
}

// transferSettings are the settings kept in the database.
type transferSettings struct {
	dir            string
	share          bool
	maxActive      int
	uploadLimit    int64
	downloadLimit  int64
	uploadSlots    int
	altUp, altDown int64
	schedule       transfer.Schedule
}

// scheduleToAPI and scheduleFromAPI convert the alternate limits' schedule.
func scheduleToAPI(s transfer.Schedule) api.LimitSchedule {
	out := api.LimitSchedule{Enabled: s.Enabled, From: s.From, To: s.To, Days: []int{}}
	for d := range 7 {
		if s.Days&(1<<d) != 0 {
			out.Days = append(out.Days, d)
		}
	}
	return out
}

func scheduleFromAPI(a api.LimitSchedule) (transfer.Schedule, error) {
	s := transfer.Schedule{Enabled: a.Enabled, From: a.From, To: a.To}
	for _, d := range a.Days {
		if d < 0 || d > 6 {
			return s, control.InvalidParams("days are 0 (Sunday) to 6 (Saturday)")
		}
		s.Days |= 1 << d
	}
	if !s.Valid() {
		return s, control.InvalidParams("from and to are minutes after midnight, 0 to 1439")
	}
	return s, nil
}

// intSetting reads a stored number, keeping def if it's unset or invalid.
func intSetting(ctx context.Context, db *store.Store, key string, def int64) (int64, error) {
	v, ok, err := db.Setting(ctx, key)
	if err != nil || !ok {
		return def, err
	}
	if n, perr := strconv.ParseInt(v, 10, 64); perr == nil && n >= 0 {
		return n, nil
	}
	return def, nil
}

// loadDownloadSettings reads the transfer settings, falling back to the
// config file and then the defaults.
func loadDownloadSettings(ctx context.Context, db *store.Store, cfg config.TransfersConfig) (transferSettings, error) {
	var out transferSettings
	dir, share, maxActive, err := loadDownloadDir(ctx, db, cfg)
	if err != nil {
		return out, err
	}
	out.dir, out.share, out.maxActive = dir, share, maxActive
	if out.uploadLimit, err = intSetting(ctx, db, settingUploadLimit, 0); err != nil {
		return out, err
	}
	if out.downloadLimit, err = intSetting(ctx, db, settingDownloadLimit, 0); err != nil {
		return out, err
	}
	slots, err := intSetting(ctx, db, settingUploadSlots, transfer.DefaultUploadSlots)
	if err != nil {
		return out, err
	}
	out.uploadSlots = int(max(slots, 1))
	if out.altUp, err = intSetting(ctx, db, settingAltUpload, 0); err != nil {
		return out, err
	}
	if out.altDown, err = intSetting(ctx, db, settingAltDownload, 0); err != nil {
		return out, err
	}
	// Default: weekdays 9:00 to 17:00, off.
	out.schedule = transfer.Schedule{From: 9 * 60, To: 17 * 60, Days: 0b0111110}
	if v, ok, err := db.Setting(ctx, settingSchedule); err != nil {
		return out, err
	} else if ok {
		var a api.LimitSchedule
		if json.Unmarshal([]byte(v), &a) == nil {
			if s, err := scheduleFromAPI(a); err == nil {
				out.schedule = s
			}
		}
	}
	return out, nil
}

// applyLimits sets the overall limits, normal or alternate as the schedule
// says now. It reports whether that choice changed.
func (d *downloads) applyLimits(now time.Time) bool {
	d.mu.Lock()
	alt := d.schedule.Active(now)
	changed := alt != d.altActive
	d.altActive = alt
	up, down := d.uploadLimit, d.downloadLimit
	if alt {
		up, down = d.altUp, d.altDown
	}
	d.mu.Unlock()
	d.limits.SetOverall(up, down)
	return changed
}

// scheduleLoop switches between the normal and alternate limits.
func (d *downloads) scheduleLoop(ctx context.Context) {
	t := time.NewTicker(15 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-t.C:
			if d.applyLimits(now) {
				d.log.Info("speed limits changed", "alternate", d.settings().AltActive)
				d.srv.Broadcast("download.settingsChanged", d.settings())
			}
		}
	}
}

func loadDownloadDir(ctx context.Context, db *store.Store, cfg config.TransfersConfig) (dir string, share bool, maxActive int, err error) {
	v, ok, err := db.Setting(ctx, settingDownloadDir)
	if err != nil {
		return
	}
	switch {
	case ok && v != "":
		dir = v
	case cfg.DownloadDir != "":
		dir = cfg.DownloadDir
	default:
		home, herr := os.UserHomeDir()
		if herr != nil {
			home = "."
		}
		dir = filepath.Join(home, "Downloads", "Relvia")
	}
	if abs, aerr := filepath.Abs(dir); aerr == nil {
		dir = abs
	}
	share = cfg.ShareDownloads == nil || *cfg.ShareDownloads
	if v, ok, err = db.Setting(ctx, settingShareDownloads); err != nil {
		return
	} else if ok {
		share = v != "false"
	}
	maxActive = transfer.DefaultMaxActive
	if v, ok, err = db.Setting(ctx, settingMaxActive); err != nil {
		return
	} else if ok {
		if n, perr := strconv.Atoi(v); perr == nil && n > 0 {
			maxActive = n
		}
	}
	return dir, share, maxActive, nil
}

func (d *downloads) register(srv *control.Server) {
	srv.Register("downloads.list", d.list)
	srv.Register("downloads.add", d.add)
	srv.Register("downloads.addFolder", d.addFolder)
	srv.Register("downloads.pause", d.pause)
	srv.Register("downloads.resume", d.resume)
	srv.Register("downloads.cancel", d.cancel)
	srv.Register("downloads.clear", d.clear)
	srv.Register("downloads.move", d.move)
	srv.Register("downloads.setSequential", d.setSequential)
	srv.Register("downloads.getSettings", d.getSettings)
	srv.Register("downloads.setSettings", d.setSettings)
	srv.Register("downloads.detail", d.detail)
	srv.Register("friends.setLimits", d.setFriendLimits)
	srv.Register("uploads.list", func(context.Context, *control.Session, json.RawMessage) (any, error) {
		return d.uploads(), nil
	})
}

// --- The download folder ---------------------------------------------------

// ensureShare creates the download folder and makes it a share (unless it
// is inside one already), so finished downloads are indexed. Its
// visibility follows the "share downloads" setting only when it is a share
// of its own.
func (d *downloads) ensureShare(ctx context.Context, applyVisibility bool) {
	d.mu.Lock()
	dir, share := d.dir, d.share
	d.mu.Unlock()
	msg := ""
	defer func() {
		d.mu.Lock()
		d.shareError = msg
		d.mu.Unlock()
	}()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		msg = err.Error()
		return
	}
	if sh, ok := d.sh.containing(dir); ok {
		if applyVisibility && samePath(sh.Path, dir) {
			if err := d.sh.setVisibility(ctx, sh.ID, share); err != nil {
				msg = err.Error()
			}
		}
		return
	}
	name := "Downloads"
	if _, err := d.sh.create(ctx, store.Share{Path: dir, Name: name, AllFriends: share, Watch: true}); err != nil {
		msg = err.Error()
		var rpc *control.Error
		if errors.As(err, &rpc) {
			msg = rpc.Message
		}
		d.log.Warn("can't share the download folder", "dir", dir, "err", msg)
	}
}

func (d *downloads) settings() api.DownloadSettings {
	d.mu.Lock()
	out := api.DownloadSettings{Dir: d.dir, ShareDownloads: d.share, MaxActive: d.maxActive, ShareError: d.shareError,
		UploadLimit: d.uploadLimit, DownloadLimit: d.downloadLimit, UploadSlots: d.uploadSlots,
		AltUploadLimit: d.altUp, AltDownloadLimit: d.altDown, Schedule: scheduleToAPI(d.schedule),
		AltActive: d.altActive}
	d.mu.Unlock()
	if sh, ok := d.sh.containing(out.Dir); ok {
		out.ShareID, out.SharePath = sh.ID, sh.Path
	}
	return out
}

func (d *downloads) getSettings(context.Context, *control.Session, json.RawMessage) (any, error) {
	return d.settings(), nil
}

func (d *downloads) setSettings(ctx context.Context, _ *control.Session, p json.RawMessage) (any, error) {
	req, err := decode[api.DownloadSettingsParams](p)
	if err != nil {
		return nil, err
	}
	var dir string
	if req.Dir != nil {
		dir = strings.TrimSpace(*req.Dir)
		if !filepath.IsAbs(dir) {
			return nil, control.InvalidParams("the download folder must be an absolute path")
		}
		dir = filepath.Clean(dir)
		if info, err := os.Stat(dir); err == nil && !info.IsDir() {
			return nil, control.InvalidParams("not a folder: %s", dir)
		}
	}
	if req.MaxActive != nil && (*req.MaxActive < 1 || *req.MaxActive > 100) {
		return nil, control.InvalidParams("maxActive must be between 1 and 100")
	}
	if req.UploadSlots != nil && (*req.UploadSlots < 1 || *req.UploadSlots > 256) {
		return nil, control.InvalidParams("uploadSlots must be between 1 and 256")
	}
	for _, l := range []*int64{req.UploadLimit, req.DownloadLimit, req.AltUploadLimit, req.AltDownloadLimit} {
		if l != nil && *l < 0 {
			return nil, control.InvalidParams("speed limits can't be negative")
		}
	}
	// Stored together, before memory changes: all or nothing.
	save := map[string]string{}
	var sched transfer.Schedule
	if req.Schedule != nil {
		if sched, err = scheduleFromAPI(*req.Schedule); err != nil {
			return nil, err
		}
		b, _ := json.Marshal(scheduleToAPI(sched))
		save[settingSchedule] = string(b)
	}
	if req.Dir != nil {
		save[settingDownloadDir] = dir
	}
	if req.ShareDownloads != nil {
		save[settingShareDownloads] = strconv.FormatBool(*req.ShareDownloads)
	}
	nums := map[string]*int64{settingUploadLimit: req.UploadLimit, settingDownloadLimit: req.DownloadLimit,
		settingAltUpload: req.AltUploadLimit, settingAltDownload: req.AltDownloadLimit}
	if req.MaxActive != nil {
		nums[settingMaxActive] = new(int64(*req.MaxActive))
	}
	if req.UploadSlots != nil {
		nums[settingUploadSlots] = new(int64(*req.UploadSlots))
	}
	for key, v := range nums {
		if v != nil {
			save[key] = strconv.FormatInt(*v, 10)
		}
	}
	if err := d.db.SetSettings(ctx, save); err != nil {
		return nil, err
	}
	d.mu.Lock()
	if req.Dir != nil {
		d.dir = dir
	}
	if req.ShareDownloads != nil {
		d.share = *req.ShareDownloads
	}
	if req.MaxActive != nil {
		d.maxActive = *req.MaxActive
	}
	if req.UploadLimit != nil {
		d.uploadLimit = *req.UploadLimit
	}
	if req.DownloadLimit != nil {
		d.downloadLimit = *req.DownloadLimit
	}
	if req.UploadSlots != nil {
		d.uploadSlots = *req.UploadSlots
	}
	if req.AltUploadLimit != nil {
		d.altUp = *req.AltUploadLimit
	}
	if req.AltDownloadLimit != nil {
		d.altDown = *req.AltDownloadLimit
	}
	if req.Schedule != nil {
		d.schedule = sched
	}
	cur := d.transferSettings
	d.mu.Unlock()
	d.m.SetMaxActive(cur.maxActive)
	d.applyLimits(time.Now())
	d.up.SetSlots(cur.uploadSlots)
	if req.Dir != nil || req.ShareDownloads != nil {
		d.ensureShare(ctx, true)
	}
	out := d.settings()
	d.srv.Broadcast("download.settingsChanged", out)
	return out, nil
}

// targetDirs returns the folder to save into (the download folder unless
// given) and where to assemble part files: the download folder's
// incomplete folder for anything inside it, else one in the chosen folder.
func (d *downloads) targetDirs(ctx context.Context, dir string) (target, partDir string, err error) {
	d.mu.Lock()
	dlDir := d.dir
	d.mu.Unlock()
	if dir == "" {
		dir = dlDir
	} else if !filepath.IsAbs(dir) {
		return "", "", control.InvalidParams("dir must be an absolute path")
	}
	dir = filepath.Clean(dir)
	if within(dir, dlDir) {
		d.ensureShare(ctx, false)
		return dir, filepath.Join(dlDir, transfer.IncompleteDir), nil
	}
	return dir, filepath.Join(dir, transfer.IncompleteDir), nil
}

// --- Downloads -------------------------------------------------------------

func toAPIDownload(in transfer.Info) api.Download {
	out := api.Download{
		ID: in.ID, GroupID: in.GroupID, Name: in.Name, Hash: hex.EncodeToString(in.RootHash), Size: in.Size,
		RelDir: in.RelDir, Dir: in.Dir, Path: in.Path, Friend: in.Source.String(), State: in.State,
		Status: in.Status, Error: in.Error, DoneBytes: in.DoneBytes, BytesPerSec: in.BytesPerSec,
		EtaSeconds: eta(in.Left(), in.BytesPerSec), Chunks: in.Chunks, ChunksDone: in.ChunksDone,
		Sources: in.Sources, Position: in.Position, Sequential: in.Sequential, AddedAt: in.AddedAt.UTC(),
	}
	if !in.CompletedAt.IsZero() {
		t := in.CompletedAt.UTC()
		out.CompletedAt = &t
	}
	if in.Current != (identity.PeerID{}) {
		out.Current = in.Current.String()
	}
	return out
}

func eta(left int64, rate float64) int64 {
	if rate <= 0 {
		return -1
	}
	return int64(float64(left) / rate)
}

func toAPIGroup(g store.DownloadGroup) api.DownloadGroup {
	return api.DownloadGroup{ID: g.ID, Name: g.Name, Dir: g.Dir, AddedAt: g.AddedAt.UTC()}
}

func (d *downloads) list(_ context.Context, _ *control.Session, p json.RawMessage) (any, error) {
	var req api.DownloadListParams
	if len(p) > 0 && string(p) != "null" {
		if err := control.DecodeParams(p, &req); err != nil {
			return nil, err
		}
	}
	offset, limit, err := page(req.Offset, req.Limit)
	if err != nil {
		return nil, err
	}
	d.evMu.Lock()
	all := d.m.List()
	out := api.DownloadList{Total: len(all), Revision: d.revision, Seq: d.seq, Groups: []api.DownloadGroup{}}
	d.evMu.Unlock()
	start := min(offset, len(all))
	all = all[start : start+min(limit, len(all)-start)]
	out.Downloads = make([]api.Download, len(all))
	for i, in := range all {
		out.Downloads[i] = toAPIDownload(in)
	}
	for _, g := range d.m.Groups() {
		out.Groups = append(out.Groups, toAPIGroup(g))
	}
	slices.SortFunc(out.Groups, func(a, b api.DownloadGroup) int { return cmp.Compare(a.ID, b.ID) })
	return out, nil
}

func parseHash(s string) ([]byte, error) {
	h, err := hex.DecodeString(s)
	if err != nil || len(h) != 32 {
		return nil, control.InvalidParams("hash must be 64 hex digits")
	}
	return h, nil
}

func (d *downloads) add(ctx context.Context, _ *control.Session, p json.RawMessage) (any, error) {
	req, err := decode[api.DownloadAddParams](p)
	if err != nil {
		return nil, err
	}
	src, err := resolve(req.Friend, d.fr.friendIDs())
	if err != nil {
		return nil, err
	}
	hash, err := parseHash(req.Hash)
	if err != nil {
		return nil, err
	}
	if req.Size < 0 || strings.TrimSpace(req.Name) == "" {
		return nil, control.InvalidParams("size and name are required")
	}
	if req.Size > index.MaxFileSize {
		return nil, control.InvalidParams("files over %d TiB can't be downloaded", index.MaxFileSize>>40)
	}
	dir, partDir, err := d.targetDirs(ctx, req.Dir)
	if err != nil {
		return nil, err
	}
	// The same file already on its way to the same folder: that one.
	var k store.ContentKey
	copy(k.Hash[:], hash)
	k.Size = req.Size
	for _, in := range d.m.UnfinishedOf(k) {
		if samePath(in.Dir, dir) {
			return toAPIDownload(in), nil
		}
	}
	dls, err := d.m.Add(ctx, nil, []transfer.Request{{RootHash: hash, Size: req.Size, Name: req.Name, Dir: dir,
		PartDir: partDir, Source: src, Sequential: req.Sequential}})
	if err != nil {
		return nil, err
	}
	in, _ := d.m.Get(dls[0].ID)
	return toAPIDownload(in), nil
}

func (d *downloads) addFolder(ctx context.Context, _ *control.Session, p json.RawMessage) (any, error) {
	req, err := decode[api.DownloadAddFolderParams](p)
	if err != nil {
		return nil, err
	}
	src, err := resolve(req.Friend, d.fr.friendIDs())
	if err != nil {
		return nil, err
	}
	var files []filelist.TreeFile
	var shareName string
	if req.OnlyCopies {
		files, shareName, err = d.fl.TreeOnly(ctx, src, req.ShareID, req.Path, maxFolderFiles)
	} else {
		files, shareName, err = d.fl.Tree(src, req.ShareID, req.Path, maxFolderFiles)
	}
	switch {
	case errors.Is(err, filelist.ErrNotFound):
		return nil, &control.Error{Code: control.CodeNotFound, Message: "no such folder in their shares"}
	case errors.Is(err, filelist.ErrTooMany):
		return nil, control.InvalidParams("that folder has more than %d files; download its subfolders instead", maxFolderFiles)
	case err != nil:
		return nil, err
	}
	// Lists fetched before the size limit may still hold bigger files.
	files = slices.DeleteFunc(files, func(f filelist.TreeFile) bool { return f.Size > index.MaxFileSize })
	if len(files) == 0 {
		if req.OnlyCopies {
			return nil, control.InvalidParams("that folder has no files that only this friend has")
		}
		return nil, control.InvalidParams("that folder has no files")
	}
	base, partDir, err := d.targetDirs(ctx, req.Dir)
	if err != nil {
		return nil, err
	}
	name := shareName
	if p := strings.Trim(req.Path, "/"); p != "" {
		name = p[strings.LastIndex(p, "/")+1:]
	}
	root := filepath.Join(base, transfer.SafeName(name, runtime.GOOS))
	group := &store.DownloadGroup{Name: name, Dir: base, AddedAt: time.Now()}
	reqs := make([]transfer.Request, len(files))
	var bytes int64
	for i, f := range files {
		reqs[i] = transfer.Request{RootHash: f.Hash[:], Size: f.Size, Name: f.Name, RelDir: f.RelDir,
			Dir: filepath.Join(root, transfer.SafeRelDir(f.RelDir, runtime.GOOS)), PartDir: partDir, Source: src}
		bytes += f.Size
	}
	if _, err := d.m.Add(ctx, group, reqs); err != nil {
		return nil, err
	}
	return api.DownloadAddFolderResult{Group: toAPIGroup(*group), Files: len(files), Bytes: bytes}, nil
}

// selected resolves the downloads a request names.
func (d *downloads) selected(ids, groups []int64) ([]int64, error) {
	out := slices.Clone(ids)
	if len(groups) > 0 {
		out = append(out, d.m.GroupMembers(groups)...)
	}
	if len(out) == 0 {
		return nil, control.InvalidParams("no downloads given (ids or groups)")
	}
	slices.Sort(out)
	return slices.Compact(out), nil
}

func managerError(err error) error {
	if errors.Is(err, transfer.ErrUnknown) {
		return &control.Error{Code: control.CodeNotFound, Message: err.Error()}
	}
	return err
}

func (d *downloads) control(p json.RawMessage, fn func(ids []int64, req api.DownloadIDsParams) error) (any, error) {
	req, err := decode[api.DownloadIDsParams](p)
	if err != nil {
		return nil, err
	}
	ids, err := d.selected(req.IDs, req.Groups)
	if err != nil {
		return nil, err
	}
	if err := fn(ids, req); err != nil {
		return nil, managerError(err)
	}
	return true, nil
}

func (d *downloads) pause(_ context.Context, _ *control.Session, p json.RawMessage) (any, error) {
	return d.control(p, func(ids []int64, _ api.DownloadIDsParams) error { return d.m.Pause(ids) })
}

func (d *downloads) resume(_ context.Context, _ *control.Session, p json.RawMessage) (any, error) {
	return d.control(p, func(ids []int64, _ api.DownloadIDsParams) error { return d.m.Resume(ids) })
}

func (d *downloads) cancel(_ context.Context, _ *control.Session, p json.RawMessage) (any, error) {
	return d.control(p, func(ids []int64, req api.DownloadIDsParams) error { return d.m.Cancel(ids, req.KeepPartial) })
}

func (d *downloads) clear(context.Context, *control.Session, json.RawMessage) (any, error) {
	if err := d.m.Clear(); err != nil {
		return nil, err
	}
	return true, nil
}

func (d *downloads) move(_ context.Context, _ *control.Session, p json.RawMessage) (any, error) {
	req, err := decode[api.DownloadMoveParams](p)
	if err != nil {
		return nil, err
	}
	switch req.To {
	case transfer.MoveTop, transfer.MoveUp, transfer.MoveDown, transfer.MoveBottom:
	default:
		return nil, control.InvalidParams("to must be top, up, down or bottom")
	}
	ids, err := d.selected(req.IDs, req.Groups)
	if err != nil {
		return nil, err
	}
	if err := d.m.Move(ids, req.To); err != nil {
		return nil, managerError(err)
	}
	return true, nil
}

func (d *downloads) setSequential(_ context.Context, _ *control.Session, p json.RawMessage) (any, error) {
	req, err := decode[api.DownloadSequentialParams](p)
	if err != nil {
		return nil, err
	}
	ids, err := d.selected(req.IDs, req.Groups)
	if err != nil {
		return nil, err
	}
	if err := d.m.SetSequential(ids, req.Sequential); err != nil {
		return nil, managerError(err)
	}
	return true, nil
}

// changed turns manager changes into events (topic "download").
func (d *downloads) changed(ids []int64, list bool) {
	d.evMu.Lock()
	defer d.evMu.Unlock()
	if list || len(ids) > maxStateEvents {
		d.revision++
		d.srv.Broadcast("download.listChanged", struct{}{})
		return
	}
	for _, id := range ids {
		if in, ok := d.m.Get(id); ok {
			d.seq++
			d.srv.Broadcast("download.state", api.DownloadStateEvent{Download: toAPIDownload(in), Seq: d.seq})
		}
	}
}

// page checks a list request's offset and limit, defaulting the limit.
func page(offset, limit int) (int, int, error) {
	if offset < 0 || limit < 0 || limit > api.MaxListPage {
		return 0, 0, control.InvalidParams("offset can't be negative; limit is 0 to %d", api.MaxListPage)
	}
	if limit == 0 {
		limit = api.MaxListPage
	}
	return offset, limit, nil
}

// unfinished marks contents we're downloading, for browse and search.
func (d *downloads) unfinished(keys []store.ContentKey) map[store.ContentKey]*api.DownloadRef {
	out := map[store.ContentKey]*api.DownloadRef{}
	for k, in := range d.m.Unfinished(keys) {
		out[k] = &api.DownloadRef{ID: in.ID, State: in.State, DoneBytes: in.DoneBytes}
	}
	return out
}

// --- Uploads ---------------------------------------------------------------

func (d *downloads) uploads() api.UploadsEvent {
	shareNames := map[int64]string{}
	for _, sh := range d.sh.all() {
		shareNames[sh.ID] = sh.Name
	}
	out := api.UploadsEvent{Uploads: []api.Upload{}}
	for _, u := range d.up.Uploads() {
		out.Uploads = append(out.Uploads, api.Upload{
			Friend: u.Peer.String(), Name: u.Name, Hash: hex.EncodeToString(u.RootHash[:]), Size: u.Size,
			ShareID: u.ShareID, ShareName: shareNames[u.ShareID], Path: u.RelPath, Bytes: u.Bytes,
			BytesPerSec: u.BytesPerSec, Active: u.Active, Partial: u.Partial, StartedAt: u.StartedAt.UTC(),
			LastActiveAt: u.LastActive.UTC(),
		})
		out.BytesPerSec += u.BytesPerSec
	}
	return out
}

// friendsChanged drops removed friends' uploads, subscriptions and
// limits, and re-checks sources.
func (d *downloads) friendsChanged() {
	friends := d.fr.friendIDs()
	for _, u := range d.up.Uploads() {
		if !slices.Contains(friends, u.Peer) {
			d.up.Forget(u.Peer)
		}
	}
	d.m.Prune(friends)
	d.m.Schedule()
}

// applyFriendLimits sets every friend's speed limits from their records.
func (d *downloads) applyFriendLimits() {
	for _, st := range d.fr.pm.Friends() {
		d.limits.SetFriend(st.ID, st.UploadLimit, st.DownloadLimit)
	}
}

func (d *downloads) setFriendLimits(ctx context.Context, _ *control.Session, p json.RawMessage) (any, error) {
	req, err := decode[api.FriendLimitsParams](p)
	if err != nil {
		return nil, err
	}
	id, err := resolve(req.ID, d.fr.friendIDs())
	if err != nil {
		return nil, err
	}
	st, ok := d.fr.pm.Friend(id)
	if !ok {
		return nil, &control.Error{Code: control.CodeNotFound, Message: "no such friend"}
	}
	up, down := st.UploadLimit, st.DownloadLimit
	if req.UploadLimit != nil {
		up = *req.UploadLimit
	}
	if req.DownloadLimit != nil {
		down = *req.DownloadLimit
	}
	if up < 0 || down < 0 {
		return nil, control.InvalidParams("speed limits can't be negative")
	}
	if err := d.fr.pm.SetFriendLimits(ctx, id, up, down); err != nil {
		return nil, peerError(err)
	}
	d.limits.SetFriend(id, up, down)
	st, _ = d.fr.pm.Friend(id)
	return d.fr.toAPI(st), nil
}

// partialVisible: friends may get chunks of a download going into a share
// they can see (they'll see the finished file there too).
func (d *downloads) partialVisible(p identity.PeerID, dir string) bool {
	sh, ok := d.sh.containing(dir)
	return ok && (sh.AllFriends || slices.Contains(sh.Friends, p))
}

func (d *downloads) detail(_ context.Context, _ *control.Session, p json.RawMessage) (any, error) {
	req, err := decode[api.DownloadDetailParams](p)
	if err != nil {
		return nil, err
	}
	cells := req.Cells
	if cells <= 0 {
		cells = detailCells
	}
	det, ok := d.m.Detail(req.ID, min(cells, transfer.MaxCells))
	if !ok {
		return nil, &control.Error{Code: control.CodeNotFound, Message: transfer.ErrUnknown.Error()}
	}
	out := api.DownloadDetail{Download: toAPIDownload(det.Info), Sources: []api.DownloadSource{},
		Map: base64.StdEncoding.EncodeToString(det.Map), Cells: len(det.Map), Peers: []string{}}
	for _, s := range det.Sources {
		out.Sources = append(out.Sources, api.DownloadSource{Friend: s.Peer.String(), State: s.State,
			Complete: s.Complete, Available: s.Available, BytesPerSec: s.BytesPerSec, InFlight: s.InFlight,
			Pipeline: s.Pipeline, Chunks: s.Chunks, Bytes: s.Bytes, Strikes: s.Strikes, Error: s.Error})
	}
	for _, p := range det.Peers {
		out.Peers = append(out.Peers, p.String())
	}
	return out, nil
}

// progressLoop sends download.progress and upload.progress while transfers
// run, and once more when they stop.
func (d *downloads) progressLoop(ctx context.Context) {
	dt := time.NewTicker(downloadProgressEvery)
	defer dt.Stop()
	ut := time.NewTicker(uploadProgressEvery)
	defer ut.Stop()
	var downloading, uploading bool
	for {
		select {
		case <-ctx.Done():
			return
		case <-dt.C:
			ev := api.DownloadProgressEvent{Downloads: []api.DownloadProgress{}}
			for _, in := range d.m.Active() {
				pr := api.DownloadProgress{ID: in.ID, Status: in.Status, DoneBytes: in.DoneBytes,
					ChunksDone: in.ChunksDone, BytesPerSec: in.BytesPerSec,
					EtaSeconds: eta(in.Left(), in.BytesPerSec), Sources: in.Sources}
				if in.Current != (identity.PeerID{}) {
					pr.Current = in.Current.String()
				}
				ev.Downloads = append(ev.Downloads, pr)
				ev.BytesPerSec += in.BytesPerSec
			}
			if len(ev.Downloads) > 0 || downloading {
				d.srv.Broadcast("download.progress", ev)
			}
			downloading = len(ev.Downloads) > 0
		case <-ut.C:
			ev := d.uploads()
			active := slices.ContainsFunc(ev.Uploads, func(u api.Upload) bool { return u.Active })
			if active || uploading {
				d.srv.Broadcast("upload.progress", ev)
			}
			uploading = active
		}
	}
}
