// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"strconv"
	"strings"
	"text/tabwriter"
	"unicode"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/api"
)

// friendNames maps friend IDs to display names, for output.
func friendNames(g globals) (map[string]string, error) {
	var list []api.Friend
	if err := call(g, "friends.list", nil, &list); err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, f := range list {
		name := f.Nickname
		if name == "" {
			name = f.Name
		}
		out[f.ID] = name
	}
	return out, nil
}

// friendArg lets a friend be named by their (nick)name as well as by ID
// or fingerprint.
func friendArg(names map[string]string, s string) (string, error) {
	var match []string
	for id, name := range names {
		if strings.EqualFold(name, s) {
			match = append(match, id)
		}
	}
	switch len(match) {
	case 0:
		return s, nil // let the daemon resolve IDs and fingerprints
	case 1:
		return match[0], nil
	}
	return "", fmt.Errorf("several friends are called %q; use a fingerprint", s)
}

func plural(n int64, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

func cmdBrowse(g globals, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("browse", flag.ContinueOnError)
	only := fs.Bool("only-copies", false, "only files that neither you nor another friend shares a copy of")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if args = fs.Args(); len(args) < 1 || len(args) > 2 {
		return errors.New("usage: relvia browse [--only-copies] FRIEND [SHARE[/PATH]]")
	}
	names, err := friendNames(g)
	if err != nil {
		return err
	}
	friend, err := friendArg(names, args[0])
	if err != nil {
		return err
	}
	var top api.BrowseListing
	if top, err = browseAll(g, api.BrowseParams{Friend: friend, OnlyCopies: *only && len(args) == 1}); err != nil {
		return err
	}
	if len(args) == 1 {
		if len(top.Folders) == 0 && *only {
			fmt.Fprintln(out, "Every file they share with you has a copy with you or another friend, as far as you can see.")
			return nil
		}
		if len(top.Folders) == 0 {
			fmt.Fprintln(out, "They share nothing with you (or their list hasn't arrived yet).")
			return nil
		}
		return printListing(out, top, true)
	}
	share, path, err := resolveSharePath(top, args[1])
	if err != nil {
		return err
	}
	var l api.BrowseListing
	if l, err = browseAll(g, api.BrowseParams{Friend: friend, ShareID: share.ShareID, Path: path, OnlyCopies: *only}); err != nil {
		return err
	}
	return printListing(out, l, true)
}

// resolveSharePath splits "SHARE/PATH" and finds the share by name or
// number among a friend's shares (top is their top-level listing).
func resolveSharePath(top api.BrowseListing, arg string) (*api.BrowseFolder, string, error) {
	shareName, path, _ := strings.Cut(strings.Trim(strings.ReplaceAll(arg, "\\", "/"), "/"), "/")
	var share *api.BrowseFolder
	for i, f := range top.Folders {
		if strings.EqualFold(f.Name, shareName) || strconv.FormatInt(f.ShareID, 10) == shareName {
			if share != nil {
				return nil, "", fmt.Errorf("several shares are called %q; give the share's number instead", shareName)
			}
			share = &top.Folders[i]
		}
	}
	if share == nil {
		return nil, "", fmt.Errorf("no share called %q", shareName)
	}
	return share, path, nil
}

// haveText notes that we already have a file, and where.
func haveText(c *api.LocalCopy, d *api.DownloadRef) string {
	switch {
	case c != nil:
		return "(you have it: " + c.ShareName + "/" + c.Path + ")"
	case d != nil:
		return fmt.Sprintf("(downloading: %s, download %d)", d.State, d.ID)
	}
	return ""
}

// printListing prints a folder listing; friend notes when a friend's list
// is the copy last received.
func printListing(out io.Writer, l api.BrowseListing, friend bool) error {
	tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	for _, f := range l.Folders {
		label := f.Name + "/"
		if l.ShareID == 0 {
			label = fmt.Sprintf("%s/ (share %d)", f.Name, f.ShareID)
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\n", label, formatBytes(f.Bytes), plural(f.Files, "file", "files"))
	}
	for _, f := range l.Files {
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", f.Name, formatBytes(f.Size), f.ModTime.Local().Format("2006-01-02 15:04"),
			haveText(f.Have, f.Downloading))
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	if friend && !l.Online {
		fmt.Fprintln(out, "(offline: this is their list as last received)")
	}
	return nil
}

// parseSize parses "700M", "1.5G", "1024" (bytes) and the like.
func parseSize(s string) (int64, error) {
	s = strings.TrimSpace(strings.ToUpper(s))
	s = strings.TrimSuffix(strings.TrimSuffix(s, "B"), "I")
	if s == "" {
		return 0, nil
	}
	mult := 1.0
	if u := s[len(s)-1]; !unicode.IsDigit(rune(u)) {
		i := strings.IndexByte("KMGT", u)
		if i < 0 {
			return 0, fmt.Errorf("bad size %q (e.g. 700M, 1.5G)", s)
		}
		mult = float64(int64(1) << (10 * (i + 1)))
		s = s[:len(s)-1]
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || v < 0 {
		return 0, fmt.Errorf("bad size %q (e.g. 700M, 1.5G)", s)
	}
	return int64(v * mult), nil
}

func cmdSearch(g globals, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("search", flag.ContinueOnError)
	kinds := fs.String("kind", "", "only these kinds: video, audio, image, archive, document, other (comma-separated)")
	friends := fs.String("friends", "", "only these friends (names, IDs or fingerprints, comma-separated)")
	online := fs.Bool("online", false, "only friends who are online")
	minSize := fs.String("min-size", "", "smallest size, e.g. 700M")
	maxSize := fs.String("max-size", "", "largest size, e.g. 4G")
	limit := fs.Int("limit", 50, "most results to show")
	all := fs.Bool("all", false, "list every copy of each result")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() == 0 {
		return errors.New("usage: relvia search [flags] TEXT")
	}
	names, err := friendNames(g)
	if err != nil {
		return err
	}
	p := api.SearchParams{Text: strings.Join(fs.Args(), " "), Kinds: splitIDs(*kinds), OnlineOnly: *online, Limit: *limit}
	for _, f := range splitIDs(*friends) {
		id, err := friendArg(names, f)
		if err != nil {
			return err
		}
		p.Friends = append(p.Friends, id)
	}
	if p.MinSize, err = parseSize(*minSize); err != nil {
		return err
	}
	if p.MaxSize, err = parseSize(*maxSize); err != nil {
		return err
	}
	var res api.SearchResults
	if err := call(g, "search.query", p, &res); err != nil {
		return err
	}
	if len(res.Results) == 0 && len(res.Folders) == 0 {
		fmt.Fprintln(out, "Nothing found.")
		return nil
	}
	if len(res.Folders) > 0 {
		tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "FOLDER\tFILES\tSIZE\tWHERE")
		for _, f := range res.Folders {
			where := location(names, api.SearchLocation{Friend: f.Friend, ShareName: f.ShareName, Path: f.Path})
			if !f.Online {
				where += " (offline)"
			}
			fmt.Fprintf(tw, "%s\t%d\t%s\t%s\n", f.Name, f.Files, formatBytes(f.Bytes), where)
		}
		if err := tw.Flush(); err != nil {
			return err
		}
		if res.TotalFolders > len(res.Folders) {
			fmt.Fprintf(out, "(%d of %d folders; --limit shows more)\n", len(res.Folders), res.TotalFolders)
		}
		if len(res.Results) == 0 {
			return nil
		}
		fmt.Fprintln(out)
	}
	tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "NAME\tSIZE\tSOURCES\tWHERE")
	for _, r := range res.Results {
		where := ""
		if len(r.Locations) > 0 {
			where = location(names, r.Locations[0])
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", r.Name, formatBytes(r.Size), sources(r), where, haveText(r.Have, r.Downloading))
		if *all {
			for _, l := range r.Locations[1:] {
				fmt.Fprintf(tw, "  %s\t\t\t%s\n", l.Name, location(names, l))
			}
		}
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	if res.Total > len(res.Results) {
		fmt.Fprintf(out, "(%d of %d results; --limit shows more)\n", len(res.Results), res.Total)
	}
	return nil
}

func sources(r api.SearchResult) string {
	if r.Sources == 1 {
		if r.Online == 1 {
			return "1 friend"
		}
		return "1 friend, offline"
	}
	return fmt.Sprintf("%d friends, %d online", r.Sources, r.Online)
}

func location(names map[string]string, l api.SearchLocation) string {
	p := l.ShareName
	if l.Path != "" {
		p += "/" + l.Path
	}
	who := names[l.Friend]
	if who == "" {
		who = l.Friend[:8]
	}
	return who + ": " + p
}
