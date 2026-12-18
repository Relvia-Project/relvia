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

	"git.drakia.xyz/Relvia/slop/daemon/internal/api"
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
			}
			fmt.Fprintf(tw, "%d\t%s\t%d\t%s\t%s\t%s\n", s.ID, s.Name, s.Files, formatBytes(s.Bytes), vis, path)
		}
		return tw.Flush()
	case "add":
		fs := flag.NewFlagSet("shares add", flag.ContinueOnError)
		name := fs.String("name", "", "name friends see (default: the folder name)")
		friends := fs.String("friends", "", "comma-separated friend IDs; only they see it (default: all friends)")
		threads := fs.Int("threads", 0, "hashing threads for this folder's drive (0 = automatic)")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if fs.NArg() != 1 {
			return errors.New("usage: relvia shares add [--name N] [--friends ID,...] [--threads N] PATH")
		}
		path, err := filepath.Abs(fs.Arg(0))
		if err != nil {
			return err
		}
		p := api.ShareAddParams{Path: path, Name: *name, Threads: *threads}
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
		if len(args) < 2 {
			return errors.New("usage: relvia shares set ID [--name N] [--all | --friends ID,...] [--threads N]")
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

func cmdIndex(g globals, args []string, out io.Writer) error {
	method := "index.status"
	if len(args) > 0 {
		switch args[0] {
		case "status":
		case "pause":
			method = "index.pause"
		case "resume":
			method = "index.resume"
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
