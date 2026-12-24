// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
)

type qtOptions struct {
	SBOMDir  string
	TextsDir string
	Ignore   []string
	Paths    []string
}

// spdxDoc is the part of an SPDX 2.3 JSON document used here.
type spdxDoc struct {
	Packages  []spdxPackage `json:"packages"`
	Files     []spdxFile    `json:"files"`
	Relations []struct {
		Element string `json:"spdxElementId"`
		Type    string `json:"relationshipType"`
		Related string `json:"relatedSpdxElement"`
	} `json:"relationships"`
	Extracted []struct {
		ID   string `json:"licenseId"`
		Name string `json:"name"`
		Text string `json:"extractedText"`
	} `json:"hasExtractedLicensingInfos"`
}

type spdxPackage struct {
	ID        string `json:"SPDXID"`
	Name      string `json:"name"`
	Version   string `json:"versionInfo"`
	License   string `json:"licenseConcluded"`
	Copyright string `json:"copyrightText"`
	Comment   string `json:"comment"`
	Download  string `json:"downloadLocation"`
}

type spdxFile struct {
	ID   string `json:"SPDXID"`
	Name string `json:"fileName"`
}

// qtLicense marks Qt's own modules: they are offered under the commercial
// license or the (L)GPL.
const qtLicense = "LicenseRef-Qt-Commercial"

// qtSBOM is the loaded SBOM documents of one Qt installation.
type qtSBOM struct {
	packages  map[string]*spdxPackage
	dependsOn map[string][]string
	byFile    map[string][]string // fileKey → IDs of the packages containing it
	extracted map[string]string   // LicenseRef-… → text
	names     map[string]string   // LicenseRef-… → name
}

func loadQtSBOM(dir string) (*qtSBOM, error) {
	paths, err := filepath.Glob(filepath.Join(dir, "*.spdx.json"))
	if err != nil {
		return nil, err
	}
	if len(paths) == 0 {
		return nil, fmt.Errorf("no *.spdx.json in %s (Qt 6.8 or later installs them in <prefix>/sbom)", dir)
	}
	s := &qtSBOM{packages: map[string]*spdxPackage{}, dependsOn: map[string][]string{},
		byFile: map[string][]string{}, extracted: map[string]string{}, names: map[string]string{}}
	for _, p := range paths {
		data, err := os.ReadFile(p)
		if err != nil {
			return nil, err
		}
		var doc spdxDoc
		if err := json.Unmarshal(data, &doc); err != nil {
			return nil, fmt.Errorf("%s: %w", p, err)
		}
		files := map[string]string{}
		for _, f := range doc.Files {
			files[f.ID] = f.Name
		}
		for i := range doc.Packages {
			pkg := &doc.Packages[i]
			s.packages[pkg.ID] = pkg
		}
		for _, r := range doc.Relations {
			// Elements of another module's document are written
			// DocumentRef-<doc>:SPDXRef-…; the IDs are unique across Qt's
			// documents, so the prefix can go.
			a, b := localID(r.Element), localID(r.Related)
			switch r.Type {
			case "DEPENDS_ON":
				s.dependsOn[a] = append(s.dependsOn[a], b)
			case "CONTAINS":
				if name, ok := files[b]; ok {
					k := fileKey(name)
					s.byFile[k] = append(s.byFile[k], a)
				}
			}
		}
		for _, e := range doc.Extracted {
			s.extracted[e.ID] = e.Text
			s.names[e.ID] = e.Name
		}
	}
	return s, nil
}

func localID(id string) string {
	if i := strings.LastIndexByte(id, ':'); i >= 0 {
		return id[i+1:]
	}
	return id
}

// fileKey identifies a library or plugin by name, whatever folder it was
// deployed to and however much of its version its name keeps
// (libQt6Core.so.6.8.3 is shipped as libQt6Core.so.6).
func fileKey(name string) string {
	name = strings.ToLower(filepath.ToSlash(name))
	base := path.Base(name)
	if strings.Contains("/"+name, "/"+base+".framework/") {
		// macOS: QtCore.framework/Versions/A/QtCore
		return base + ".framework"
	}
	if i := strings.Index(base, ".so"); i >= 0 && (len(base) == i+3 || base[i+3] == '.') {
		return base[:i+3]
	}
	return base
}

// isBinary reports whether name is a library or plugin to account for.
func isBinary(name string) bool {
	k := fileKey(name)
	for _, ext := range []string{".dll", ".so", ".dylib", ".framework"} {
		if strings.HasSuffix(k, ext) {
			return true
		}
	}
	return false
}

// component is a third-party part of Qt, with the shipped files it is in.
type component struct {
	name, version, license, copyright, download string
	in                                          map[string]bool
}

func writeQt(w io.Writer, o qtOptions) error {
	sbom, err := loadQtSBOM(o.SBOMDir)
	if err != nil {
		return err
	}
	var shipped []string
	for _, p := range o.Paths {
		err := filepath.WalkDir(p, func(f string, d fs.DirEntry, err error) error {
			// Frameworks have symlinks to the library in them as well.
			if err != nil || d.IsDir() || d.Type()&fs.ModeSymlink != 0 && strings.Contains(f, ".framework") ||
				!isBinary(f) {
				return err
			}
			for _, g := range o.Ignore {
				if ok, _ := path.Match(strings.ToLower(g), strings.ToLower(d.Name())); ok {
					return nil
				}
			}
			name := d.Name()
			if fileKey(f) == strings.ToLower(name)+".framework" {
				name += ".framework"
			}
			shipped = append(shipped, name)
			return nil
		})
		if err != nil {
			return err
		}
	}
	sort.Strings(shipped)
	if len(shipped) == 0 {
		return errors.New("no Qt libraries or plugins found")
	}

	// The packages of the shipped files. What another shipped file's
	// package depends on is listed under that file, not under every file
	// that depends on it.
	shippedPkg := map[string]bool{}
	for _, file := range shipped {
		for _, id := range sbom.byFile[fileKey(file)] {
			shippedPkg[id] = true
		}
	}

	licenses := newLicenseSet(o.TextsDir, sbom)
	var modules []string // the shipped Qt files
	qtVersion := ""
	comps := map[string]*component{}
	var unknown []string
	for _, file := range shipped {
		roots := sbom.byFile[fileKey(file)]
		if len(roots) == 0 {
			unknown = append(unknown, file)
			continue
		}
		modules = append(modules, file)
		seen := map[string]bool{}
		stack := append([]string(nil), roots...)
		for len(stack) > 0 {
			id := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			if seen[id] {
				continue
			}
			seen[id] = true
			if shippedPkg[id] && !slices.Contains(roots, id) {
				continue
			}
			stack = append(stack, sbom.dependsOn[id]...)
			pkg := sbom.packages[id]
			// Libraries of the system Qt was built against (glibc, ICU,
			// X11, …) are not part of Qt: if they're shipped at all, their
			// licenses are packaged with them.
			if pkg == nil || strings.Contains(id, "-system-3rdparty-") {
				continue
			}
			if strings.Contains(pkg.License, qtLicense) {
				if qtVersion == "" && pkg.Version != "" && pkg.Version != "unknown" {
					qtVersion = pkg.Version
				}
				if _, err := licenses.use(pkg.License); err != nil {
					return fmt.Errorf("module %s of Qt: %w", pkg.Name, err)
				}
				continue
			}
			if pkg.License == "" || pkg.License == "NOASSERTION" {
				return fmt.Errorf("%s (needed by %s): the SBOM gives no license", pkg.Name, file)
			}
			chosen, err := licenses.use(pkg.License)
			if err != nil {
				return fmt.Errorf("%s (in %s): %w", pkg.Name, file, err)
			}
			c := &component{name: displayName(pkg), version: pkg.Version, license: chosen,
				copyright: pkg.Copyright, download: pkg.Download}
			key := strings.Join([]string{c.name, c.version, c.license, c.copyright}, "\x00")
			if prev := comps[key]; prev != nil {
				c = prev
			} else {
				c.in = map[string]bool{}
				comps[key] = c
			}
			c.in[file] = true
		}
	}
	if len(unknown) > 0 {
		return fmt.Errorf("not in Qt's SBOM: %s (pass -ignore for files licensed some other way)",
			strings.Join(unknown, ", "))
	}

	var list []*component
	for _, c := range comps {
		list = append(list, c)
	}
	sort.Slice(list, func(i, j int) bool {
		a, b := strings.ToLower(list[i].name), strings.ToLower(list[j].name)
		if a != b {
			return a < b
		}
		return list[i].version < list[j].version
	})

	heading(w, "Qt "+qtVersion)
	fmt.Fprintf(w, "The Relvia app uses the Qt toolkit (https://www.qt.io), copyright (C) The Qt\n"+
		"Company Ltd. and other contributors, under the GNU Lesser General Public License\n"+
		"version 3 (LGPL-3.0-only). Its text, followed by that of the GNU General Public\n"+
		"License version 3 it adds to, is at the end of this file. Qt's source code is at\n"+
		"%s\n\n"+
		"These Qt files are included; you may replace them with your own build of the\n"+
		"same Qt version:\n\n", qtSourceURL(qtVersion))
	for _, m := range modules {
		fmt.Fprintf(w, "    %s\n", m)
	}
	fmt.Fprintln(w)
	fmt.Fprint(w, "Qt contains the following third-party software. Each part's license text is at\n"+
		"the end of this file.\n\n")
	for _, c := range list {
		fmt.Fprint(w, rule)
		title := c.name
		if c.version != "" && c.version != "unknown" {
			title += " " + c.version
		}
		fmt.Fprintf(w, "%s\n", title)
		var in []string
		for f := range c.in {
			in = append(in, f)
		}
		sort.Strings(in)
		fmt.Fprintf(w, "In: %s\nLicense: %s\n", strings.Join(in, ", "), c.license)
		if c.download != "" && c.download != "NOASSERTION" {
			fmt.Fprintf(w, "Source: %s\n", c.download)
		}
		if c.copyright != "" && c.copyright != "NOASSERTION" {
			fmt.Fprintln(w)
			text(w, c.copyright)
		}
		fmt.Fprintln(w)
	}
	fmt.Fprint(w, rule+"\n")
	heading(w, "License texts")
	return licenses.write(w)
}

var commentName = regexp.MustCompile(`(?m)^\s*Name: (.+)$`)

// displayName is a component's name from its qt_attribution.json (kept in
// the package comment), or else the package's CMake-ish name.
func displayName(p *spdxPackage) string {
	if m := commentName.FindStringSubmatch(p.Comment); m != nil {
		return strings.TrimSpace(m[1])
	}
	return p.Name
}

func qtSourceURL(version string) string {
	parts := strings.Split(version, ".")
	if len(parts) < 2 {
		return "https://download.qt.io/archive/qt/"
	}
	return fmt.Sprintf("https://download.qt.io/archive/qt/%s.%s/%s/", parts[0], parts[1], version)
}

// licenseSet collects the licenses used, choosing one alternative of each
// OR, and writes their texts.
type licenseSet struct {
	dir  string
	sbom *qtSBOM
	used map[string]bool
}

func newLicenseSet(dir string, sbom *qtSBOM) *licenseSet {
	return &licenseSet{dir: dir, sbom: sbom, used: map[string]bool{}}
}

// has reports whether the text of a license or exception is available.
func (l *licenseSet) has(id string) bool {
	if _, ok := l.sbom.extracted[id]; ok {
		return id != qtLicense
	}
	if l.dir == "" {
		return false
	}
	_, err := os.Stat(filepath.Join(l.dir, id+".txt"))
	return err == nil
}

// use records the licenses of expr and returns the expression chosen: of
// each OR, the first alternative whose texts are all available, never Qt's
// commercial license.
func (l *licenseSet) use(expr string) (string, error) {
	e, err := parseSPDX(expr)
	if err != nil {
		return "", fmt.Errorf("license %q: %w", expr, err)
	}
	chosen := e.choose(l.has)
	if chosen == nil {
		return "", fmt.Errorf("no text for license %q: add <SPDX-ID>.txt to the texts directory", expr)
	}
	for _, id := range chosen.ids() {
		l.used[id] = true
	}
	return chosen.String(), nil
}

func (l *licenseSet) write(w io.Writer) error {
	var ids []string
	for id := range l.used {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		body, ok := l.sbom.extracted[id]
		title := id
		if ok {
			if n := l.sbom.names[id]; n != "" && n != id {
				title += " (" + n + ")"
			}
		} else {
			data, err := os.ReadFile(filepath.Join(l.dir, id+".txt"))
			if err != nil {
				return err
			}
			body = string(data)
		}
		fmt.Fprint(w, rule)
		fmt.Fprintf(w, "%s\n\n", title)
		text(w, body)
		fmt.Fprintln(w)
	}
	return nil
}

// spdxExpr is a parsed SPDX license expression.
type spdxExpr struct {
	op       string // "", "AND", "OR" or "WITH"
	id       string // a license or exception, when op is ""
	operands []*spdxExpr
}

// parseSPDX parses an SPDX license expression: identifiers joined by
// WITH, AND and OR (binding in that order), with parentheses.
func parseSPDX(s string) (*spdxExpr, error) {
	s = strings.NewReplacer("(", " ( ", ")", " ) ").Replace(s)
	p := &spdxParser{toks: strings.Fields(s)}
	e, err := p.or()
	if err != nil {
		return nil, err
	}
	if p.i != len(p.toks) {
		return nil, fmt.Errorf("unexpected %q", p.toks[p.i])
	}
	return e, nil
}

type spdxParser struct {
	toks []string
	i    int
}

func (p *spdxParser) peek() string {
	if p.i < len(p.toks) {
		return p.toks[p.i]
	}
	return ""
}

func (p *spdxParser) binary(op string, next func() (*spdxExpr, error)) (*spdxExpr, error) {
	e, err := next()
	if err != nil {
		return nil, err
	}
	if !strings.EqualFold(p.peek(), op) {
		return e, nil
	}
	out := &spdxExpr{op: op, operands: []*spdxExpr{e}}
	for strings.EqualFold(p.peek(), op) {
		p.i++
		e, err := next()
		if err != nil {
			return nil, err
		}
		out.operands = append(out.operands, e)
	}
	return out, nil
}

func (p *spdxParser) or() (*spdxExpr, error)  { return p.binary("OR", p.and) }
func (p *spdxParser) and() (*spdxExpr, error) { return p.binary("AND", p.with) }

func (p *spdxParser) with() (*spdxExpr, error) {
	e, err := p.primary()
	if err != nil {
		return nil, err
	}
	if !strings.EqualFold(p.peek(), "WITH") {
		return e, nil
	}
	p.i++
	exc, err := p.primary()
	if err != nil {
		return nil, err
	}
	if exc.op != "" {
		return nil, errors.New("WITH needs an exception identifier")
	}
	return &spdxExpr{op: "WITH", operands: []*spdxExpr{e, exc}}, nil
}

func (p *spdxParser) primary() (*spdxExpr, error) {
	t := p.peek()
	switch {
	case t == "":
		return nil, errors.New("unexpected end")
	case t == "(":
		p.i++
		e, err := p.or()
		if err != nil {
			return nil, err
		}
		if p.peek() != ")" {
			return nil, errors.New("missing )")
		}
		p.i++
		return e, nil
	case t == ")" || strings.EqualFold(t, "AND") || strings.EqualFold(t, "OR") || strings.EqualFold(t, "WITH"):
		return nil, fmt.Errorf("unexpected %q", t)
	}
	p.i++
	// "GPL-2.0+" means "GPL-2.0-or-later"; Qt doesn't use it, but keep the
	// identifier as written so its text file is named the same.
	return &spdxExpr{id: t}, nil
}

// choose returns the expression with every OR reduced to its first
// alternative whose identifiers all satisfy has, or nil if there is none.
func (e *spdxExpr) choose(has func(string) bool) *spdxExpr {
	switch e.op {
	case "":
		if has(e.id) {
			return e
		}
		return nil
	case "OR":
		for _, o := range e.operands {
			if c := o.choose(has); c != nil {
				return c
			}
		}
		return nil
	default: // AND, WITH: all of them
		out := &spdxExpr{op: e.op}
		for _, o := range e.operands {
			c := o.choose(has)
			if c == nil {
				return nil
			}
			out.operands = append(out.operands, c)
		}
		return out
	}
}

// ids lists the identifiers in the expression.
func (e *spdxExpr) ids() []string {
	if e.op == "" {
		return []string{e.id}
	}
	var out []string
	for _, o := range e.operands {
		out = append(out, o.ids()...)
	}
	return out
}

func (e *spdxExpr) String() string {
	if e.op == "" {
		return e.id
	}
	var parts []string
	for _, o := range e.operands {
		s := o.String()
		if o.op != "" && o.op != "WITH" && o.op != e.op {
			s = "(" + s + ")"
		}
		parts = append(parts, s)
	}
	return strings.Join(parts, " "+e.op+" ")
}
