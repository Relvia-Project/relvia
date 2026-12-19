// SPDX-License-Identifier: GPL-3.0-or-later

// Command stunserver answers STUN Binding requests, for the Docker NAT test
// (scripts/nat/nat-test.sh) and screenshots. It isn't part of Relvia.
//
//	stunserver [-ip ADDR] [-shift N] LISTEN...
//
// Each LISTEN address (e.g. :3478 :3479) gets its own socket: a NAT that
// picks a new port per destination then shows different ports to each.
// -ip and -shift change the address reported, to pretend to be elsewhere.
package main

import (
	"flag"
	"fmt"
	"net/netip"
	"os"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/stun"
)

func main() {
	ip := flag.String("ip", "", "report this IP instead of the source's")
	shift := flag.Int("shift", 0, "add this to the reported port on each further socket")
	flag.Parse()
	if flag.NArg() == 0 {
		fmt.Fprintln(os.Stderr, "usage: stunserver [-ip ADDR] [-shift N] LISTEN...")
		os.Exit(2)
	}
	var fake netip.Addr
	if *ip != "" {
		var err error
		if fake, err = netip.ParseAddr(*ip); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
	}
	errs := make(chan error)
	for i, addr := range flag.Args() {
		s, err := stun.Listen(addr)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		s.Map = func(a netip.AddrPort) netip.AddrPort {
			if fake.IsValid() {
				a = netip.AddrPortFrom(fake, a.Port())
			}
			return netip.AddrPortFrom(a.Addr(), a.Port()+uint16(i**shift))
		}
		fmt.Println("STUN server on", s.Addr())
		go func() { errs <- s.Serve() }()
	}
	fmt.Fprintln(os.Stderr, <-errs)
	os.Exit(1)
}
