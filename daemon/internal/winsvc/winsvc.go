// SPDX-License-Identifier: GPL-3.0-or-later

// Package winsvc runs the daemon as a Windows service (PLAN.md §2b): it
// installs and removes the service, manages the local group whose members
// may control it, and secures its folders. Only the names and the service
// SID are available on other platforms.
package winsvc

import (
	"crypto/sha1"
	"encoding/binary"
	"errors"
	"strconv"
	"strings"
	"unicode/utf16"
)

const (
	// Name is the service's name in the service manager.
	Name = "Relvia"
	// DisplayName and Description are shown in the Services console.
	DisplayName = "Relvia"
	Description = "Shares and downloads files with your Relvia friends."
	// Account is the virtual account the service runs as.
	Account = `NT SERVICE\` + Name
	// Group is the local group whose members may control the service.
	Group = "Relvia Users"
	// GroupComment describes Group in Computer Management.
	GroupComment = "Members can control the Relvia service."
	// Endpoint is the service's control pipe. The GUI uses the same name;
	// keep gui/src/client/Endpoint.cpp in sync.
	Endpoint = `\\.\pipe\relvia`
)

// ErrUnsupported is returned on platforms without Windows services.
var ErrUnsupported = errors.New("services are only available on Windows")

// ServiceSID returns the SID Windows gives the service called name:
// S-1-5-80 followed by the SHA-1 of its upper-case UTF-16LE name, read as
// five little-endian 32-bit numbers. Only the service manager can start a
// process with it, which is what lets clients tell the real service from
// a program that took its pipe name first.
func ServiceSID(name string) string {
	units := utf16.Encode([]rune(strings.ToUpper(name)))
	buf := make([]byte, 2*len(units))
	for i, u := range units {
		binary.LittleEndian.PutUint16(buf[2*i:], u)
	}
	sum := sha1.Sum(buf)
	var b strings.Builder
	b.WriteString("S-1-5-80")
	for i := 0; i < len(sum); i += 4 {
		b.WriteByte('-')
		b.WriteString(strconv.FormatUint(uint64(binary.LittleEndian.Uint32(sum[i:])), 10))
	}
	return b.String()
}
