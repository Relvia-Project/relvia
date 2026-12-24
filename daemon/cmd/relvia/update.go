// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"errors"
	"fmt"
	"io"
	"text/tabwriter"
	"time"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/api"
)

// checkNowTimeout is the least time relvia update check waits: the daemon
// may take up to 20 s to give up on the manifest.
const checkNowTimeout = 30 * time.Second

func cmdUpdate(g globals, args []string, out io.Writer) error {
	var st api.UpdateStatus
	switch {
	case len(args) == 0 || (len(args) == 1 && args[0] == "status"):
		if err := callNeeding(g, "update", "update.status", nil, &st); err != nil {
			return err
		}
	case len(args) == 1 && args[0] == "check":
		g.timeout = max(g.timeout, checkNowTimeout)
		if err := callNeeding(g, "update", "update.checkNow", nil, &st); err != nil {
			return err
		}
	case len(args) == 1 && (args[0] == "on" || args[0] == "off"):
		on := args[0] == "on"
		if err := callNeeding(g, "update", "update.setSettings", api.UpdateSettings{Check: &on}, &st); err != nil {
			return err
		}
	default:
		return errors.New("usage: relvia update [status|check|on|off]")
	}
	return printUpdate(out, st)
}

func printUpdate(out io.Writer, st api.UpdateStatus) error {
	tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	check := "off (turn on with relvia update on)"
	if st.Check {
		check = "on, once a day"
		if st.NextCheck != nil {
			check += fmt.Sprintf(" (next around %s)", st.NextCheck.Local().Format("2006-01-02 15:04"))
		}
	}
	fmt.Fprintf(tw, "Update check:\t%s\n", check)
	fmt.Fprintf(tw, "Asks:\t%s\n", st.ManifestURL)
	fmt.Fprintf(tw, "This daemon:\t%s%s\n", st.Current, installedWith(st.Packaging))
	switch {
	case st.Latest == "":
		fmt.Fprintf(tw, "Latest release:\tnot known yet\n")
	default:
		latest := st.Latest
		if st.Released != "" {
			latest += ", released " + st.Released
		}
		if st.Security {
			latest += " (fixes a security problem)"
		}
		fmt.Fprintf(tw, "Latest release:\t%s\n", latest)
	}
	if st.CheckedAt != nil {
		fmt.Fprintf(tw, "Last checked:\t%s\n", st.CheckedAt.Local().Format("2006-01-02 15:04"))
	}
	if st.Error != "" {
		when := ""
		if st.ErrorAt != nil {
			when = " (" + st.ErrorAt.Local().Format("2006-01-02 15:04") + ")"
		}
		fmt.Fprintf(tw, "Couldn't check:\t%s%s\n", st.Error, when)
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	if st.Available {
		fmt.Fprintln(out)
		fmt.Fprintln(out, updateAdvice(st))
	}
	return nil
}

// updateAdvice says that a newer release exists, and how to get it.
func updateAdvice(st api.UpdateStatus) string {
	s := fmt.Sprintf("Relvia %s is available: %s", st.Latest, howToUpdate(st.Packaging))
	if st.URL != "" {
		s += "\n" + st.URL
	}
	return s
}

func installedWith(packaging string) string {
	switch packaging {
	case "windows":
		return " (Windows installer)"
	case "appimage":
		return " (AppImage)"
	case "dmg":
		return " (macOS app)"
	case "docker":
		return " (Docker image)"
	case "package":
		return " (.deb or .rpm package)"
	case "archive":
		return " (archive)"
	}
	return ""
}

func howToUpdate(packaging string) string {
	switch packaging {
	case "windows":
		return "download and run the new installer."
	case "appimage":
		return "download the new AppImage."
	case "dmg":
		return "download the new disk image and replace Relvia in Applications."
	case "docker":
		return "pull the new image (docker compose pull, then docker compose up -d)."
	case "package":
		return "download and install the new package."
	case "archive":
		return "download the new archive and replace relviad and relvia."
	}
	return "update and rebuild it."
}
