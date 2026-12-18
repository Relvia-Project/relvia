#!/bin/bash
# SPDX-License-Identifier: GPL-3.0-or-later
# Reachability test in Docker (Phase 6 exit criterion). A and C sit behind
# separate Linux NAT routers (MASQUERADE, unsolicited inbound dropped, no
# port forwarding); B is on the "internet". A and C know each other's keys
# but can't reach each other's LAN addresses. They should end up connected
# directly: through B's introduction, or (UPNP=1) through the port mapping
# A's router grants.
#
# Usage: scripts/nat/nat-test.sh [BIN_DIR] [MASQUERADE_FLAGS]
#   BIN_DIR           linux/amd64 relviad and relvia (built when omitted)
#   MASQUERADE_FLAGS  e.g. --random, for routers that pick random ports
# Environment:
#   NETEM=15ms   latency on each router's internet side (Docker has none,
#                which makes simultaneous open impossible)
#   BNETEM=50ms  latency on B's side (default NETEM)
#   UPNP=1       miniupnpd on A's router, introductions off everywhere
#   NOUPNP=1     with UPNP=1: only NAT-PMP and PCP
#   WAIT=120     seconds to wait for A and C to connect
#   KEEP=1       leave the containers running afterwards
# Exits 0 when A and C connected.
set -u
export MSYS_NO_PATHCONV=1
HERE="$(cd "$(dirname "$0")" && pwd)"
# Docker on Windows wants native paths (Git Bash's are /c/...), and so does
# go once MSYS_NO_PATHCONV is set.
native() { if command -v cygpath >/dev/null; then cygpath -m "$1"; else echo "$1"; fi; }
BIN="${1:-}"; RANDOM_NAT="${2:-}"
if [ -z "$BIN" ]; then
  BIN="$(native "$(mktemp -d)")"
  [ -n "$BIN" ] || exit 1
  (cd "$HERE/../../daemon" && CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -o "$BIN/" ./cmd/...) || exit 1
  BUILT="$BIN"
  trap 'rm -f "$BUILT/relviad" "$BUILT/relvia"; rmdir "$BUILT"' EXIT
fi
BIN="$(native "$BIN")"
IMG=relvia-nat
docker build -q -t $IMG "$(native "$HERE")" >/dev/null || exit 1
cleanup() {
  docker rm -f rlv-a rlv-b rlv-c rlv-r1 rlv-r2 >/dev/null 2>&1
  docker network rm rlv-wan rlv-lan1 rlv-lan2 >/dev/null 2>&1
}
cleanup
docker network create --internal --subnet 5.5.5.0/24 rlv-wan >/dev/null
docker network create --subnet 10.1.0.0/24 rlv-lan1 >/dev/null
docker network create --subnet 10.2.0.0/24 rlv-lan2 >/dev/null

router() { # name wanip lan lanip lansubnet
  docker run -d --name $1 --hostname $1 --cap-add NET_ADMIN --sysctl net.ipv4.ip_forward=1 \
    --network rlv-wan --ip $2 $IMG sleep infinity >/dev/null
  docker network connect --ip $4 $3 $1
  docker exec $1 sh -c "
    WAN=\$(ip -o -4 addr | awk '/ $2\//{print \$2}')
    LAN=\$(ip -o -4 addr | awk '/ $4\//{print \$2}')
    if [ '${6:-}' = upnp ]; then
      # miniupnpd uses the legacy iptables API: keep every rule there.
      ln -sf xtables-legacy-multi /usr/sbin/iptables
      /etc/miniupnpd/iptables_init.sh -i \$WAN >/dev/null 2>&1
      printf 'ext_ifname=%s\nlistening_ip=%s\nenable_natpmp=yes\nenable_upnp=${NOUPNP:+no}${NOUPNP:-yes}\nsecure_mode=yes\nsystem_uptime=yes\nallow 1024-65535 $5 1024-65535\ndeny 0-65535 0.0.0.0/0 0-65535\n' \$WAN \$LAN > /etc/miniupnpd/test.conf
      miniupnpd -f /etc/miniupnpd/test.conf
    fi
    ip route del default 2>/dev/null; iptables -t nat -A POSTROUTING -s $5 -o \$WAN -j MASQUERADE $RANDOM_NAT
    iptables -A FORWARD -i \$WAN -m conntrack --ctstate ESTABLISHED,RELATED -j ACCEPT
    iptables -A FORWARD -i \$WAN -j DROP
    ${NETEM:+tc qdisc add dev \$WAN root netem delay $NETEM}"
}
router rlv-r1 5.5.5.11 rlv-lan1 10.1.0.254 10.1.0.0/24 ${UPNP:+upnp}
router rlv-r2 5.5.5.12 rlv-lan2 10.2.0.254 10.2.0.0/24

peer() { # name net ip gateway
  docker run -d --name $1 --hostname $1 --cap-add NET_ADMIN -e RELVIA_HOME=/data \
    -v "$BIN:/opt/relvia:ro" --network $2 --ip $3 $IMG \
    sh -c "${4:+ip route replace default via $4;} exec /opt/relvia/relviad" >/dev/null
}
peer rlv-a rlv-lan1 10.1.0.10 10.1.0.254
peer rlv-b rlv-wan 5.5.5.10 ""
peer rlv-c rlv-lan2 10.2.0.10 10.2.0.254
BN=${BNETEM:-${NETEM:-}}; [ -z "$BN" ] || docker exec rlv-b tc qdisc add dev eth0 root netem delay $BN

r() { docker exec $1 /opt/relvia/relvia "${@:2}"; }
for n in a b c; do
  for i in $(seq 1 50); do r rlv-$n status >/dev/null 2>&1 && break; sleep 0.2; done
done
r rlv-a name Alice >/dev/null; r rlv-b name Bob >/dev/null; r rlv-c name Carol >/dev/null
if [ "${UPNP:-}" ]; then
  # Only the router's port mapping may help: no introductions.
  for n in a b c; do r rlv-$n net set --intros off >/dev/null; done
  for i in $(seq 1 30); do r rlv-a net status | grep -q "^Port mapping: *mapped" && break; sleep 1; done
  echo "== A's port mapping after ${i}s"; r rlv-a net status | grep -A1 "Port mapping\|Friend code"
fi
A=$(r rlv-a code); B=$(r rlv-b code); C=$(r rlv-c code)
echo "== no direct path: A -> C's LAN address"
docker exec rlv-a sh -c 'timeout 2 ping -c1 -W1 10.2.0.10 >/dev/null && echo REACHABLE || echo unreachable'
echo "== A and C add each other first (they can't connect yet)"
r rlv-a friends add --nickname Carol "$C" >/dev/null
r rlv-c friends add --nickname Alice "$A" >/dev/null
sleep 8
r rlv-a friends
echo "== now both befriend Bob"
r rlv-b friends add --nickname Alice "$A" >/dev/null
r rlv-b friends add --nickname Carol "$C" >/dev/null
r rlv-a friends add --nickname Bob "$B" >/dev/null
r rlv-c friends add --nickname Bob "$B" >/dev/null
for i in $(seq 1 ${WAIT:-120}); do
  r rlv-a friends 2>/dev/null | grep Carol | grep -qw online && break
  sleep 1
done
echo "== after ${i}s"
for n in a b c; do echo "--- $n"; r rlv-$n friends; done
echo "--- a net status"; r rlv-a net status
echo "--- b net status"; r rlv-b net status
echo "--- router conntrack (r1)"; docker exec rlv-r1 sh -c 'cat /proc/net/nf_conntrack 2>/dev/null | grep udp | head; conntrack -L -p udp 2>/dev/null | head'
ok=1
r rlv-a friends 2>/dev/null | grep Carol | grep -qw online && ok=0
[ "${KEEP:-}" ] || cleanup
[ $ok = 0 ] && echo "PASS: A and C connected" || echo "FAIL: A and C didn't connect"
exit $ok
