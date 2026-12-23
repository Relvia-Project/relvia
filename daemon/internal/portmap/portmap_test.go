// SPDX-License-Identifier: GPL-3.0-or-later

package portmap

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/xml"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakePMP is a router speaking PCP (unless pmpOnly) and NAT-PMP.
type fakePMP struct {
	t       *testing.T
	conn    *net.UDPConn
	pmpOnly bool
	extIP   netip.Addr
	extPort uint16 // assigned to every mapping

	mu       sync.Mutex
	mappings map[uint16]uint32 // internal port -> lifetime
	requests int
	deletes  int
}

func newFakePMP(t *testing.T, pmpOnly bool) *fakePMP {
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	f := &fakePMP{t: t, conn: conn, pmpOnly: pmpOnly, extIP: netip.MustParseAddr("198.51.100.7"),
		extPort: 40001, mappings: map[uint16]uint32{}}
	go f.serve()
	t.Cleanup(func() { conn.Close() })
	return f
}

func (f *fakePMP) port() int { return f.conn.LocalAddr().(*net.UDPAddr).Port }

func (f *fakePMP) serve() {
	buf := make([]byte, 1500)
	for {
		n, from, err := f.conn.ReadFromUDP(buf)
		if err != nil {
			return
		}
		req := buf[:n]
		f.mu.Lock()
		f.requests++
		f.mu.Unlock()
		var resp []byte
		switch {
		case req[0] == 2 && f.pmpOnly:
			resp = []byte{0, 128 + req[1]&0x7f, 0, 1, 0, 0, 0, 0}
		case req[0] == 2 && len(req) >= 60 && req[1] == pcpOpMap:
			life := binary.BigEndian.Uint32(req[4:])
			internal := binary.BigEndian.Uint16(req[40:])
			f.record(internal, life)
			resp = make([]byte, 60)
			resp[0], resp[1] = 2, 0x80|pcpOpMap
			binary.BigEndian.PutUint32(resp[4:], life)
			copy(resp[24:44], req[24:44])
			binary.BigEndian.PutUint16(resp[42:], f.extPort)
			v := f.extIP.As16()
			copy(resp[44:], v[:])
		case req[0] == 0 && req[1] == 0:
			resp = make([]byte, 12)
			resp[1] = 128
			v := f.extIP.As4()
			copy(resp[8:], v[:])
		case req[0] == 0 && req[1] == 1 && len(req) >= 12:
			internal := binary.BigEndian.Uint16(req[4:])
			life := binary.BigEndian.Uint32(req[8:])
			f.record(internal, life)
			resp = make([]byte, 16)
			resp[1] = 129
			binary.BigEndian.PutUint16(resp[8:], internal)
			binary.BigEndian.PutUint16(resp[10:], f.extPort)
			binary.BigEndian.PutUint32(resp[12:], life)
		default:
			continue
		}
		f.conn.WriteToUDP(resp, from)
	}
}

func (f *fakePMP) record(internal uint16, life uint32) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if life == 0 {
		delete(f.mappings, internal)
		f.deletes++
	} else {
		f.mappings[internal] = life
	}
}

func (f *fakePMP) has(internal uint16) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	_, ok := f.mappings[internal]
	return ok
}

func (f *fakePMP) deleted() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.deletes
}

func loopbackGW() (netip.Addr, error) { return netip.MustParseAddr("127.0.0.1"), nil }

func waitState(t *testing.T, m *Mapper, want State) Status {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		st := m.Status()
		if st.State == want {
			return st
		}
		if time.Now().After(deadline) {
			t.Fatalf("state %s (%s), want %s", st.State, st.Error, want)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestPCPMapping(t *testing.T) {
	f := newFakePMP(t, false)
	m := New(Options{Port: 47530, Gateway: loopbackGW, PMPPort: f.port(), NoUPnP: true})
	m.Start(context.Background())
	st := waitState(t, m, StateMapped)
	if st.Protocol != PCP || st.External != netip.MustParseAddrPort("198.51.100.7:40001") ||
		st.RouterExternalIP != f.extIP || st.Expires.IsZero() {
		t.Fatalf("status %+v", st)
	}
	if !f.has(47530) {
		t.Fatal("router holds no mapping")
	}
	m.Stop()
	if f.has(47530) {
		t.Fatal("mapping not deleted on stop")
	}
	if m.Status().State != StateOff {
		t.Fatal("not off after stop")
	}
}

// waitSettled waits until the mapper isn't busy.
func waitSettled(t *testing.T, m *Mapper) {
	t.Helper()
	for deadline := time.Now().Add(15 * time.Second); m.Busy(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("still busy")
		}
	}
}

// TestRefreshKeepsMapping: a refresh renews a mapping that still fits
// without closing the port, for each protocol, and says when it's done.
func TestRefreshKeepsMapping(t *testing.T) {
	pcp, pmp, igd := newFakePMP(t, false), newFakePMP(t, true), &fakeIGD{extIP: "203.0.113.20"}
	for _, tc := range []struct {
		proto   Protocol
		opts    Options
		deletes func() int
		router  sync.Locker // while held, the router doesn't answer
	}{
		{PCP, Options{Gateway: loopbackGW, PMPPort: pcp.port(), NoUPnP: true}, pcp.deleted, &pcp.mu},
		{NATPMP, Options{Gateway: loopbackGW, PMPPort: pmp.port(), NoUPnP: true}, pmp.deleted, &pmp.mu},
		{UPnP, Options{UPnPURL: startIGD(t, igd), NoPMP: true}, igd.deleted, &igd.mu},
	} {
		t.Run(string(tc.proto), func(t *testing.T) {
			settled := make(chan struct{}, 10)
			tc.opts.Port = 47530
			tc.opts.OnSettled = func() { settled <- struct{}{} }
			m := New(tc.opts)
			tc.router.Lock()
			m.Start(context.Background())
			defer m.Stop()
			if !m.Busy() {
				t.Error("not busy after Start")
			}
			tc.router.Unlock()
			<-settled
			st, changes := m.Status(), m.Changes()
			if st.State != StateMapped || st.Protocol != tc.proto || m.Busy() {
				t.Fatalf("status %+v, busy %v", st, m.Busy())
			}
			time.Sleep(20 * time.Millisecond) // the clock's resolution on Windows
			tc.router.Lock()
			m.Refresh()
			if !m.Busy() {
				t.Error("not busy after Refresh")
			}
			tc.router.Unlock()
			<-settled
			if got := m.Status(); got.External != st.External || !got.CheckedAt.After(st.CheckedAt) {
				t.Errorf("not renewed: %+v, was %+v", got, st)
			}
			if n := tc.deletes(); n != 0 || m.Changes() != changes {
				t.Errorf("mapping deleted %d times, %d changes", n, m.Changes()-changes)
			}
		})
	}
}

// TestRefreshOnAnotherNetwork: a mapping on a router that is no longer the
// default gateway is given up rather than renewed.
func TestRefreshOnAnotherNetwork(t *testing.T) {
	f := newFakePMP(t, false)
	var mu sync.Mutex
	gw := netip.MustParseAddr("127.0.0.1")
	m := New(Options{Port: 47530, PMPPort: f.port(), NoUPnP: true, Gateway: func() (netip.Addr, error) {
		mu.Lock()
		defer mu.Unlock()
		if !gw.IsValid() {
			return gw, fmt.Errorf("no default route")
		}
		return gw, nil
	}})
	m.Start(context.Background())
	defer m.Stop()
	waitState(t, m, StateMapped)
	waitSettled(t, m)
	changes := m.Changes()
	mu.Lock()
	gw = netip.Addr{}
	mu.Unlock()
	m.Refresh()
	waitSettled(t, m)
	if st := m.Status(); st.State != StateUnavailable {
		t.Errorf("status %+v", st)
	}
	if f.has(47530) || m.Changes() == changes {
		t.Error("old mapping kept")
	}
}

func TestNATPMPFallback(t *testing.T) {
	f := newFakePMP(t, true)
	m := New(Options{Port: 47530, Gateway: loopbackGW, PMPPort: f.port(), NoUPnP: true})
	m.Start(context.Background())
	st := waitState(t, m, StateMapped)
	if st.Protocol != NATPMP || st.External != netip.MustParseAddrPort("198.51.100.7:40001") {
		t.Fatalf("status %+v", st)
	}
	m.Stop()
	if f.has(47530) {
		t.Fatal("mapping not deleted on stop")
	}
}

func TestNoRouter(t *testing.T) {
	// Nothing listens on this port.
	c, _ := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	port := c.LocalAddr().(*net.UDPAddr).Port
	c.Close()
	m := New(Options{Port: 47530, Gateway: loopbackGW, PMPPort: port, NoUPnP: true})
	m.Start(context.Background())
	defer m.Stop()
	st := waitState(t, m, StateUnavailable)
	if st.Error == "" {
		t.Fatal("no explanation")
	}
}

// --- UPnP ----------------------------------------------------------------

type fakeIGD struct {
	mu            sync.Mutex
	onlyPermanent bool
	taken         map[uint16]bool // held by someone else
	mappings      map[uint16]uint32
	extIP         string
	deletes       int
}

const rootDesc = `<?xml version="1.0"?>
<root xmlns="urn:schemas-upnp-org:device-1-0">
 <specVersion><major>1</major><minor>0</minor></specVersion>
 <device>
  <deviceType>urn:schemas-upnp-org:device:InternetGatewayDevice:1</deviceType>
  <friendlyName>Fake router</friendlyName>
  <UDN>uuid:fake-igd</UDN>
  <deviceList><device>
   <deviceType>urn:schemas-upnp-org:device:WANDevice:1</deviceType>
   <UDN>uuid:fake-wan</UDN>
   <deviceList><device>
    <deviceType>urn:schemas-upnp-org:device:WANConnectionDevice:1</deviceType>
    <UDN>uuid:fake-wanconn</UDN>
    <serviceList><service>
     <serviceType>urn:schemas-upnp-org:service:WANIPConnection:1</serviceType>
     <serviceId>urn:upnp-org:serviceId:WANIPConn1</serviceId>
     <controlURL>/ctl</controlURL>
     <eventSubURL>/evt</eventSubURL>
     <SCPDURL>/scpd.xml</SCPDURL>
    </service></serviceList>
   </device></deviceList>
  </device></deviceList>
 </device>
</root>`

func soapReply(w http.ResponseWriter, action, body string) {
	w.Header().Set("Content-Type", `text/xml; charset="utf-8"`)
	fmt.Fprintf(w, `<?xml version="1.0"?><s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/" s:encodingStyle="http://schemas.xmlsoap.org/soap/encoding/"><s:Body><u:%sResponse xmlns:u="urn:schemas-upnp-org:service:WANIPConnection:1">%s</u:%sResponse></s:Body></s:Envelope>`, action, body, action)
}

func soapFault(w http.ResponseWriter, code int, desc string) {
	w.Header().Set("Content-Type", `text/xml; charset="utf-8"`)
	w.WriteHeader(500)
	fmt.Fprintf(w, `<?xml version="1.0"?><s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/" s:encodingStyle="http://schemas.xmlsoap.org/soap/encoding/"><s:Body><s:Fault><faultcode>s:Client</faultcode><faultstring>UPnPError</faultstring><detail><UPnPError xmlns="urn:schemas-upnp-org:control-1-0"><errorCode>%d</errorCode><errorDescription>%s</errorDescription></UPnPError></detail></s:Fault></s:Body></s:Envelope>`, code, desc)
}

// soapArgs pulls the action's arguments out of a request body.
func soapArgs(r io.Reader) map[string]string {
	out := map[string]string{}
	d := xml.NewDecoder(r)
	var name string
	for {
		tok, err := d.Token()
		if err != nil {
			return out
		}
		switch t := tok.(type) {
		case xml.StartElement:
			name = t.Name.Local
		case xml.CharData:
			if name != "" {
				out[name] = strings.TrimSpace(string(t))
			}
		case xml.EndElement:
			name = ""
		}
	}
}

func (g *fakeIGD) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/root.xml":
		w.Header().Set("Content-Type", "text/xml")
		io.WriteString(w, rootDesc)
		return
	case "/ctl":
	default:
		http.NotFound(w, r)
		return
	}
	action := r.Header.Get("SOAPAction")
	action = strings.Trim(action[strings.LastIndex(action, "#")+1:], `"`)
	args := soapArgs(bufio.NewReader(r.Body))
	g.mu.Lock()
	defer g.mu.Unlock()
	var port uint16
	fmt.Sscan(args["NewExternalPort"], &port)
	switch action {
	case "GetExternalIPAddress":
		soapReply(w, action, "<NewExternalIPAddress>"+g.extIP+"</NewExternalIPAddress>")
	case "AddPortMapping":
		var lease uint32
		fmt.Sscan(args["NewLeaseDuration"], &lease)
		if g.onlyPermanent && lease != 0 {
			soapFault(w, upnpOnlyPermanent, "OnlyPermanentLeasesSupported")
			return
		}
		if g.taken[port] {
			soapFault(w, upnpConflict, "ConflictInMappingEntry")
			return
		}
		if args["NewProtocol"] != "UDP" || args["NewInternalPort"] != "47530" || args["NewInternalClient"] == "" {
			soapFault(w, 402, "Invalid Args")
			return
		}
		g.mappings[port] = lease
		soapReply(w, action, "")
	case "DeletePortMapping":
		delete(g.mappings, port)
		g.deletes++
		soapReply(w, action, "")
	default:
		soapFault(w, 401, "Invalid Action")
	}
}

func (g *fakeIGD) deleted() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.deletes
}

func (g *fakeIGD) count() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.mappings)
}

func startIGD(t *testing.T, g *fakeIGD) *url.URL {
	g.mappings = map[uint16]uint32{}
	srv := httptest.NewServer(g)
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL + "/root.xml")
	return u
}

func noGateway() (netip.Addr, error) { return netip.Addr{}, fmt.Errorf("none") }

func TestUPnPMapping(t *testing.T) {
	g := &fakeIGD{extIP: "203.0.113.20", onlyPermanent: true, taken: map[uint16]bool{47530: true}}
	m := New(Options{Port: 47530, UPnPURL: startIGD(t, g), NoPMP: true})
	m.Start(context.Background())
	st := waitState(t, m, StateMapped)
	if st.Protocol != UPnP || st.RouterExternalIP != netip.MustParseAddr("203.0.113.20") {
		t.Fatalf("status %+v", st)
	}
	// 47530 was taken, so another port was picked; leases were refused,
	// so the mapping is permanent.
	if st.External.Port() == 47530 || st.External.Addr() != st.RouterExternalIP || !st.Expires.IsZero() {
		t.Fatalf("status %+v", st)
	}
	if g.count() != 1 {
		t.Fatalf("%d mappings", g.count())
	}
	m.Stop()
	if g.count() != 0 {
		t.Fatal("mapping not deleted on stop")
	}
}

func TestUPnPPreferredAndOthersReleased(t *testing.T) {
	g := &fakeIGD{extIP: "203.0.113.20"}
	f := newFakePMP(t, false)
	m := New(Options{Port: 47530, UPnPURL: startIGD(t, g), Gateway: loopbackGW, PMPPort: f.port()})
	m.Start(context.Background())
	st := waitState(t, m, StateMapped)
	if st.Protocol != UPnP || st.External != netip.MustParseAddrPort("203.0.113.20:47530") {
		t.Fatalf("status %+v", st)
	}
	if f.has(47530) {
		t.Fatal("PCP mapping kept alongside UPnP")
	}
	m.Stop()
}

func TestUPnPRefusedReportsRouterIP(t *testing.T) {
	// A router behind CGNAT that refuses mappings still tells us its
	// external address.
	g := &fakeIGD{extIP: "100.64.3.4", taken: map[uint16]bool{}}
	for p := range 65536 {
		g.taken[uint16(p)] = true
	}
	m := New(Options{Port: 47530, UPnPURL: startIGD(t, g), Gateway: noGateway})
	m.Start(context.Background())
	defer m.Stop()
	st := waitState(t, m, StateFailed)
	if st.RouterExternalIP != netip.MustParseAddr("100.64.3.4") || !strings.Contains(st.Error, "718") {
		t.Fatalf("status %+v", st)
	}
}

func TestParseProcRoute(t *testing.T) {
	in := `Iface	Destination	Gateway 	Flags	RefCnt	Use	Metric	Mask		MTU	Window	IRTT
eth0	00000000	0101A8C0	0003	0	0	100	00000000	0	0	0
eth0	0001A8C0	00000000	0001	0	0	100	00FFFFFF	0	0	0
wlan0	00000000	FE00000A	0003	0	0	600	00000000	0	0	0
`
	got, err := parseProcRoute(bufio.NewScanner(strings.NewReader(in)))
	if err != nil || got != netip.MustParseAddr("192.168.1.1") {
		t.Fatalf("got %v, %v", got, err)
	}
}
