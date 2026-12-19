// SPDX-License-Identifier: GPL-3.0-or-later

package control

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"runtime"
	"strings"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/config"
)

// DefaultEndpoint returns the local control endpoint for the given paths.
//
// Windows: a named pipe \\.\pipe\relvia-<user>. Linux and others: a Unix
// socket at $XDG_RUNTIME_DIR/relvia/daemon.sock (or a private directory in
// the temp dir). When the data directory is overridden (--home), the
// endpoint is derived from it so several daemons can run side by side.
//
// The GUI computes the same default; keep gui/src/client/Endpoint.cpp in sync.
func DefaultEndpoint(p config.Paths) string {
	if runtime.GOOS == "windows" {
		name := "relvia-" + userTag()
		if p.Overridden {
			sum := sha256.Sum256([]byte(p.DataDir))
			name += "-" + hex.EncodeToString(sum[:4])
		}
		return `\\.\pipe\` + name
	}
	if p.Overridden {
		return filepath.Join(p.DataDir, "daemon.sock")
	}
	if rt := os.Getenv("XDG_RUNTIME_DIR"); rt != "" && filepath.IsAbs(rt) {
		return filepath.Join(rt, "relvia", "daemon.sock")
	}
	return filepath.Join(os.TempDir(), fmt.Sprintf("relvia-%d", os.Getuid()), "daemon.sock")
}

// userTag is a filesystem-safe, lower-case form of the current user name.
func userTag() string {
	name := os.Getenv("USERNAME") // Windows; matches what the GUI reads
	if name == "" {
		if u, err := user.Current(); err == nil {
			name = u.Username
			if i := strings.LastIndexByte(name, '\\'); i >= 0 {
				name = name[i+1:]
			}
		}
	}
	return sanitizeTag(name)
}

// sanitizeTag lower-cases ASCII letters and replaces every other character
// outside [a-z0-9._-] (per Unicode code point) with '_'. If anything was
// replaced, a short hash of the original UTF-8 name is appended so distinct
// non-ASCII names don't collide.
func sanitizeTag(s string) string {
	if s == "" {
		return "user"
	}
	var b strings.Builder
	lossy := false
	for _, r := range s {
		switch {
		case r >= 'A' && r <= 'Z':
			b.WriteRune(r + ('a' - 'A'))
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '.', r == '_', r == '-':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
			lossy = true
		}
	}
	if lossy {
		sum := sha256.Sum256([]byte(s))
		b.WriteByte('-')
		b.WriteString(hex.EncodeToString(sum[:4]))
	}
	return b.String()
}
