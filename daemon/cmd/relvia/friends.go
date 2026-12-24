// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/api"
)

func cmdID(g globals, out io.Writer) error {
	var id api.Identity
	if err := call(g, "identity.get", nil, &id); err != nil {
		return err
	}
	tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintf(tw, "Name:\t%s\n", id.Name)
	fmt.Fprintf(tw, "Fingerprint:\t%s\n", id.Fingerprint)
	if id.ListenError != "" {
		fmt.Fprintf(tw, "Peer port:\tNOT OPEN: %s\n", id.ListenError)
	} else {
		fmt.Fprintf(tw, "Peer port:\t%s (UDP)\n", id.ListenAddress)
	}
	fmt.Fprintf(tw, "Addresses:\t%s\n", strings.Join(id.Addresses, ", "))
	if err := tw.Flush(); err != nil {
		return err
	}
	fmt.Fprintf(out, "\nFriend code (not secret; send it to friends through a channel you trust):\n%s\n", id.FriendCode)
	return nil
}

func cmdCode(g globals, out io.Writer) error {
	var fc api.FriendCode
	if err := call(g, "identity.friendCode", nil, &fc); err != nil {
		return err
	}
	fmt.Fprintln(out, fc.Code)
	return nil
}

func cmdName(g globals, args []string, out io.Writer) error {
	if len(args) == 0 {
		var id api.Identity
		if err := call(g, "identity.get", nil, &id); err != nil {
			return err
		}
		fmt.Fprintln(out, id.Name)
		return nil
	}
	var id api.Identity
	if err := call(g, "identity.setName", api.SetNameParams{Name: strings.Join(args, " ")}, &id); err != nil {
		return err
	}
	fmt.Fprintf(out, "Your name is now %q.\n", id.Name)
	return nil
}

func displayName(f api.Friend) string {
	if f.Nickname != "" && f.Nickname != f.Name {
		return fmt.Sprintf("%s (%s)", f.Nickname, f.Name)
	}
	return f.Name
}

// namesOf maps friends' IDs to the names shown for them.
func namesOf(list []api.Friend) map[string]string {
	names := map[string]string{}
	for _, f := range list {
		names[f.ID] = displayName(f)
	}
	return names
}

// nameOr is a friend's name, or fallback for an ID that isn't a friend
// (any more).
func nameOr(names map[string]string, id, fallback string) string {
	if n := names[id]; n != "" {
		return n
	}
	return fallback
}

func friendStateText(f api.Friend) string {
	switch {
	case f.State == api.FriendOnline:
		if f.LatencyMs != nil {
			if *f.LatencyMs < 1 {
				return "online, <1 ms"
			}
			return fmt.Sprintf("online, %.0f ms", *f.LatencyMs)
		}
		return "online"
	case f.RequestSent:
		return "waiting for them to accept"
	case f.State == api.FriendConnecting:
		return "connecting"
	case f.LastSeenAt != nil:
		return "offline, last seen " + f.LastSeenAt.Local().Format("2006-01-02 15:04")
	}
	return "offline, never connected"
}

// reachText is a friend's reachability, as they last reported it.
func reachText(f api.Friend) string {
	switch f.Reach {
	case "", "unknown":
		return "-"
	case "public":
		if f.ReachPort == "closed" {
			return "public, firewalled"
		}
		return "public"
	case "mapped":
		return "port mapped"
	case "nat":
		if f.ReachPort == "open" {
			return "NAT, port open"
		}
		return "NAT"
	case "symmetric":
		return "symmetric NAT"
	case "cgnat":
		return "CGNAT"
	}
	return f.Reach
}

func cmdFriends(g globals, args []string, out io.Writer) error {
	if len(args) == 0 {
		args = []string{"list"}
	}
	need := func(n int, usage string) error {
		if len(args) != n+1 {
			return errors.New("usage: relvia friends " + usage)
		}
		return nil
	}
	switch args[0] {
	case "list":
		var list []api.Friend
		if err := call(g, "friends.list", nil, &list); err != nil {
			return err
		}
		if len(list) == 0 {
			fmt.Fprintln(out, "No friends yet. Add one with: relvia friends add CODE")
			fmt.Fprintln(out, "Your own code is shown by: relvia id")
		} else {
			names := namesOf(list)
			tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
			fmt.Fprintln(tw, "FINGERPRINT\tNAME\tSTATUS\tREACH\tSHARED\tVERSION\tADDRESS")
			var notes []string
			for _, f := range list {
				addr := f.Address
				if addr == "" && f.LastError != "" && f.State != api.FriendOnline && !f.RequestSent {
					addr = "(" + f.LastError + ")"
				}
				status := friendStateText(f)
				if f.RequestSent && f.RequestVia != "" {
					status += ", sent through " + nameOr(names, f.RequestVia, "a friend")
				}
				switch f.Via {
				case "lan":
					status += ", found on LAN"
				case "introduced":
					if by := names[f.IntroducedBy]; by != "" {
						status += ", introduced by " + by
					} else {
						status += ", introduced"
					}
				case "relayed":
					if by := names[f.RelayedBy]; by != "" {
						status += ", relayed by " + by
					} else {
						status += ", relayed"
					}
				}
				fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", f.Fingerprint, displayName(f), status,
					reachText(f), sharedText(f), f.Version, addr)
				if f.Unreachable != "" {
					notes = append(notes, displayName(f)+": "+f.Unreachable)
				}
			}
			if err := tw.Flush(); err != nil {
				return err
			}
			for _, n := range notes {
				fmt.Fprintf(out, "\n%s\n", wrap(n, 78))
			}
		}
		var reqs []api.FriendRequest
		if err := call(g, "friends.requests", nil, &reqs); err != nil {
			return err
		}
		if len(reqs) > 0 {
			fmt.Fprintf(out, "\n%d pending friend request(s); see: relvia friends requests\n", len(reqs))
		}
		return nil

	case "add":
		fs := flag.NewFlagSet("friends add", flag.ContinueOnError)
		nick := fs.String("nickname", "", "your own name for this friend")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if fs.NArg() == 0 {
			return errors.New("usage: relvia friends add [--nickname NAME] CODE")
		}
		var f api.Friend
		code := strings.Join(fs.Args(), " ")
		if err := call(g, "friends.add", api.FriendCodeParams{Code: code, Nickname: *nick}, &f); err != nil {
			return err
		}
		fmt.Fprintf(out, "Added %s, fingerprint %s.\n", displayName(f), f.Fingerprint)
		fmt.Fprintln(out, "If you want to be sure the code really came from them, compare the fingerprint")
		fmt.Fprintln(out, "with them (in Relvia: Friends > My Friend Code, or relvia id).")
		return nil

	case "remove":
		if err := need(1, "remove ID"); err != nil {
			return err
		}
		if err := call(g, "friends.remove", api.FriendIDParams{ID: args[1]}, nil); err != nil {
			return err
		}
		fmt.Fprintln(out, "Removed; their connection was closed.")
		return nil

	case "rename":
		if len(args) < 2 {
			return errors.New("usage: relvia friends rename ID [NICKNAME]  (no nickname clears it)")
		}
		var f api.Friend
		if err := call(g, "friends.rename", api.FriendRenameParams{ID: args[1], Nickname: strings.Join(args[2:], " ")}, &f); err != nil {
			return err
		}
		fmt.Fprintf(out, "Now shown as %s.\n", displayName(f))
		return nil

	case "limit":
		fs := flag.NewFlagSet("friends limit", flag.ContinueOnError)
		up := fs.String("up", "", "upload limit to them per second (e.g. 1M; 0 for none)")
		down := fs.String("down", "", "download limit from them per second (0 for none)")
		if len(args) < 2 {
			return errors.New("usage: relvia friends limit ID [--up RATE] [--down RATE]")
		}
		if err := fs.Parse(args[2:]); err != nil {
			return err
		}
		p := api.FriendLimitsParams{ID: args[1]}
		for _, l := range []struct {
			flag string
			dst  **int64
		}{{*up, &p.UploadLimit}, {*down, &p.DownloadLimit}} {
			if l.flag != "" {
				v, err := parseRate(l.flag)
				if err != nil {
					return err
				}
				*l.dst = &v
			}
		}
		var f api.Friend
		if err := call(g, "friends.setLimits", p, &f); err != nil {
			return err
		}
		fmt.Fprintf(out, "%s: upload limit %s, download limit %s.\n", displayName(f), limitText(f.UploadLimit),
			limitText(f.DownloadLimit))
		return nil

	case "block":
		if err := need(1, "block ID"); err != nil {
			return err
		}
		if err := call(g, "friends.block", api.FriendIDParams{ID: args[1]}, nil); err != nil {
			return err
		}
		fmt.Fprintln(out, "Blocked; their friend requests will be ignored.")
		return nil

	case "unblock":
		if err := need(1, "unblock ID"); err != nil {
			return err
		}
		return call(g, "friends.unblock", api.FriendIDParams{ID: args[1]}, nil)

	case "blocked":
		var list []api.BlockedPeer
		if err := call(g, "friends.blocked", nil, &list); err != nil {
			return err
		}
		if len(list) == 0 {
			fmt.Fprintln(out, "Nobody is blocked.")
			return nil
		}
		tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "FINGERPRINT\tNAME\tBLOCKED")
		for _, b := range list {
			fmt.Fprintf(tw, "%s\t%s\t%s\n", b.Fingerprint, b.Name, b.BlockedAt.Local().Format("2006-01-02 15:04"))
		}
		return tw.Flush()

	case "requests":
		var reqs []api.FriendRequest
		if err := call(g, "friends.requests", nil, &reqs); err != nil {
			return err
		}
		if len(reqs) == 0 {
			fmt.Fprintln(out, "No pending friend requests.")
			return nil
		}
		var names map[string]string
		if slices.ContainsFunc(reqs, func(r api.FriendRequest) bool { return r.Via != "" }) {
			var err error
			if names, err = friendNames(g); err != nil {
				return err
			}
		}
		tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "FINGERPRINT\tNAME\tFROM\tRECEIVED")
		for _, r := range reqs {
			if r.FirstReceivedAt.IsZero() { // an older daemon
				r.FirstReceivedAt = r.ReceivedAt
			}
			from := r.Address
			if r.Via != "" {
				from = "via " + nameOr(names, r.Via, "a friend")
				if r.Introduced {
					from = "introduced by " + nameOr(names, r.Via, "a friend")
				}
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", r.Fingerprint, r.Name, from, r.FirstReceivedAt.Local().Format(time.DateTime))
		}
		if err := tw.Flush(); err != nil {
			return err
		}
		for _, r := range reqs {
			if r.Message != "" {
				fmt.Fprintf(out, "\n%s writes: %s\n", r.Name, r.Message)
			}
			if r.Note != "" {
				fmt.Fprintf(out, "\n%s writes about %s: %s\n", nameOr(names, r.Via, "A friend"), r.Name, r.Note)
			}
		}
		fmt.Fprintln(out, "\nAccept with: relvia friends accept ID   (reject, or block, likewise)")
		return nil

	case "accept":
		if err := need(1, "accept ID"); err != nil {
			return err
		}
		var f api.Friend
		if err := call(g, "friends.acceptRequest", api.FriendIDParams{ID: args[1]}, &f); err != nil {
			return err
		}
		fmt.Fprintf(out, "%s is now your friend.\n", displayName(f))
		return nil

	case "reject":
		if len(args) == 2 && args[1] == "--all" {
			var r api.RejectAllResult
			if err := callNeeding(g, "friends.rejectAll", "friends.rejectAll", nil, &r); err != nil {
				return err
			}
			fmt.Fprintf(out, "Rejected %d friend request(s).\n", r.Rejected)
			return nil
		}
		if err := need(1, "reject ID|--all"); err != nil {
			return err
		}
		return call(g, "friends.rejectRequest", api.FriendIDParams{ID: args[1]}, nil)

	case "introduce":
		return friendsIntroduce(g, args[1:], out)

	case "suggestions":
		return friendsSuggestions(g, args[1:], out)

	case "settings":
		fs := flag.NewFlagSet("friends settings", flag.ContinueOnError)
		requests := fs.String("requests", "", "on or off: let people who added you ask to be added back")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		var s api.FriendSettings
		if err := call(g, "friends.getSettings", nil, &s); err != nil {
			return err
		}
		if *requests != "" {
			switch *requests {
			case "on":
				s.AcceptRequests = true
			case "off":
				s.AcceptRequests = false
			default:
				return errors.New("--requests must be on or off")
			}
			if err := call(g, "friends.setSettings", s, &s); err != nil {
				return err
			}
		}
		state := "off"
		if s.AcceptRequests {
			state = "on"
		}
		fmt.Fprintf(out, "Friend requests: %s\n", state)
		return nil
	}
	return fmt.Errorf("unknown friends command %q (see relvia help)", args[0])
}

// friendsIntroduce suggests friends to another friend.
func friendsIntroduce(g globals, args []string, out io.Writer) error {
	usage := errors.New("usage: relvia friends introduce ID --to ID,...|all [--note TEXT]")
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return usage
	}
	fs := flag.NewFlagSet("friends introduce", flag.ContinueOnError)
	to := fs.String("to", "", "the friends to introduce them to: IDs separated by commas, or all")
	note := fs.String("note", "", "a note for everyone involved")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if *to == "" || fs.NArg() != 0 {
		return usage
	}
	p := api.IntroduceParams{ID: args[0], Note: *note}
	if *to != "all" {
		p.To = strings.Split(*to, ",")
	} else {
		var list []api.Friend
		if err := call(g, "friends.list", nil, &list); err != nil {
			return err
		}
		self, err := matchFriend(list, args[0])
		if err != nil {
			return err
		}
		p.ID = self.ID
		for _, f := range list {
			// Only people who have added us too can be introduced.
			if f.ID != self.ID && f.LastSeenAt != nil {
				p.To = append(p.To, f.ID)
			}
		}
	}
	var r api.IntroduceResult
	if err := callNeeding(g, "friends.introduce", "friends.introduce", p, &r); err != nil {
		return err
	}
	if r.State == api.IntroductionQueued {
		fmt.Fprintln(out, "They're offline, and get the introduction when they next connect.")
	} else {
		fmt.Fprintln(out, "Sent. They can now choose whom to send a friend request.")
	}
	return nil
}

// matchFriend finds a friend by ID, fingerprint or the start of one.
func matchFriend(list []api.Friend, s string) (api.Friend, error) {
	plain := func(s string) string { return strings.ToLower(strings.ReplaceAll(s, "-", "")) }
	var found []api.Friend
	for _, f := range list {
		if len(plain(s)) >= 4 && (strings.HasPrefix(plain(f.ID), plain(s)) || strings.HasPrefix(plain(f.Fingerprint), plain(s))) {
			found = append(found, f)
		}
	}
	if len(found) != 1 {
		return api.Friend{}, fmt.Errorf("%d friends match %q; give their ID or fingerprint", len(found), s)
	}
	return found[0], nil
}

// friendsSuggestions lists or answers the people friends suggested.
func friendsSuggestions(g globals, args []string, out io.Writer) error {
	const need = "friends.introduce"
	var list []api.Suggestion
	if err := callNeeding(g, need, "friends.suggestions", nil, &list); err != nil {
		return err
	}
	if len(args) == 0 {
		if len(list) == 0 {
			fmt.Fprintln(out, "Nobody has been suggested to you.")
			return nil
		}
		names, err := friendNames(g)
		if err != nil {
			return err
		}
		tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "FINGERPRINT\tNAME\tSUGGESTED BY\tRECEIVED")
		var notes []string
		for _, s := range list {
			var by []string
			for _, from := range s.From {
				name := nameOr(names, from.By, "a friend")
				by = append(by, name)
				if n := name + " writes: " + from.Note; from.Note != "" && !slices.Contains(notes, n) {
					notes = append(notes, n)
				}
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", s.Fingerprint, s.Name, strings.Join(by, ", "),
				s.From[0].ReceivedAt.Local().Format(time.DateTime))
		}
		if err := tw.Flush(); err != nil {
			return err
		}
		for _, n := range notes {
			fmt.Fprintf(out, "\n%s\n", n)
		}
		fmt.Fprintln(out, "\nSend them a friend request with: relvia friends suggestions accept ID...|all   (or dismiss)")
		return nil
	}
	usage := errors.New("usage: relvia friends suggestions [accept [--message TEXT] ID...|all | dismiss ID...|all]")
	if args[0] != "accept" && args[0] != "dismiss" {
		return usage
	}
	fs := flag.NewFlagSet("friends suggestions", flag.ContinueOnError)
	message := ""
	if args[0] == "accept" {
		fs.StringVar(&message, "message", "", "a message to go with your friend requests")
	}
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	ids := fs.Args()
	if len(ids) == 0 {
		return usage
	}
	if len(ids) == 1 && ids[0] == "all" {
		ids = nil
		for _, s := range list {
			ids = append(ids, s.ID)
		}
	}
	if args[0] == "dismiss" {
		return callNeeding(g, need, "friends.dismissSuggestions", api.DismissSuggestionsParams{IDs: ids}, nil)
	}
	var r api.AcceptSuggestionsResult
	if err := callNeeding(g, need, "friends.acceptSuggestions", api.AcceptSuggestionsParams{IDs: ids, Message: message}, &r); err != nil {
		return err
	}
	if r.Added == 1 {
		fmt.Fprintln(out, "Added 1 person. Your friend request is passed on to them.")
	} else {
		fmt.Fprintf(out, "Added %d people. Your friend requests are passed on to them.\n", r.Added)
	}
	return nil
}

// sharedText summarizes what a friend shares with us.
func sharedText(f api.Friend) string {
	switch {
	case f.ListState == "syncing" && f.SharedFiles == 0:
		return "receiving list…"
	case f.ListState == "none":
		return "-"
	}
	s := plural(f.SharedFiles, "file", "files") + ", " + formatBytes(f.SharedBytes)
	if f.ListState == "error" {
		s += " (update failed)"
	}
	return s
}
