// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseSPDX(t *testing.T) {
	has := func(id string) bool {
		switch id {
		case "MIT", "FTL", "BSD-3-Clause", "IJG", "LGPL-3.0-only", "Classpath-exception-2.0", "GPL-2.0-only":
			return true
		}
		return false
	}
	for _, tc := range []struct{ in, want string }{
		{"MIT", "MIT"},
		{"FTL OR GPL-2.0-only", "FTL"},
		{"LicenseRef-Qt-Commercial OR LGPL-3.0-only OR GPL-2.0-only OR GPL-3.0-only", "LGPL-3.0-only"},
		{"IJG AND BSD-3-Clause", "IJG AND BSD-3-Clause"},
		{"Apache-2.0 OR MIT", "MIT"},
		{"(Apache-2.0 OR FTL) AND MIT", "FTL AND MIT"},
		{"MIT AND (IJG OR FTL)", "MIT AND IJG"},
		{"GPL-2.0-only WITH Classpath-exception-2.0 OR Apache-2.0", "GPL-2.0-only WITH Classpath-exception-2.0"},
		{"mit or ftl", ""}, // identifiers are case-sensitive here, operators aren't
		{"Apache-2.0", ""},
		{"MIT AND Apache-2.0", ""},
	} {
		e, err := parseSPDX(tc.in)
		if err != nil {
			t.Fatalf("parseSPDX(%q): %v", tc.in, err)
		}
		got := ""
		if c := e.choose(has); c != nil {
			got = c.String()
		}
		if got != tc.want {
			t.Errorf("choose(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
	for _, bad := range []string{"", "MIT AND", "(MIT", "MIT)", "OR MIT", "MIT WITH (FTL OR IJG)"} {
		if _, err := parseSPDX(bad); err == nil {
			t.Errorf("parseSPDX(%q) succeeded", bad)
		}
	}
}

func TestFileKey(t *testing.T) {
	for in, want := range map[string]string{
		"./lib/libQt6Core.so.6.8.3":      "libqt6core.so",
		"libQt6Core.so.6":                "libqt6core.so",
		"./plugins/platforms/libqxcb.so": "libqxcb.so",
		"./bin/Qt6Core.dll":              "qt6core.dll",
		"libsomething.sock":              "libsomething.sock",
	} {
		if got := fileKey(in); got != want {
			t.Errorf("fileKey(%q) = %q, want %q", in, got, want)
		}
	}
}

// qtFixture writes a small Qt SBOM, license texts and a deployed folder.
func qtFixture(t *testing.T, extraShipped ...string) (opts qtOptions) {
	t.Helper()
	dir := t.TempDir()
	const qt = "LicenseRef-Qt-Commercial OR LGPL-3.0-only OR GPL-3.0-only"
	pkg := func(id, name, license, comment string) map[string]any {
		return map[string]any{"SPDXID": id, "name": name, "versionInfo": "6.8.3", "licenseConcluded": license,
			"copyrightText": "Copyright " + name, "comment": comment, "downloadLocation": "NOASSERTION"}
	}
	rel := func(a, typ, b string) map[string]any {
		return map[string]any{"spdxElementId": a, "relationshipType": typ, "relatedSpdxElement": b}
	}
	docs := map[string]map[string]any{
		"qtbase-6.8.3.spdx.json": {
			"packages": []any{
				pkg("SPDXRef-Core", "Core", qt, ""),
				pkg("SPDXRef-Gui", "Gui", qt, ""),
				pkg("SPDXRef-Internal", "PlatformModuleInternal", qt, ""),
				pkg("SPDXRef-Core-Attribution-dc", "Core_Attribution_dc", "BSD-3-Clause",
					"\n    Id: dc\n    Name: Double Conversion\n"),
				pkg("SPDXRef-Gui-Attribution-ft", "Gui_Attribution_ft", "FTL OR GPL-2.0-only", ""),
				pkg("SPDXRef-Package-qtbase-system-3rdparty-ICU", "ICU", "NOASSERTION", ""),
			},
			"files": []any{
				map[string]any{"SPDXID": "SPDXRef-File-Core", "fileName": "./bin/Qt6Core.dll"},
				map[string]any{"SPDXID": "SPDXRef-File-Gui", "fileName": "./bin/Qt6Gui.dll"},
			},
			"relationships": []any{
				rel("SPDXRef-Core", "CONTAINS", "SPDXRef-File-Core"),
				rel("SPDXRef-Gui", "CONTAINS", "SPDXRef-File-Gui"),
				rel("SPDXRef-Core", "DEPENDS_ON", "SPDXRef-Core-Attribution-dc"),
				rel("SPDXRef-Core", "DEPENDS_ON", "SPDXRef-Internal"),
				rel("SPDXRef-Core", "DEPENDS_ON", "SPDXRef-Package-qtbase-system-3rdparty-ICU"),
				rel("SPDXRef-Gui", "DEPENDS_ON", "SPDXRef-Core"),
				rel("SPDXRef-Gui", "DEPENDS_ON", "SPDXRef-Gui-Attribution-ft"),
			},
			"hasExtractedLicensingInfos": []any{
				map[string]any{"licenseId": "LicenseRef-Qt-Commercial", "extractedText": "commercial terms"},
			},
		},
		// A module in its own document, depending on qtbase's.
		"qtsvg-6.8.3.spdx.json": {
			"packages": []any{
				pkg("SPDXRef-Svg", "Svg", qt, ""),
				pkg("SPDXRef-Svg-Attribution-xsvg", "Svg_Attribution_xsvg", "LicenseRef-XSVG", "\n    Name: XSVG\n"),
			},
			"files": []any{map[string]any{"SPDXID": "SPDXRef-File-Svg", "fileName": "./bin/Qt6Svg.dll"}},
			"relationships": []any{
				rel("SPDXRef-Svg", "CONTAINS", "SPDXRef-File-Svg"),
				rel("SPDXRef-Svg", "DEPENDS_ON", "DocumentRef-qtbase:SPDXRef-Gui"),
				rel("SPDXRef-Svg", "DEPENDS_ON", "SPDXRef-Svg-Attribution-xsvg"),
			},
			"hasExtractedLicensingInfos": []any{
				map[string]any{"licenseId": "LicenseRef-XSVG", "name": "XSVG License", "extractedText": "xsvg terms"},
			},
		},
	}
	opts.SBOMDir = filepath.Join(dir, "sbom")
	opts.TextsDir = filepath.Join(dir, "texts")
	deployed := filepath.Join(dir, "deployed")
	for _, d := range []string{opts.SBOMDir, opts.TextsDir, filepath.Join(deployed, "platforms")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for name, doc := range docs {
		data, _ := json.Marshal(doc)
		writeFile(t, filepath.Join(opts.SBOMDir, name), string(data))
	}
	for _, id := range []string{"LGPL-3.0-only", "BSD-3-Clause", "FTL"} {
		writeFile(t, filepath.Join(opts.TextsDir, id+".txt"), "text of "+id+"\n")
	}
	for _, f := range append([]string{"Qt6Core.dll", "Qt6Gui.dll", "Qt6Svg.dll", "libgcc_s_seh-1.dll", "readme.txt"}, extraShipped...) {
		writeFile(t, filepath.Join(deployed, f), "")
	}
	opts.Paths = []string{deployed}
	opts.Ignore = []string{"libgcc*"}
	return opts
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestQt(t *testing.T) {
	var b strings.Builder
	if err := writeQt(&b, qtFixture(t)); err != nil {
		t.Fatal(err)
	}
	out := b.String()
	for _, want := range []string{
		"Qt 6.8.3\n",
		"https://download.qt.io/archive/qt/6.8/6.8.3/",
		"    Qt6Core.dll\n    Qt6Gui.dll\n    Qt6Svg.dll\n\n",
		// Listed under the file whose module uses it, not under every
		// file that depends on that module.
		"Double Conversion 6.8.3\nIn: Qt6Core.dll\nLicense: BSD-3-Clause\n\nCopyright Core_Attribution_dc\n",
		"Gui_Attribution_ft 6.8.3\nIn: Qt6Gui.dll\nLicense: FTL\n",
		"XSVG 6.8.3\nIn: Qt6Svg.dll\nLicense: LicenseRef-XSVG\n",
		"BSD-3-Clause\n\ntext of BSD-3-Clause\n",
		"FTL\n\ntext of FTL\n",
		"LGPL-3.0-only\n\ntext of LGPL-3.0-only\n",
		"LicenseRef-XSVG (XSVG License)\n\nxsvg terms\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("notices lack %q:\n%s", want, out)
		}
	}
	for _, unwanted := range []string{"libgcc", "readme", "ICU", "commercial terms", "GPL-2.0-only\n\n", "PlatformModuleInternal"} {
		if strings.Contains(out, unwanted) {
			t.Errorf("notices contain %q:\n%s", unwanted, out)
		}
	}
}

// macOS: the libraries are frameworks, which have no file name extension
// and are reached through symlinks as well.
func TestQtFrameworks(t *testing.T) {
	o := qtFixture(t)
	o.SBOMDir = t.TempDir()
	doc := map[string]any{
		"packages": []any{
			map[string]any{"SPDXID": "SPDXRef-Core", "name": "Core", "versionInfo": "6.8.3", "licenseConcluded": "LGPL-3.0-only"},
			map[string]any{"SPDXID": "SPDXRef-Cocoa", "name": "Cocoa", "versionInfo": "6.8.3", "licenseConcluded": "BSD-3-Clause"},
		},
		"files": []any{
			map[string]any{"SPDXID": "SPDXRef-File-Core", "fileName": "./lib/QtCore.framework/Versions/A/QtCore"},
			map[string]any{"SPDXID": "SPDXRef-File-Cocoa", "fileName": "./plugins/platforms/libqcocoa.dylib"},
		},
		"relationships": []any{
			map[string]any{"spdxElementId": "SPDXRef-Core", "relationshipType": "CONTAINS", "relatedSpdxElement": "SPDXRef-File-Core"},
			map[string]any{"spdxElementId": "SPDXRef-Cocoa", "relationshipType": "CONTAINS", "relatedSpdxElement": "SPDXRef-File-Cocoa"},
		},
	}
	data, _ := json.Marshal(doc)
	writeFile(t, filepath.Join(o.SBOMDir, "qtbase-6.8.3.spdx.json"), string(data))
	app := t.TempDir()
	framework := filepath.Join(app, "Frameworks", "QtCore.framework")
	for _, d := range []string{filepath.Join(framework, "Versions", "A", "Resources"), filepath.Join(app, "PlugIns")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeFile(t, filepath.Join(framework, "Versions", "A", "QtCore"), "")
	writeFile(t, filepath.Join(framework, "Versions", "A", "Resources", "Info.plist"), "")
	writeFile(t, filepath.Join(app, "PlugIns", "libqcocoa.dylib"), "")
	if err := os.Symlink("Versions/A/QtCore", filepath.Join(framework, "QtCore")); err != nil {
		t.Logf("without the symlink: %v", err) // Windows, without the right to
	}
	o.Paths = []string{app}
	var b strings.Builder
	if err := writeQt(&b, o); err != nil {
		t.Fatal(err)
	}
	if want := "\n\n    QtCore.framework\n    libqcocoa.dylib\n\n"; !strings.Contains(b.String(), want) {
		t.Errorf("notices lack %q:\n%s", want, b.String())
	}

	other := filepath.Join(app, "Frameworks", "QtMystery.framework", "Versions", "A")
	if err := os.MkdirAll(other, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(other, "QtMystery"), "")
	if err := writeQt(new(strings.Builder), o); err == nil || !strings.Contains(err.Error(), "QtMystery.framework") {
		t.Errorf("unknown framework: err = %v", err)
	}
}

func TestQtRefusesIncompleteNotices(t *testing.T) {
	o := qtFixture(t, "platforms/qmystery.dll")
	if err := writeQt(new(strings.Builder), o); err == nil || !strings.Contains(err.Error(), "qmystery.dll") {
		t.Errorf("unknown plugin: err = %v", err)
	}

	o = qtFixture(t)
	if err := os.Remove(filepath.Join(o.TextsDir, "FTL.txt")); err != nil {
		t.Fatal(err)
	}
	if err := writeQt(new(strings.Builder), o); err == nil || !strings.Contains(err.Error(), "FTL OR GPL-2.0-only") {
		t.Errorf("missing license text: err = %v", err)
	}
}

func TestGo(t *testing.T) {
	if testing.Short() {
		t.Skip("runs go list")
	}
	var b strings.Builder
	err := writeGo(&b, goOptions{GOOS: "windows", GOARCH: "amd64", Packages: []string{"../../cmd/relviad", "../../cmd/relvia"}})
	if err != nil {
		t.Fatal(err)
	}
	out := b.String()
	for _, want := range []string{
		"Third-party software in relviad and relvia\n",
		"Go (go",
		"Copyright 2009 The Go Authors.",
		"\ngithub.com/quic-go/quic-go v",
		"\ngithub.com/Microsoft/go-winio v", // only on Windows
		"\nmodernc.org/sqlite v",
		"LICENSE-SQLITE:\n",
		"\nzstd/internal/xxhash/LICENSE.txt:\n", // beside the code it covers
		"\ngolang.org/x/crypto v",
		"PATENTS:\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("notices lack %q", want)
		}
	}
	if strings.Contains(out, "git.drakia.xyz/Relvia") {
		t.Error("notices list Relvia itself")
	}
	if strings.Contains(out, "\ngithub.com/fsnotify/fsnotify v") {
		t.Error("notices for Windows list fsnotify, which only Linux builds link")
	}
}
