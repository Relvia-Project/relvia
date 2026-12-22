// SPDX-License-Identifier: GPL-3.0-or-later

package peer

import (
	"net/netip"
	"slices"
	"strings"
	"time"
)

// netCheckInterval is how often interface addresses are compared. A
// changed set (new Wi-Fi, VPN up, DHCP lease) or a clock jump (waking from
// sleep) counts as a network change.
const netCheckInterval = 10 * time.Second

func addrFingerprint(addrs []netip.Addr) string {
	s := make([]string, len(addrs))
	for i, a := range addrs {
		s[i] = a.String()
	}
	slices.Sort(s)
	return strings.Join(s, ",")
}

func (m *Manager) watchNetwork() {
	defer m.wg.Done()
	last := addrFingerprint(m.localAddrs())
	lastTick := time.Now().Round(0) // wall clock: monotonic time stops during sleep
	t := time.NewTicker(netCheckInterval)
	defer t.Stop()
	for {
		select {
		case <-m.ctx.Done():
			return
		case <-t.C:
		}
		now := time.Now().Round(0)
		slept := now.Sub(lastTick) > 3*netCheckInterval
		lastTick = now
		fp := addrFingerprint(m.localAddrs())
		if fp == last && !slept {
			continue
		}
		last = fp
		reason := "addresses changed"
		if slept {
			reason = "woke from sleep"
		}
		m.NetworkChanged(reason)
	}
}

// NetworkChanged redoes port mapping, LAN announcements, STUN and the port test,
// and makes every friend loop retry at once.
func (m *Manager) NetworkChanged(reason string) {
	m.log.Info("network changed", "reason", reason)
	m.mu.Lock()
	mp, lan := m.mapper, m.lan
	for _, f := range m.friends {
		select {
		case f.wake <- struct{}{}:
		default:
		}
	}
	// The last port test and STUN answers were for the old network.
	m.dialBack, m.dialBack6 = DialBack{State: PortUnknown}, DialBack{State: PortUnknown}
	if m.stunCtx != nil {
		m.stun.Results = nil
		m.pokeSTUNLocked()
	}
	m.mu.Unlock()
	if mp != nil {
		mp.Refresh()
	}
	if lan != nil {
		lan.poke()
	}
	m.reachChanged()
}
