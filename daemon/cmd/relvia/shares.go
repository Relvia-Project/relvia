// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/api"
)

func formatBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}

func splitIDs(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// parseOnOff parses an on/off flag value.
func parseOnOff(name, v string) (*bool, error) {
	switch strings.ToLower(v) {
	case "":
		return nil, nil
	case "on", "yes", "true":
		t := true
		return &t, nil
	case "off", "no", "false":
		f := false
		return &f, nil
	}
	return nil, fmt.Errorf("--%s takes on or off", name)
}

// parseRescan parses a rescan interval ("12h", "30m", "default" or "0").
func parseRescan(v string) (*int, error) {
	if v == "" {
		return nil, nil
	}
	if v == "default" || v == "0" {
		z := 0
		return &z, nil
	}
	d, err := time.ParseDuration(v)
	if err != nil || d < time.Minute {
		return nil, fmt.Errorf("--rescan takes a duration of at least 1m (e.g. 12h), or default")
	}
	m := int(d / time.Minute)
	return &m, nil
}

// formatMinutes formats an interval as "24h", "90m" or "1h30m".
func formatMinutes(m int) string {
	switch {
	case m%60 == 0:
		return fmt.Sprintf("%dh", m/60)
	case m < 60:
		return fmt.Sprintf("%dm", m)
	}
	return fmt.Sprintf("%dh%dm", m/60, m%60)
}

func parseShareID(s string) (int64, error) {
	id, err := strconv.ParseInt(s, 10, 64)
	if err != nil || id <= 0 {
		return 0, fmt.Errorf("%q is not a share ID (see relvia shares)", s)
	}
	return id, nil
}

func cmdShares(g globals, args []string, out io.Writer) error {
	if len(args) == 0 {
		args = []string{"list"}
	}
	switch args[0] {
	case "list":
		var list []api.Share
		if err := call(g, "shares.list", nil, &list); err != nil {
			return err
		}
		if len(list) == 0 {
			fmt.Fprintln(out, "Nothing shared yet. Share a folder with: relvia shares add PATH")
			return nil
		}
		tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "ID\tNAME\tFILES\tSIZE\tVISIBLE TO\tPATH")
		for _, s := range list {
			vis := "all friends"
			if !s.AllFriends {
				vis = fmt.Sprintf("%d friend(s)", len(s.Friends))
			}
			path := s.Path
			if s.Error != "" {
				path += "  (" + s.Error + ")"
			}
			switch s.Watch {
			case "tooManyFolders":
				path += "  (too many folders to watch; changes found by rescans)"
			case "unavailable":
				path += "  (not watched for changes)"
			case "off":
				path += "  (watching off)"
			}
			if s.RescanMinutes > 0 {
				path += "  (rescanned every " + formatMinutes(s.RescanMinutes) + ")"
			}
			fmt.Fprintf(tw, "%d\t%s\t%d\t%s\t%s\t%s\n", s.ID, s.Name, s.Files, formatBytes(s.Bytes), vis, path)
		}
		return tw.Flush()
	case "browse":
		return sharesBrowse(g, args[1:], out)
	case "add":
		fs := flag.NewFlagSet("shares add", flag.ContinueOnError)
		name := fs.String("name", "", "name friends see (default: the folder name)")
		friends := fs.String("friends", "", "comma-separated friend IDs; only they see it (default: all friends)")
		threads := fs.Int("threads", 0, "hashing threads for this folder's drive (0 = automatic)")
		watch := fs.String("watch", "", "watch for changes: on (default) or off")
		rescan := fs.String("rescan", "", "full rescan interval, e.g. 24h (default: the daemon's)")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if fs.NArg() != 1 {
			return errors.New("usage: relvia shares add [--name N] [--friends ID,...] [--threads N] [--watch on|off] [--rescan DUR] PATH")
		}
		w, err := parseOnOff("watch", *watch)
		if err != nil {
			return err
		}
		rs, err := parseRescan(*rescan)
		if err != nil {
			return err
		}
		path, err := filepath.Abs(fs.Arg(0))
		if err != nil {
			return err
		}
		p := api.ShareAddParams{Path: path, Name: *name, Threads: *threads, Watch: w}
		if rs != nil {
			p.RescanMinutes = *rs
		}
		if ids := splitIDs(*friends); len(ids) > 0 {
			all := false
			p.AllFriends, p.Friends = &all, ids
		}
		var s api.Share
		if err := call(g, "shares.add", p, &s); err != nil {
			return err
		}
		fmt.Fprintf(out, "Sharing %s as %q (ID %d). Indexing has started; see relvia index.\n", s.Path, s.Name, s.ID)
		return nil
	case "remove":
		if len(args) != 2 {
			return errors.New("usage: relvia shares remove ID")
		}
		id, err := parseShareID(args[1])
		if err != nil {
			return err
		}
		if err := call(g, "shares.remove", api.ShareIDParams{ID: id}, nil); err != nil {
			return err
		}
		fmt.Fprintln(out, "Share removed. Its files are no longer visible to friends.")
		return nil
	case "set":
		fs := flag.NewFlagSet("shares set", flag.ContinueOnError)
		name := fs.String("name", "", "new name friends see")
		all := fs.Bool("all", false, "make it visible to all friends")
		friends := fs.String("friends", "", "comma-separated friend IDs; only they see it")
		threads := fs.Int("threads", -1, "hashing threads (0 = automatic)")
		watch := fs.String("watch", "", "watch for changes: on or off")
		rescan := fs.String("rescan", "", "full rescan interval, e.g. 24h, or default")
		if len(args) < 2 {
			return errors.New("usage: relvia shares set ID [--name N] [--all | --friends ID,...] [--threads N] [--watch on|off] [--rescan DUR|default]")
		}
		id, err := parseShareID(args[1])
		if err != nil {
			return err
		}
		if err := fs.Parse(args[2:]); err != nil {
			return err
		}
		p := api.ShareUpdateParams{ID: id}
		if *name != "" {
			p.Name = name
		}
		if *all {
			t := true
			p.AllFriends = &t
		} else if *friends != "" {
			f, ids := false, splitIDs(*friends)
			p.AllFriends, p.Friends = &f, &ids
		}
		if *threads >= 0 {
			p.Threads = threads
		}
		if p.Watch, err = parseOnOff("watch", *watch); err != nil {
			return err
		}
		if p.RescanMinutes, err = parseRescan(*rescan); err != nil {
			return err
		}
		var s api.Share
		if err := call(g, "shares.update", p, &s); err != nil {
			return err
		}
		fmt.Fprintf(out, "Updated share %d (%q).\n", s.ID, s.Name)
		return nil
	case "rescan":
		var p api.ShareIDParams
		if len(args) == 2 {
			id, err := parseShareID(args[1])
			if err != nil {
				return err
			}
			p.ID = id
		} else if len(args) > 2 {
			return errors.New("usage: relvia shares rescan [ID]")
		}
		if err := call(g, "shares.rescan", p, nil); err != nil {
			return err
		}
		fmt.Fprintln(out, "Rescan started.")
		return nil
	}
	return fmt.Errorf("unknown shares command %q (see relvia help)", args[0])
}

// cmdIndexSettings shows or changes the ignore patterns and the rescan
// interval.
func cmdIndexSettings(g globals, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("index settings", flag.ContinueOnError)
	var ignore multiFlag
	fs.Var(&ignore, "ignore", "a file or folder name pattern never to share (repeatable; replaces the list)")
	clear := fs.Bool("clear-ignore", false, "remove all extra ignore patterns")
	rescan := fs.String("rescan", "", "full rescan interval, e.g. 6h, 30m or 0 for never")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errors.New("usage: relvia index settings [--ignore PATTERN]... [--clear-ignore] [--rescan DUR]")
	}
	var req api.IndexSettingsParams
	if len(ignore) > 0 || *clear {
		list := []string(ignore)
		if list == nil {
			list = []string{}
		}
		req.Ignore = &list
	}
	if *rescan != "" {
		d, err := time.ParseDuration(*rescan)
		if *rescan == "0" {
			d, err = 0, nil
		}
		if err != nil || d < 0 {
			return fmt.Errorf("--rescan: want a duration such as 6h, not %q", *rescan)
		}
		m := int(d / time.Minute)
		req.RescanMinutes = &m
	}
	method := "index.getSettings"
	if req.Ignore != nil || req.RescanMinutes != nil {
		method = "index.setSettings"
	}
	var st api.IndexSettings
	if err := call(g, method, req, &st); err != nil {
		return err
	}
	tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	extra := strings.Join(st.Ignore, " ")
	if extra == "" {
		extra = "(none)"
	}
	fmt.Fprintf(tw, "Ignored:\t%s\n", extra)
	fmt.Fprintf(tw, "Always ignored:\t%s, and hidden files\n", strings.Join(st.DefaultIgnore, " "))
	if st.RescanMinutes == 0 {
		fmt.Fprintln(tw, "Full rescan:\tnever")
	} else {
		fmt.Fprintf(tw, "Full rescan:\tevery %s\n", time.Duration(st.RescanMinutes)*time.Minute)
	}
	return tw.Flush()
}

func cmdIndex(g globals, args []string, out io.Writer) error {
	method := "index.status"
	if len(args) > 0 {
		switch args[0] {
		case "status":
		case "pause":
			method = "index.pause"
		case "resume":
			method = "index.resume"
		case "settings":
			return cmdIndexSettings(g, args[1:], out)
		default:
			return fmt.Errorf("unknown index command %q (see relvia help)", args[0])
		}
	}
	var st api.IndexStatus
	if err := call(g, method, nil, &st); err != nil {
		return err
	}
	tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintf(tw, "State:\t%s\n", st.State)
	if st.FilesTotal > 0 {
		fmt.Fprintf(tw, "Files:\t%d / %d\n", st.FilesDone, st.FilesTotal)
		fmt.Fprintf(tw, "Data:\t%s / %s\n", formatBytes(st.BytesDone), formatBytes(st.BytesTotal))
	}
	if st.BytesPerSec > 0 && st.State != api.IndexIdle {
		fmt.Fprintf(tw, "Speed:\t%s/s\n", formatBytes(int64(st.BytesPerSec)))
	}
	if st.EtaSeconds >= 0 && st.State == api.IndexHashing {
		fmt.Fprintf(tw, "Remaining:\t%s\n", (time.Duration(st.EtaSeconds) * time.Second).String())
	}
	if st.CurrentPath != "" {
		fmt.Fprintf(tw, "Hashing:\t%s\n", st.CurrentPath)
	}
	if st.Errors > 0 {
		fmt.Fprintf(tw, "Unreadable:\t%d file(s)\n", st.Errors)
	}
	return tw.Flush()
}

// sharesBrowse lists our shares or a folder in one, as friends get them:
// all of them, or (--as) only those one friend can see.
func sharesBrowse(g globals, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("shares browse", flag.ContinueOnError)
	as := fs.String("as", "", "only what this friend sees (name, ID or fingerprint)")
	only := fs.Bool("only-copies", false, "only files that no friend shares a copy of with you")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 1 {
		return errors.New("usage: relvia shares browse [--as FRIEND] [--only-copies] [SHARE[/PATH]]")
	}
	var p api.ShareBrowseParams
	if *as != "" {
		names, err := friendNames(g)
		if err != nil {
			return err
		}
		if p.AsFriend, err = friendArg(names, *as); err != nil {
			return err
		}
	}
	p.OnlyCopies = *only && fs.NArg() == 0
	top, err := ownSharesAll(g, p)
	if err != nil {
		return err
	}
	if fs.NArg() == 0 {
		if len(top.Folders) == 0 {
			if *only {
				fmt.Fprintln(out, "No files with only one copy, as far as you can see.")
			} else if *as != "" {
				fmt.Fprintln(out, "You share nothing with them.")
			} else {
				fmt.Fprintln(out, "Nothing shared yet. Share a folder with: relvia shares add PATH")
			}
			return nil
		}
		return printListing(out, top, false)
	}
	share, path, err := resolveSharePath(top, fs.Arg(0))
	if err != nil {
		return err
	}
	p.ShareID, p.Path, p.OnlyCopies = share.ShareID, path, *only
	l, err := ownSharesAll(g, p)
	if err != nil {
		return err
	}
	return printListing(out, l, false)
}
