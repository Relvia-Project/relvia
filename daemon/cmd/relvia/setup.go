// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/term"

	"git.drakia.xyz/Relvia/slop/daemon/internal/api"
)

// cmdSetup is first-run setup without the GUI: name, download folder,
// shares, a network check and the friend code. Flags answer the questions
// for scripts; --yes takes the defaults for the rest.
func cmdSetup(g globals, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("setup", flag.ContinueOnError)
	name := fs.String("name", "", "your name, as friends see it")
	dir := fs.String("download-dir", "", "download folder (on the daemon's computer)")
	shareDl := fs.String("share-downloads", "", "on|off: friends can see what you download (default on)")
	var shares multiFlag
	fs.Var(&shares, "share", "a folder to share with all friends (repeatable)")
	yes := fs.Bool("yes", false, "don't ask; use the defaults for anything not given")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errors.New("usage: relvia setup [--name NAME] [--download-dir DIR] [--share-downloads on|off] [--share DIR]... [--yes]")
	}
	ask := !*yes && term.IsTerminal(int(os.Stdin.Fd()))
	in := bufio.NewReader(os.Stdin)
	prompt := func(q, def string) string {
		if def != "" {
			fmt.Fprintf(out, "%s [%s]: ", q, def)
		} else {
			fmt.Fprintf(out, "%s: ", q)
		}
		line, _ := in.ReadString('\n')
		if line = strings.TrimSpace(line); line != "" {
			return line
		}
		return def
	}

	// 1. Name.
	var id api.Identity
	if err := call(g, "identity.get", nil, &id); err != nil {
		return err
	}
	if *name == "" && ask {
		fmt.Fprintln(out, "Welcome to Relvia. A few questions, and you're ready to add friends.")
		fmt.Fprintln(out)
		*name = prompt("Your name, as friends see it", id.Name)
	}
	if *name != "" && *name != id.Name {
		if err := call(g, "identity.setName", api.SetNameParams{Name: *name}, &id); err != nil {
			return err
		}
	}

	// 2. Download folder, and whether friends can see it.
	var dl api.DownloadSettings
	if err := call(g, "downloads.getSettings", nil, &dl); err != nil {
		return err
	}
	if *dir == "" && ask {
		*dir = prompt("Download folder", dl.Dir)
	}
	share := true
	switch strings.ToLower(*shareDl) {
	case "on", "yes", "true":
	case "off", "no", "false":
		share = false
	case "":
		if ask {
			a := prompt("Share files you download with your friends? (recommended) [Y/n]", "")
			share = !strings.HasPrefix(strings.ToLower(a), "n")
		}
	default:
		return fmt.Errorf("--share-downloads: want on or off, not %q", *shareDl)
	}
	var change api.DownloadSettingsParams
	if *dir != "" && *dir != dl.Dir {
		abs, err := filepath.Abs(*dir)
		if err != nil {
			return err
		}
		change.Dir = &abs
	}
	if share != dl.ShareDownloads {
		change.ShareDownloads = &share
	}
	if change.Dir != nil || change.ShareDownloads != nil {
		if err := call(g, "downloads.setSettings", change, &dl); err != nil {
			return err
		}
	}

	// 3. Other folders to share.
	if len(shares) == 0 && ask {
		fmt.Fprintln(out, "Folders to share with all your friends (you can change who sees each later).")
		for {
			p := prompt("Folder to share (empty when done)", "")
			if p == "" {
				break
			}
			if err := addShare(g, p, out); err != nil {
				fmt.Fprintln(out, "  ", err)
			}
		}
	}
	for _, p := range shares {
		if err := addShare(g, p, out); err != nil {
			return err
		}
	}

	// 4. The network, and 5. the friend code.
	var st api.Status
	if err := call(g, "daemon.setupComplete", nil, &st); err != nil {
		return err
	}
	fmt.Fprintln(out)
	fmt.Fprintf(out, "Name:            %s\n", id.Name)
	fmt.Fprintf(out, "Download folder: %s (%s)\n", dl.Dir, map[bool]string{true: "shared with friends", false: "not shared"}[dl.ShareDownloads])
	var ns api.NetStatus
	if err := call(g, "net.status", nil, &ns); err == nil && ns.Summary != "" {
		fmt.Fprintf(out, "Network:         %s\n", ns.Summary)
		if ns.Explanation != "" {
			fmt.Fprintf(out, "                 %s\n", ns.Explanation)
		}
	}
	var fc api.FriendCode
	if err := call(g, "identity.friendCode", nil, &fc); err != nil {
		return err
	}
	fmt.Fprintln(out)
	fmt.Fprintln(out, "Your friend code (send it to a friend, and add theirs with relvia friends add):")
	fmt.Fprintln(out, fc.Code)
	return nil
}

func addShare(g globals, p string, out io.Writer) error {
	abs, err := filepath.Abs(p)
	if err != nil {
		return err
	}
	var sh api.Share
	if err := call(g, "shares.add", api.ShareAddParams{Path: abs}, &sh); err != nil {
		return fmt.Errorf("couldn't share %s: %w", abs, err)
	}
	fmt.Fprintf(out, "Sharing %s as %q.\n", abs, sh.Name)
	return nil
}
