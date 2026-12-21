// SPDX-License-Identifier: GPL-3.0-or-later

// Command notices writes the third-party notices that Relvia's release
// packages carry (packaging/README.md, "Third-party licenses"):
//
//	notices go [-goos OS] [-goarch ARCH] [-tags TAGS] [-o FILE] PACKAGES...
//
// lists Go itself and every module linked into PACKAGES, as a release
// build (CGO_ENABLED=0) for OS and ARCH (default: this computer's) links
// them, each with its license files.
//
//	notices qt -sbom DIR [-texts DIR] [-ignore GLOBS] [-o FILE] FILES-OR-DIRS...
//
// lists the Qt libraries and plugins among the files, the third-party
// components inside them according to Qt's SBOM (the *.spdx.json files in
// DIR, which Qt 6.8 and later install in <prefix>/sbom), and the text of
// every license they use. Texts not in the SBOM come from the -texts
// directory, as <SPDX-ID>.txt. A library or plugin that the SBOM doesn't
// know is an error, unless its name matches one of the comma-separated
// -ignore patterns (files whose licenses are packaged some other way).
//
// Both fail rather than write incomplete notices.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
)

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "notices:", err)
		os.Exit(1)
	}
}

func run(args []string, stdout io.Writer) error {
	if len(args) == 0 {
		return errors.New("usage: notices go|qt [flags] FILES-OR-PACKAGES")
	}
	fs := flag.NewFlagSet("notices "+args[0], flag.ContinueOnError)
	out := fs.String("o", "", "write the notices to this file (default: standard output)")
	var write func(io.Writer) error
	switch args[0] {
	case "go":
		var o goOptions
		fs.StringVar(&o.GOOS, "goos", "", "target operating system")
		fs.StringVar(&o.GOARCH, "goarch", "", "target architecture")
		fs.StringVar(&o.Tags, "tags", "", "build tags of the release build")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if fs.NArg() == 0 {
			return errors.New("no packages given")
		}
		o.Packages = fs.Args()
		write = func(w io.Writer) error { return writeGo(w, o) }
	case "qt":
		sbom := fs.String("sbom", "", "Qt's SBOM directory (<prefix>/sbom)")
		texts := fs.String("texts", "", "directory of license texts, <SPDX-ID>.txt")
		ignore := fs.String("ignore", "", "comma-separated file name patterns to leave out")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if *sbom == "" || fs.NArg() == 0 {
			return errors.New("need -sbom and the files to describe")
		}
		var globs []string
		if *ignore != "" {
			globs = strings.Split(*ignore, ",")
		}
		write = func(w io.Writer) error {
			return writeQt(w, qtOptions{SBOMDir: *sbom, TextsDir: *texts, Ignore: globs, Paths: fs.Args()})
		}
	default:
		return fmt.Errorf("unknown mode %q (want go or qt)", args[0])
	}

	if *out == "" {
		return write(stdout)
	}
	var b strings.Builder
	if err := write(&b); err != nil {
		return err
	}
	return os.WriteFile(*out, []byte(b.String()), 0o644)
}

// rule separates the parts of a notices file.
const rule = "--------------------------------------------------------------------------------\n"

// heading writes a title underlined with '='.
func heading(w io.Writer, title string) {
	fmt.Fprintf(w, "%s\n%s\n\n", title, strings.Repeat("=", len(title)))
}

// text writes s, ending it with exactly one newline.
func text(w io.Writer, s string) {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	fmt.Fprint(w, strings.TrimRight(s, "\n \t")+"\n")
}
