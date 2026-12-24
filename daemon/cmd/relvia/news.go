// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"text/tabwriter"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/api"
)

func cmdNew(g globals, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("new", flag.ContinueOnError)
	kinds := fs.String("kind", "", "only these kinds: video, audio, image, archive, document, other (comma-separated)")
	friends := fs.String("friends", "", "only these friends (names, IDs or fingerprints, comma-separated)")
	online := fs.Bool("online", false, "only friends who are online")
	minSize := fs.String("min-size", "", "smallest size, e.g. 700M")
	maxSize := fs.String("max-size", "", "largest size, e.g. 4G")
	limit := fs.Int("limit", 100, "most entries to show")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errors.New("usage: relvia new [flags]")
	}
	names, err := friendNames(g)
	if err != nil {
		return err
	}
	p := api.NewsListParams{Limit: *limit}
	p.Kinds, p.OnlineOnly = splitIDs(*kinds), *online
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
	var res api.NewsList
	if err := call(g, "news.list", p, &res); err != nil {
		return err
	}
	if len(res.Entries) == 0 {
		fmt.Fprintln(out, "Nothing new.")
		return nil
	}
	tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "ADDED\tFRIEND\tSIZE\tFILES\tWHERE")
	for _, e := range res.Entries {
		where := e.ShareName + "/"
		if e.Path != "" {
			where += e.Path + "/"
		}
		if e.File != nil {
			if e.File.Path != "" {
				where += e.File.Path + "/"
			}
			where += e.File.Name
		}
		note := ""
		if e.Have != nil && *e.Have == e.Files {
			note = "(you have it)"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%d\t%s\t%s\n", e.SeenAt.Local().Format("2006-01-02 15:04"),
			names[e.Friend], formatBytes(e.Bytes), e.Files, where, note)
	}
	return tw.Flush()
}
