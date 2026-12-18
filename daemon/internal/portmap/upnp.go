// SPDX-License-Identifier: GPL-3.0-or-later

package portmap

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"net"
	"net/netip"
	"net/url"
	"sync"
	"time"

	"github.com/huin/goupnp"
	"github.com/huin/goupnp/dcps/internetgateway2"
	"github.com/huin/goupnp/soap"
)

// igd is a UPnP Internet Gateway Device's WAN connection service; the
// WANIPConnection v1/v2 and WANPPPConnection v1 clients all fit.
type igd interface {
	AddPortMappingCtx(ctx context.Context, remoteHost string, externalPort uint16, protocol string,
		internalPort uint16, internalClient string, enabled bool, description string, lease uint32) error
	DeletePortMappingCtx(ctx context.Context, remoteHost string, externalPort uint16, protocol string) error
	GetExternalIPAddressCtx(ctx context.Context) (string, error)
	GetServiceClient() *goupnp.ServiceClient
}

// UPnP error codes worth handling.
const (
	upnpConflict          = 718 // ConflictInMappingEntry
	upnpOnlyPermanent     = 725 // OnlyPermanentLeasesSupported
	upnpLease             = time.Hour
	mappingDescription    = "Relvia"
	upnpConflictRetries   = 3
	upnpDiscoveryDeadline = 4 * time.Second
)

// discoverIGDs finds gateways' WAN connection services by SSDP, or at loc
// if set (tests).
func discoverIGDs(ctx context.Context, loc *url.URL) []igd {
	if loc != nil {
		root, err := goupnp.DeviceByURLCtx(ctx, loc)
		if err != nil {
			return nil
		}
		var out []igd
		if cs, err := internetgateway2.NewWANIPConnection2ClientsFromRootDevice(root, loc); err == nil {
			for _, c := range cs {
				out = append(out, c)
			}
		}
		if cs, err := internetgateway2.NewWANIPConnection1ClientsFromRootDevice(root, loc); err == nil {
			for _, c := range cs {
				out = append(out, c)
			}
		}
		if cs, err := internetgateway2.NewWANPPPConnection1ClientsFromRootDevice(root, loc); err == nil {
			for _, c := range cs {
				out = append(out, c)
			}
		}
		return out
	}
	ctx, cancel := context.WithTimeout(ctx, upnpDiscoveryDeadline)
	defer cancel()
	var (
		mu          sync.Mutex
		wg          sync.WaitGroup
		v2, v1, ppp []igd
	)
	wg.Add(3)
	go func() {
		defer wg.Done()
		cs, _, _ := internetgateway2.NewWANIPConnection2ClientsCtx(ctx)
		mu.Lock()
		for _, c := range cs {
			v2 = append(v2, c)
		}
		mu.Unlock()
	}()
	go func() {
		defer wg.Done()
		cs, _, _ := internetgateway2.NewWANIPConnection1ClientsCtx(ctx)
		mu.Lock()
		for _, c := range cs {
			v1 = append(v1, c)
		}
		mu.Unlock()
	}()
	go func() {
		defer wg.Done()
		cs, _, _ := internetgateway2.NewWANPPPConnection1ClientsCtx(ctx)
		mu.Lock()
		for _, c := range cs {
			ppp = append(ppp, c)
		}
		mu.Unlock()
	}()
	wg.Wait()
	return append(append(v2, v1...), ppp...)
}

// igdGateway is the device's host address.
func igdGateway(c igd) netip.Addr {
	loc := c.GetServiceClient().Location
	if loc == nil {
		return netip.Addr{}
	}
	a, _ := netip.ParseAddr(loc.Hostname())
	return a.Unmap()
}

// igdLocalAddr is our address on the device's network.
func igdLocalAddr(c igd) (netip.Addr, error) {
	sc := c.GetServiceClient()
	if ip := sc.LocalAddr(); ip != nil {
		if a, ok := netip.AddrFromSlice(ip); ok {
			return a.Unmap(), nil
		}
	}
	if sc.Location == nil {
		return netip.Addr{}, errors.New("device has no location")
	}
	host := sc.Location.Hostname()
	port := sc.Location.Port()
	if port == "" {
		port = "80"
	}
	ap, err := netip.ParseAddrPort(net.JoinHostPort(host, port))
	if err != nil {
		return netip.Addr{}, err
	}
	return localAddrTowards(ap)
}

func upnpCode(err error) int {
	var fe *soap.SOAPFaultError
	if errors.As(err, &fe) {
		return fe.Detail.UPnPError.Errorcode
	}
	return 0
}

func upnpError(err error) error {
	var fe *soap.SOAPFaultError
	if errors.As(err, &fe) {
		d := fe.Detail.UPnPError.ErrorDescription
		if d == "" {
			d = fe.FaultString
		}
		return fmt.Errorf("UPnP: router refused (%d %s)", fe.Detail.UPnPError.Errorcode, d)
	}
	return fmt.Errorf("UPnP: %w", err)
}

// upnpExternalIP asks the device for its external address.
func upnpExternalIP(ctx context.Context, c igd) netip.Addr {
	s, err := c.GetExternalIPAddressCtx(ctx)
	if err != nil {
		return netip.Addr{}
	}
	a, err := netip.ParseAddr(s)
	if err != nil {
		return netip.Addr{}
	}
	return a.Unmap()
}

// upnpMap maps external UDP port want (if free) to our internal port and
// returns the external port and lease (0: permanent).
func upnpMap(ctx context.Context, c igd, internal, want uint16) (uint16, time.Duration, error) {
	local, err := igdLocalAddr(c)
	if err != nil {
		return 0, 0, err
	}
	lease := upnpLease
	ext := want
	for try := 0; ; try++ {
		err := c.AddPortMappingCtx(ctx, "", ext, "UDP", internal, local.String(), true,
			mappingDescription, uint32(lease/time.Second))
		if err == nil {
			return ext, lease, nil
		}
		switch code := upnpCode(err); {
		case code == upnpOnlyPermanent && lease != 0:
			lease = 0
			continue
		case code == upnpConflict && try < upnpConflictRetries:
			// Someone else holds that port; pick another.
			ext = uint16(1024 + rand.N(65535-1024))
			continue
		}
		return 0, 0, upnpError(err)
	}
}

func upnpDelete(ctx context.Context, c igd, ext uint16) error {
	return c.DeletePortMappingCtx(ctx, "", ext, "UDP")
}
