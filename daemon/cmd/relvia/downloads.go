// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"git.drakia.xyz/Relvia/slop/daemon/internal/api"
)

// cmdGet downloads a file or folder from a friend's share.
func cmdGet(g globals, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("get", flag.ContinueOnError)
	to := fs.String("to", "", "folder to save in, on the daemon's machine (default: the download folder)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 2 {
		return errors.New("usage: relvia get [--to DIR] FRIEND SHARE[/PATH]")
	}
	dir := *to
	if dir != "" {
		abs, err := filepath.Abs(dir)
		if err != nil {
			return err
		}
		dir = abs
	}
	names, err := friendNames(g)
	if err != nil {
		return err
	}
	friend, err := friendArg(names, fs.Arg(0))
	if err != nil {
		return err
	}
	var top api.BrowseListing
	if err := call(g, "browse.list", api.BrowseParams{Friend: friend}, &top); err != nil {
		return err
	}
	share, path, err := resolveSharePath(top, fs.Arg(1))
	if err != nil {
		return err
	}
	folder := func(p string) error {
		var res api.DownloadAddFolderResult
		if err := call(g, "downloads.addFolder", api.DownloadAddFolderParams{Friend: friend, ShareID: share.ShareID,
			Path: p, Dir: dir}, &res); err != nil {
			return err
		}
		fmt.Fprintf(out, "Queued folder %q: %s, %s\n", res.Group.Name, plural(int64(res.Files), "file", "files"),
			formatBytes(res.Bytes))
		return nil
	}
	if path == "" {
		return folder("")
	}
	parent, name := "", path
	if i := strings.LastIndex(path, "/"); i >= 0 {
		parent, name = path[:i], path[i+1:]
	}
	var l api.BrowseListing
	if err := call(g, "browse.list", api.BrowseParams{Friend: friend, ShareID: share.ShareID, Path: parent}, &l); err != nil {
		return err
	}
	for _, f := range l.Files {
		if f.Name == name {
			var d api.Download
			if err := call(g, "downloads.add", api.DownloadAddParams{Friend: friend, Hash: f.Hash, Size: f.Size,
				Name: f.Name, Dir: dir}, &d); err != nil {
				return err
			}
			fmt.Fprintf(out, "Queued %s (%s) as download %d\n", f.Name, formatBytes(f.Size), d.ID)
			return nil
		}
	}
	for _, f := range l.Folders {
		if f.Name == name {
			return folder(path)
		}
	}
	return fmt.Errorf("no file or folder %q in %s/%s", name, share.Name, parent)
}

func parseIDs(args []string) ([]int64, error) {
	var ids []int64
	for _, a := range args {
		for _, s := range splitIDs(a) {
			id, err := strconv.ParseInt(s, 10, 64)
			if err != nil || id <= 0 {
				return nil, fmt.Errorf("bad download number %q", s)
			}
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return nil, errors.New("give one or more download numbers (see relvia downloads)")
	}
	return ids, nil
}

func percent(done, total int64) string {
	if total <= 0 {
		return "100%"
	}
	return fmt.Sprintf("%d%%", done*100/total)
}

func formatRate(bps float64) string {
	if bps <= 0 {
		return ""
	}
	return formatBytes(int64(bps)) + "/s"
}

func formatETA(secs int64) string {
	if secs < 0 {
		return ""
	}
	if secs >= 3600 {
		return fmt.Sprintf("%dh%02dm", secs/3600, secs%3600/60)
	}
	return fmt.Sprintf("%dm%02ds", secs/60, secs%60)
}

func downloadState(d api.Download) string {
	s := d.State
	if d.Status != "" && d.Status != "downloading" {
		s += " (" + d.Status + ")"
	}
	if d.Sequential && d.State != api.DownloadCompleted {
		s += " [in order]"
	}
	if d.Error != "" {
		s += ": " + d.Error
	}
	return s
}

func cmdDownloads(g globals, args []string, out io.Writer) error {
	sub := "list"
	if len(args) > 0 {
		sub, args = args[0], args[1:]
	}
	switch sub {
	case "list":
		var l api.DownloadList
		if err := call(g, "downloads.list", nil, &l); err != nil {
			return err
		}
		if len(l.Downloads) == 0 {
			fmt.Fprintln(out, "No downloads.")
			return nil
		}
		names, err := friendNames(g)
		if err != nil {
			return err
		}
		groups := map[int64]string{}
		for _, gr := range l.Groups {
			groups[gr.ID] = gr.Name
		}
		tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "#\tNAME\tSIZE\tDONE\tSPEED\tETA\tFROM\tSTATE")
		for _, d := range l.Downloads {
			name := d.Name
			if d.GroupID != 0 {
				name = groups[d.GroupID] + "/" + d.RelDir
				name = strings.TrimSuffix(name, "/") + "/" + d.Name
			}
			who := d.Friend
			if d.Current != "" {
				who = d.Current
			}
			from := names[who]
			if from == "" && len(who) >= 8 {
				from = who[:8]
			}
			if d.Sources > 1 {
				from += fmt.Sprintf(" +%d", d.Sources-1)
			}
			fmt.Fprintf(tw, "%d\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", d.ID, name, formatBytes(d.Size),
				percent(d.DoneBytes, d.Size), formatRate(d.BytesPerSec), formatETA(d.EtaSeconds), from, downloadState(d))
		}
		return tw.Flush()
	case "pause", "resume", "cancel":
		fs := flag.NewFlagSet("downloads "+sub, flag.ContinueOnError)
		keep := fs.Bool("keep", false, "cancel: keep the partial file, so getting it again carries on")
		if err := fs.Parse(args); err != nil {
			return err
		}
		ids, err := parseIDs(fs.Args())
		if err != nil {
			return err
		}
		return call(g, "downloads."+sub, api.DownloadIDsParams{IDs: ids, KeepPartial: *keep}, nil)
	case "move":
		if len(args) < 2 {
			return errors.New("usage: relvia downloads move ID[,ID...] top|up|down|bottom")
		}
		ids, err := parseIDs(args[:len(args)-1])
		if err != nil {
			return err
		}
		return call(g, "downloads.move", api.DownloadMoveParams{IDs: ids, To: args[len(args)-1]}, nil)
	case "order":
		if len(args) < 2 || (args[len(args)-1] != "on" && args[len(args)-1] != "off") {
			return errors.New("usage: relvia downloads order ID[,ID...] on|off")
		}
		ids, err := parseIDs(args[:len(args)-1])
		if err != nil {
			return err
		}
		return call(g, "downloads.setSequential", api.DownloadSequentialParams{IDs: ids,
			Sequential: args[len(args)-1] == "on"}, nil)
	case "clear":
		return call(g, "downloads.clear", nil, nil)
	case "show":
		if len(args) != 1 {
			return errors.New("usage: relvia downloads show ID")
		}
		ids, err := parseIDs(args)
		if err != nil {
			return err
		}
		return showDownload(g, ids[0], out)
	case "settings":
		fs := flag.NewFlagSet("downloads settings", flag.ContinueOnError)
		dir := fs.String("dir", "", "download folder (on the daemon's machine)")
		share := fs.String("share", "", "on: friends can see the download folder; off: nobody can")
		maxActive := fs.Int("max", 0, "downloads running at once")
		up := fs.String("up", "", "overall upload limit per second (e.g. 2M, 500K; 0 for none)")
		down := fs.String("down", "", "overall download limit per second (0 for none)")
		slots := fs.Int("slots", 0, "chunks sent at once, to all friends")
		altUp := fs.String("alt-up", "", "alternate upload limit, used during the schedule")
		altDown := fs.String("alt-down", "", "alternate download limit, used during the schedule")
		sched := fs.String("schedule", "", `when the alternate limits apply: HH:MM-HH:MM, "always" or "off"`)
		days := fs.String("days", "", "the schedule's days: all, weekdays, weekends, or a list like mon,wed,fri")
		if err := fs.Parse(args); err != nil {
			return err
		}
		var p api.DownloadSettingsParams
		set := false
		if *dir != "" {
			abs, err := filepath.Abs(*dir)
			if err != nil {
				return err
			}
			p.Dir, set = &abs, true
		}
		if *share != "" {
			v, err := parseOnOff("share", *share)
			if err != nil {
				return err
			}
			p.ShareDownloads, set = v, true
		}
		if *maxActive != 0 {
			p.MaxActive, set = maxActive, true
		}
		if *slots != 0 {
			p.UploadSlots, set = slots, true
		}
		for _, l := range []struct {
			flag string
			dst  **int64
		}{{*up, &p.UploadLimit}, {*down, &p.DownloadLimit}, {*altUp, &p.AltUploadLimit},
			{*altDown, &p.AltDownloadLimit}} {
			if l.flag != "" {
				v, err := parseRate(l.flag)
				if err != nil {
					return err
				}
				*l.dst, set = &v, true
			}
		}
		if *sched != "" || *days != "" {
			var cur api.DownloadSettings
			if err := call(g, "downloads.getSettings", nil, &cur); err != nil {
				return err
			}
			s := cur.Schedule
			if err := parseSchedule(&s, *sched, *days); err != nil {
				return err
			}
			p.Schedule, set = &s, true
		}
		var st api.DownloadSettings
		method, params := "downloads.getSettings", any(nil)
		if set {
			method, params = "downloads.setSettings", p
		}
		if err := call(g, method, params, &st); err != nil {
			return err
		}
		tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
		fmt.Fprintf(tw, "Download folder:\t%s\n", st.Dir)
		visible := "nobody"
		if st.ShareDownloads {
			visible = "all friends"
		}
		fmt.Fprintf(tw, "Visible to:\t%s\n", visible)
		if st.SharePath != "" && st.SharePath != st.Dir {
			fmt.Fprintf(tw, "\t(inside the share %s, whose visibility applies)\n", st.SharePath)
		}
		if st.ShareError != "" {
			fmt.Fprintf(tw, "Not shared:\t%s\n", st.ShareError)
		}
		fmt.Fprintf(tw, "Running at once:\t%d\n", st.MaxActive)
		fmt.Fprintf(tw, "Upload limit:\t%s\n", limitText(st.UploadLimit))
		fmt.Fprintf(tw, "Download limit:\t%s\n", limitText(st.DownloadLimit))
		fmt.Fprintf(tw, "Upload slots:\t%d\n", st.UploadSlots)
		fmt.Fprintf(tw, "Alternate limits:\tup %s, down %s\n", limitText(st.AltUploadLimit),
			limitText(st.AltDownloadLimit))
		fmt.Fprintf(tw, "Schedule:\t%s\n", scheduleText(st.Schedule, st.AltActive))
		return tw.Flush()
	}
	return fmt.Errorf("unknown downloads command %q", sub)
}

var dayNames = []string{"sun", "mon", "tue", "wed", "thu", "fri", "sat"}

// parseSchedule applies --schedule and --days to s.
func parseSchedule(s *api.LimitSchedule, when, days string) error {
	switch strings.ToLower(strings.TrimSpace(when)) {
	case "":
	case "off":
		s.Enabled = false
	case "always":
		s.Enabled, s.From, s.To = true, 0, 0
	default:
		from, to, ok := strings.Cut(when, "-")
		var err error
		if ok {
			if s.From, err = parseClock(from); err == nil {
				s.To, err = parseClock(to)
			}
		}
		if !ok || err != nil {
			return fmt.Errorf("--schedule: want HH:MM-HH:MM, always or off, not %q", when)
		}
		s.Enabled = true
	}
	switch strings.ToLower(strings.TrimSpace(days)) {
	case "":
	case "all":
		s.Days = []int{0, 1, 2, 3, 4, 5, 6}
	case "weekdays":
		s.Days = []int{1, 2, 3, 4, 5}
	case "weekends":
		s.Days = []int{0, 6}
	default:
		s.Days = nil
		for name := range strings.SplitSeq(strings.ToLower(days), ",") {
			name = strings.TrimSpace(name)
			i := slices.IndexFunc(dayNames, func(d string) bool { return len(name) >= 3 && strings.HasPrefix(name, d) })
			if i < 0 {
				return fmt.Errorf("--days: unknown day %q", name)
			}
			s.Days = append(s.Days, i)
		}
	}
	return nil
}

func parseClock(s string) (int, error) {
	t, err := time.Parse("15:04", strings.TrimSpace(s))
	if err != nil {
		return 0, err
	}
	return t.Hour()*60 + t.Minute(), nil
}

func scheduleText(s api.LimitSchedule, active bool) string {
	if !s.Enabled {
		return "off"
	}
	if len(s.Days) == 0 {
		return "no days"
	}
	var days []string
	for _, d := range s.Days {
		days = append(days, dayNames[d])
	}
	when := fmt.Sprintf("%02d:%02d-%02d:%02d", s.From/60, s.From%60, s.To/60, s.To%60)
	if s.From == s.To {
		when = "all day"
	}
	out := when + " on " + strings.Join(days, ",")
	if active {
		out += " (in effect now)"
	}
	return out
}

// parseRate reads a speed limit: bytes per second with an optional K, M
// or G suffix; 0, "none" or "off" for no limit.
func parseRate(s string) (int64, error) {
	s = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(s)), "/s")
	if s == "none" || s == "off" {
		return 0, nil
	}
	return parseSize(s)
}

func limitText(l int64) string {
	if l <= 0 {
		return "none"
	}
	return formatBytes(l) + "/s"
}

// chunkBar draws a chunk map as text: # done, - being fetched, : partly
// done, . missing.
func chunkBar(cells []byte) string {
	var b strings.Builder
	for _, c := range cells {
		switch {
		case c >= api.CellDone:
			b.WriteByte('#')
		case c == api.CellRequested:
			b.WriteByte('-')
		case c == api.CellPartly:
			b.WriteByte(':')
		default:
			b.WriteByte('.')
		}
	}
	return b.String()
}

func showDownload(g globals, id int64, out io.Writer) error {
	var det api.DownloadDetail
	if err := call(g, "downloads.detail", api.DownloadDetailParams{ID: id, Cells: 64}, &det); err != nil {
		return err
	}
	names, err := friendNames(g)
	if err != nil {
		return err
	}
	name := func(id string) string {
		if n := names[id]; n != "" {
			return n
		}
		if len(id) >= 8 {
			return id[:8]
		}
		return id
	}
	d := det.Download
	tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintf(tw, "Name:\t%s\n", d.Name)
	fmt.Fprintf(tw, "State:\t%s\n", downloadState(d))
	fmt.Fprintf(tw, "Done:\t%s of %s (%s), %d of %d chunks\n", formatBytes(d.DoneBytes), formatBytes(d.Size),
		percent(d.DoneBytes, d.Size), d.ChunksDone, d.Chunks)
	if d.BytesPerSec > 0 {
		fmt.Fprintf(tw, "Speed:\t%s, %s left\n", formatRate(d.BytesPerSec), formatETA(d.EtaSeconds))
	}
	fmt.Fprintf(tw, "Added from:\t%s\n", name(d.Friend))
	if err := tw.Flush(); err != nil {
		return err
	}
	if cells, err := base64.StdEncoding.DecodeString(det.Map); err == nil && len(cells) > 0 {
		fmt.Fprintf(out, "\n[%s]\n", chunkBar(cells))
	}
	if len(det.Sources) == 0 {
		return nil
	}
	fmt.Fprintln(out)
	tw = tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "SOURCE\tSTATE\tHAS\tSPEED\tREQUESTS\tRECEIVED\tDAMAGED")
	for _, s := range det.Sources {
		has := "all"
		if !s.Complete {
			has = percent(s.Available, d.Chunks)
		}
		state := s.State
		if s.Error != "" {
			state += ": " + s.Error
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%d/%d\t%s\t%d\n", name(s.Friend), state, has, formatRate(s.BytesPerSec),
			s.InFlight, s.Pipeline, formatBytes(s.Bytes), s.Strikes)
	}
	return tw.Flush()
}

func cmdUploads(g globals, out io.Writer) error {
	var ev api.UploadsEvent
	if err := call(g, "uploads.list", nil, &ev); err != nil {
		return err
	}
	if len(ev.Uploads) == 0 {
		fmt.Fprintln(out, "No uploads in the last few minutes.")
		return nil
	}
	names, err := friendNames(g)
	if err != nil {
		return err
	}
	tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "NAME\tTO\tSENT\tSPEED\tSHARE")
	for _, u := range ev.Uploads {
		state := formatRate(u.BytesPerSec)
		if !u.Active {
			state = "finished"
		}
		where := u.ShareName + "/" + u.Path
		if u.Partial {
			where = "(still downloading it)"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s of %s\t%s\t%s\n", u.Name, names[u.Friend], formatBytes(u.Bytes),
			formatBytes(u.Size), state, where)
	}
	return tw.Flush()
}
