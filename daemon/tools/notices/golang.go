// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

// goPackage is the part of `go list -json` output used here.
type goPackage struct {
	ImportPath string
	Dir        string
	Standard   bool
	Module     *goModule
}

type goModule struct {
	Path    string
	Version string
	Dir     string
	Main    bool
	Replace *goModule
}

// module is one linked module and the license files that apply to it.
type module struct {
	path, version, dir string
	files              []string // absolute paths, in order
}

type goOptions struct {
	GOOS, GOARCH, Tags string
	Packages           []string
}

// writeGo writes the notices of Go and of every module linked into the
// packages.
func writeGo(w io.Writer, o goOptions) error {
	args := []string{"list", "-deps", "-json"}
	if o.Tags != "" {
		args = append(args, "-tags", o.Tags)
	}
	env := append(os.Environ(), "CGO_ENABLED=0")
	if o.GOOS != "" {
		env = append(env, "GOOS="+o.GOOS)
	}
	if o.GOARCH != "" {
		env = append(env, "GOARCH="+o.GOARCH)
	}
	pkgs := o.Packages
	pkgList, err := goList(env, append(args, pkgs...)...)
	if err != nil {
		return err
	}
	goroot, err := goCmd("env", "GOROOT")
	if err != nil {
		return err
	}
	goversion, err := goCmd("env", "GOVERSION")
	if err != nil {
		return err
	}

	mods := map[string]*module{}
	seen := map[string]bool{}
	for _, p := range pkgList {
		if p.Standard || p.Module == nil || p.Module.Main {
			continue
		}
		m := p.Module
		if m.Replace != nil {
			m = m.Replace
		}
		key := m.Path + "@" + m.Version
		mod := mods[key]
		if mod == nil {
			if m.Dir == "" {
				return fmt.Errorf("%s: module not downloaded (run go mod download)", key)
			}
			mod = &module{path: m.Path, version: m.Version, dir: m.Dir}
			mods[key] = mod
		}
		// License files of the package's folder and every folder above it
		// up to the module's root: code copied from elsewhere often keeps
		// its own license beside it.
		for dir := p.Dir; ; dir = filepath.Dir(dir) {
			files, err := licenseFiles(dir)
			if err != nil {
				return err
			}
			for _, f := range files {
				if !seen[f] {
					seen[f] = true
					mod.files = append(mod.files, f)
				}
			}
			if rel, err := filepath.Rel(mod.dir, dir); err != nil || rel == "." || strings.HasPrefix(rel, "..") {
				break
			}
		}
	}

	var list []*module
	for _, m := range mods {
		if !hasRootLicense(m) {
			return fmt.Errorf("%s %s: no license file in %s", m.path, m.version, m.dir)
		}
		list = append(list, m)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].path < list[j].path })

	heading(w, "Third-party software in "+strings.Join(programNames(pkgs), " and "))
	fmt.Fprint(w, "These programs are built with Go and include the Go modules listed below.\n"+
		"Each one's license files follow its name.\n\n")
	fmt.Fprint(w, rule)
	fmt.Fprintf(w, "Go (%s): the standard library and runtime\nhttps://go.dev\n\n", goversion)
	for _, name := range []string{"LICENSE", "PATENTS"} {
		data, err := os.ReadFile(filepath.Join(goroot, name))
		if err != nil {
			if name == "PATENTS" && errors.Is(err, os.ErrNotExist) {
				continue
			}
			return err
		}
		fmt.Fprintf(w, "%s:\n\n", name)
		text(w, string(data))
		fmt.Fprintln(w)
	}
	for _, m := range list {
		fmt.Fprint(w, rule)
		fmt.Fprintf(w, "%s %s\n\n", m.path, m.version)
		for _, f := range m.files {
			data, err := os.ReadFile(f)
			if err != nil {
				return err
			}
			rel, _ := filepath.Rel(m.dir, f)
			fmt.Fprintf(w, "%s:\n\n", filepath.ToSlash(rel))
			text(w, string(data))
			fmt.Fprintln(w)
		}
	}
	return nil
}

// licenseNames are the starts of names of files that hold licenses,
// notices or the authors a license's copyright line refers to.
var licenseNames = []string{"LICENSE", "LICENCE", "COPYING", "NOTICE", "PATENTS", "COPYRIGHT", "AUTHORS", "UNLICENSE"}

// licenseFiles returns the license files directly in dir, sorted.
func licenseFiles(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range entries {
		if !e.Type().IsRegular() {
			continue
		}
		name := e.Name()
		switch strings.ToLower(filepath.Ext(name)) {
		case ".go", ".s", ".c", ".h":
			continue
		}
		upper := strings.ToUpper(name)
		for _, prefix := range licenseNames {
			if strings.HasPrefix(upper, prefix) {
				out = append(out, filepath.Join(dir, name))
				break
			}
		}
	}
	sort.Strings(out)
	return out, nil
}

// hasRootLicense reports whether one of m's files is a license (not just
// an AUTHORS or NOTICE file) in the module's root.
func hasRootLicense(m *module) bool {
	for _, f := range m.files {
		if filepath.Dir(f) != filepath.Clean(m.dir) {
			continue
		}
		upper := strings.ToUpper(filepath.Base(f))
		for _, prefix := range []string{"LICENSE", "LICENCE", "COPYING", "UNLICENSE"} {
			if strings.HasPrefix(upper, prefix) {
				return true
			}
		}
	}
	return false
}

// programNames turns package patterns into program names (./cmd/relviad
// → relviad).
func programNames(pkgs []string) []string {
	var out []string
	for _, p := range pkgs {
		out = append(out, filepath.Base(filepath.FromSlash(strings.TrimSuffix(p, "/..."))))
	}
	return out
}

func goList(env []string, args ...string) ([]goPackage, error) {
	cmd := exec.Command("go", args...)
	cmd.Env = env
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("go list: %v: %s", err, strings.TrimSpace(stderr.String()))
	}
	var pkgs []goPackage
	dec := json.NewDecoder(bytes.NewReader(out))
	for dec.More() {
		var p goPackage
		if err := dec.Decode(&p); err != nil {
			return nil, fmt.Errorf("go list output: %w", err)
		}
		pkgs = append(pkgs, p)
	}
	return pkgs, nil
}

func goCmd(args ...string) (string, error) {
	out, err := exec.Command("go", args...).Output()
	if err != nil {
		return "", fmt.Errorf("go %s: %w", strings.Join(args, " "), err)
	}
	return strings.TrimSpace(string(out)), nil
}
