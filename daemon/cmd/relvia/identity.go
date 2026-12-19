// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"golang.org/x/term"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/api"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/secretfile"
)

// passphraseEnv supplies the backup passphrase without a prompt (scripts).
const passphraseEnv = "RELVIA_PASSPHRASE"

// cmdIdentity backs up and restores the identity.
func cmdIdentity(g globals, args []string, out io.Writer) error {
	if len(args) == 0 {
		return errors.New("usage: relvia identity export|import FILE")
	}
	sub, args := args[0], args[1:]
	switch sub {
	case "export":
		fs := flag.NewFlagSet("identity export", flag.ContinueOnError)
		plain := fs.Bool("no-passphrase", false, "save the backup unencrypted")
		if err := fs.Parse(args); err != nil {
			return err
		}
		if fs.NArg() != 1 {
			return errors.New("usage: relvia identity export [--no-passphrase] FILE")
		}
		pass := ""
		if !*plain {
			var err error
			if pass, err = readPassphrase("Passphrase for the backup: ", true); err != nil {
				return err
			}
		}
		var exp api.IdentityExport
		if err := call(g, "identity.export", api.IdentityExportParams{Passphrase: pass}, &exp); err != nil {
			return err
		}
		if err := secretfile.Write(fs.Arg(0), []byte(exp.Data)); err != nil {
			return err
		}
		fmt.Fprintf(out, "Saved %s (%s, %s). Keep it private: whoever has it can act as you.\n",
			fs.Arg(0), exp.Fingerprint, plural(int64(exp.Friends), "friend", "friends"))
		if !exp.Encrypted {
			fmt.Fprintln(out, "It isn't protected by a passphrase.")
		}
		return nil
	case "import":
		fs := flag.NewFlagSet("identity import", flag.ContinueOnError)
		yes := fs.Bool("yes", false, "don't ask for confirmation")
		if err := fs.Parse(args); err != nil {
			return err
		}
		if fs.NArg() != 1 {
			return errors.New("usage: relvia identity import [--yes] FILE")
		}
		data, err := os.ReadFile(fs.Arg(0))
		if err != nil {
			return err
		}
		req := api.IdentityImportParams{Data: string(data), DryRun: true}
		var dry api.IdentityImport
		if err := call(g, "identity.import", req, &dry); err != nil {
			return err
		}
		if dry.NeedsPassphrase {
			if req.Passphrase, err = readPassphrase("Passphrase: ", false); err != nil {
				return err
			}
			if err := call(g, "identity.import", req, &dry); err != nil {
				return err
			}
		}
		var cur api.Identity
		if err := call(g, "identity.get", nil, &cur); err != nil {
			return err
		}
		fmt.Fprintf(out, "Backup of %s (%s), made %s: %s, %d blocked.\n", dry.Name, dry.Fingerprint,
			dry.CreatedAt.Local().Format("2006-01-02 15:04"), plural(int64(dry.Friends), "friend", "friends"), dry.Blocked)
		if dry.Same {
			fmt.Fprintf(out, "That's the identity this daemon has. Importing adds %s.\n",
				plural(int64(dry.NewFriends), "missing friend", "missing friends"))
		} else {
			fmt.Fprintf(out, "This replaces the daemon's identity %s (%s). Its key is kept in the data folder,\n"+
				"and its friends stay in the list. The daemon restarts.\n", cur.Name, cur.Fingerprint)
		}
		if !*yes && !confirm(out, "Import? [y/N] ") {
			return errors.New("not imported")
		}
		req.DryRun = false
		var res api.IdentityImport
		if err := call(g, "identity.import", req, &res); err != nil {
			return err
		}
		switch {
		case res.Restarting && !res.Same:
			fmt.Fprintf(out, "Imported. The daemon is restarting as %s.\n", res.Fingerprint)
		case res.Restarting:
			fmt.Fprintln(out, "Imported. The daemon is restarting.")
		default:
			fmt.Fprintln(out, "Nothing to import.")
		}
		return nil
	}
	return fmt.Errorf("unknown identity command %q", sub)
}

// readPassphrase reads a passphrase from $RELVIA_PASSPHRASE or the
// terminal (twice when choosing one).
func readPassphrase(prompt string, choose bool) (string, error) {
	if p, ok := os.LookupEnv(passphraseEnv); ok {
		return p, nil
	}
	fd := int(os.Stdin.Fd())
	if !term.IsTerminal(fd) {
		return "", fmt.Errorf("no terminal to ask for the passphrase: set %s, or use --no-passphrase", passphraseEnv)
	}
	read := func(p string) (string, error) {
		fmt.Fprint(os.Stderr, p)
		b, err := term.ReadPassword(fd)
		fmt.Fprintln(os.Stderr)
		return string(b), err
	}
	p, err := read(prompt)
	if err != nil {
		return "", err
	}
	if p == "" {
		return "", errors.New("empty passphrase (use --no-passphrase for none)")
	}
	if choose {
		again, err := read("Again: ")
		if err != nil {
			return "", err
		}
		if again != p {
			return "", errors.New("the passphrases don't match")
		}
	}
	return p, nil
}

func confirm(out io.Writer, prompt string) bool {
	fmt.Fprint(out, prompt)
	line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
	return strings.EqualFold(strings.TrimSpace(line), "y") || strings.EqualFold(strings.TrimSpace(line), "yes")
}
