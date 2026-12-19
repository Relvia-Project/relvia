// SPDX-License-Identifier: GPL-3.0-or-later

// Package update learns whether a newer Relvia release exists, from a small
// manifest on the project's own domain (PLAN.md Phase 7b). It only reads
// the manifest: nothing is downloaded or installed.
package update

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
)

// DefaultURL is the manifest every release build reads. v1 is the format:
// a later format gets a new path, and this one stays up.
const DefaultURL = "https://relvia.drakai.xyz/update/v1.json"

// MaxManifestSize is the most of the response body that is read.
const MaxManifestSize = 64 << 10

// Manifest describes the newest release.
type Manifest struct {
	Version  string // MAJOR.MINOR.PATCH
	Released string // YYYY-MM-DD, informational ("" if absent or malformed)
	// URL is the release's page: on the manifest's own host, or that
	// host's /download page.
	URL string
	// Security marks a release that fixes a security problem.
	Security bool
}

type manifestJSON struct {
	Version  string `json:"version"`
	Released string `json:"released"`
	URL      string `json:"url"`
	Security bool   `json:"security"`
}

// ParseManifest parses a manifest fetched from base. Unknown fields are
// ignored. A relative url is resolved against base; one that isn't on
// base's scheme and host is replaced with base's /download page, so a
// manifest can only send people to our site.
func ParseManifest(b []byte, base *url.URL) (Manifest, error) {
	var mj manifestJSON
	if err := json.Unmarshal(b, &mj); err != nil {
		return Manifest{}, fmt.Errorf("invalid manifest: %w", err)
	}
	if mj.Version == "" {
		return Manifest{}, errors.New("invalid manifest: no version")
	}
	if !IsRelease(mj.Version) {
		return Manifest{}, fmt.Errorf("invalid manifest: version %q isn't MAJOR.MINOR.PATCH", truncate(mj.Version, 40))
	}
	m := Manifest{Version: mj.Version, Security: mj.Security, URL: downloadPage(base)}
	if validDate(mj.Released) {
		m.Released = mj.Released
	}
	if u, err := url.Parse(mj.URL); err == nil && mj.URL != "" && len(mj.URL) <= 2048 {
		u = base.ResolveReference(u)
		if u.Scheme == base.Scheme && strings.EqualFold(u.Host, base.Host) && u.User == nil {
			u.Host = base.Host
			m.URL = u.String()
		}
	}
	return m, nil
}

func downloadPage(base *url.URL) string {
	return (&url.URL{Scheme: base.Scheme, Host: base.Host, Path: "/download"}).String()
}

func validDate(s string) bool {
	if len(s) != 10 || s[4] != '-' || s[7] != '-' {
		return false
	}
	for i, c := range s {
		if i != 4 && i != 7 && (c < '0' || c > '9') {
			return false
		}
	}
	return true
}

func truncate(s string, n int) string {
	if len(s) > n {
		return strings.ToValidUTF8(s[:n], "") + "…"
	}
	return s
}
