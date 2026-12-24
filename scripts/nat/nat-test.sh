#!/bin/bash
# SPDX-License-Identifier: GPL-3.0-or-later
# Reachability test in Docker (Phase 6 exit criterion). A and C sit behind
# separate Linux NAT routers (MASQUERADE, unsolicited inbound dropped, no
# port forwarding); B is on the "internet". A and C know each other's keys
# but can't reach each other's LAN addresses. They should end up connected
# directly: by dialing the public addresses STUN put in their friend codes
# at the same time (both routers keep the port), through B's introduction
# (INTRO=1, where their codes carry only LAN addresses), or (UPNP=1) through
# the port mapping A's router grants. With RELAY=1 they can't (both routers
# pick a new port per destination), and must connect through B, which
# relays. With REQUEST=1 only A adds C, so its friend request can only reach
# C through B. With INTRODUCE=1 neither has the other's code: B introduces
# them.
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
#   FORWARD=1    UDP 47530 forwarded by hand on A's router (no UPnP),
#                introductions off: A's friend code must carry the public
#                address STUN reports, and C connects to it
#   STUNONLY=1   stop after checking what STUN told A (with --random: a
#                symmetric NAT)
#   RELAY=1      both routers MASQUERADE --random (symmetric NAT, so the
#                introduction fails) and B relays: A and C must connect
#                through B, and A downloads a file from C over the relay
#   RELAYLIMIT=4MiB/s  B's relay limit with RELAY=1 (default: B's default)
#   INTRO=1      STUN off on A and C, so their codes carry only LAN
#                addresses: they must connect through B's introduction
#   REQUEST=1    only A adds C: A's friend request can't reach C directly,
#                so B must pass it on ("via Bob" at C, "sent through Bob" at
#                A). C accepts, and they connect through B's introduction
#   INTRODUCE=1  A and C don't know each other: B introduces A to C, A
#                agrees, C accepts A's request, and they connect
#   WAIT=120     seconds to wait for A and C to connect
#   KEEP=1       leave the containers running afterwards
#   DEBUG=1      debug logging in every daemon (see docker logs rlv-a ...)
# A STUN server on the internet (two ports) is configured everywhere, so A
# must know its class before any friend connects.
# Exits 0 when A and C connected and STUN worked.
set -u
export MSYS_NO_PATHCONV=1
HERE="$(cd "$(dirname "$0")" && pwd)"
# Docker on Windows wants native paths (Git Bash's are /c/...), and so does
# go once MSYS_NO_PATHCONV is set.
native() { if command -v cygpath >/dev/null; then cygpath -m "$1"; else echo "$1"; fi; }
BIN="${1:-}"; RANDOM_NAT="${2:-}"
[ "${RELAY:-}" ] && RANDOM_NAT=--random
if [ -z "$BIN" ]; then
  BIN="$(native "$(mktemp -d)")"
  [ -n "$BIN" ] || exit 1
  (cd "$HERE/../../daemon" && CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -o "$BIN/" ./cmd/... ./tools/stunserver) || exit 1
  BUILT="$BIN"
  trap 'rm -f "$BUILT/relviad" "$BUILT/relvia" "$BUILT/stunserver"; rmdir "$BUILT"' EXIT
fi
BIN="$(native "$BIN")"
IMG=relvia-nat
docker build -q -t $IMG "$(native "$HERE")" >/dev/null || exit 1
cleanup() {
  docker rm -f rlv-a rlv-b rlv-c rlv-r1 rlv-r2 rlv-stun >/dev/null 2>&1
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
    if [ '${7:-}' ]; then
      iptables -t nat -A PREROUTING -i \$WAN -p udp --dport 47530 -j DNAT --to-destination ${7:-}:47530
      iptables -A FORWARD -i \$WAN -p udp -d ${7:-} --dport 47530 -j ACCEPT
    fi
    iptables -A FORWARD -i \$WAN -m conntrack --ctstate ESTABLISHED,RELATED -j ACCEPT
    iptables -A FORWARD -i \$WAN -j DROP
    # Unsolicited packets to the router itself are dropped too, as real
    # routers do. Accepted, each would leave a conntrack entry that keeps its
    # port pair from being used for a mapping, so a friend that keeps
    # dialing C's port before C dials back pushes C's mapping elsewhere and
    # makes the hole punch fail.
    iptables -A INPUT -i \$WAN -m conntrack --ctstate ESTABLISHED,RELATED -j ACCEPT
    iptables -A INPUT -i \$WAN -j DROP
    ${NETEM:+tc qdisc add dev \$WAN root netem delay $NETEM}"
}
router rlv-r1 5.5.5.11 rlv-lan1 10.1.0.254 10.1.0.0/24 "${UPNP:+upnp}" ${FORWARD:+10.1.0.10}
router rlv-r2 5.5.5.12 rlv-lan2 10.2.0.254 10.2.0.0/24

# A STUN server on the internet, answering on two ports: a NAT that picks a
# new port per destination shows each a different one.
docker run -d --name rlv-stun --hostname stun -v "$BIN:/opt/relvia:ro" --network rlv-wan --ip 5.5.5.20 \
  $IMG /opt/relvia/stunserver :3478 :3479 >/dev/null

peer() { # name net ip gateway [extra [peer] line]
  docker run -d --name $1 --hostname $1 --cap-add NET_ADMIN -e RELVIA_HOME=/data \
    -v "$BIN:/opt/relvia:ro" --network $2 --ip $3 $IMG \
    sh -c "${4:+ip route replace default via $4;}
      mkdir -p /data && printf '[peer]\nstun_servers = [\"5.5.5.20:3478\", \"5.5.5.20:3479\"]\n${5:-}\n' > /data/config.toml
      exec /opt/relvia/relviad" >/dev/null
}
NOSTUN=; [ "${INTRO:-}" ] && NOSTUN="stun = false"
peer rlv-a rlv-lan1 10.1.0.10 10.1.0.254 "$NOSTUN"
peer rlv-b rlv-wan 5.5.5.10 ""
peer rlv-c rlv-lan2 10.2.0.10 10.2.0.254 "$NOSTUN"
BN=${BNETEM:-${NETEM:-}}; [ -z "$BN" ] || docker exec rlv-b tc qdisc add dev eth0 root netem delay $BN

r() { docker exec $1 /opt/relvia/relvia "${@:2}"; }
for n in a b c; do
  for i in $(seq 1 50); do r rlv-$n status >/dev/null 2>&1 && break; sleep 0.2; done
done
r rlv-a name Alice >/dev/null; r rlv-b name Bob >/dev/null; r rlv-c name Carol >/dev/null
if [ "${DEBUG:-}" ]; then for n in a b c; do r rlv-$n log level debug >/dev/null; done; fi

# Before any friend: STUN alone tells A its class (and, with a forwarded
# port, puts the public address in its friend code).
want=nat; [ -n "$RANDOM_NAT" ] && want=symmetric; [ "${UPNP:-}" ] && want=mapped
stun_ok=1
[ "${INTRO:-}" ] && want=unknown # no STUN: nothing tells A its class before a friend
for i in $(seq 1 30); do
  r rlv-a net status --json | grep -q "\"class\": \"$want\"" && stun_ok=0 && break
  sleep 0.5
done
if [ "${FORWARD:-}" ] && ! r rlv-a net status | grep "^Friend code addresses:" | grep -q '5\.5\.5\.11:47530'; then
  stun_ok=1
fi
echo "== A before any friend (STUN only, want $want): $([ $stun_ok = 0 ] && echo ok || echo WRONG)"
r rlv-a net status | grep -E "^(Reachability|Seen at|STUN|Friend code)|^ +[0-9].* by "
if [ "${STUNONLY:-}" ]; then
  [ "${KEEP:-}" ] || cleanup
  [ $stun_ok = 0 ] && echo "PASS: STUN" || echo "FAIL: STUN"
  exit $stun_ok
fi

if [ "${UPNP:-}${FORWARD:-}" ]; then
  # Only the router's port mapping or forwarding may help: no introductions.
  for n in a b c; do r rlv-$n net set --intros off >/dev/null; done
fi
if [ "${UPNP:-}" ]; then
  for i in $(seq 1 30); do r rlv-a net status | grep -q "^Port mapping: *mapped" && break; sleep 1; done
  echo "== A's port mapping after ${i}s"; r rlv-a net status | grep -A1 "Port mapping\|Friend code"
fi
if [ "${RELAY:-}" ]; then
  r rlv-b net set --relay on ${RELAYLIMIT:+--relay-limit $RELAYLIMIT} >/dev/null
fi
A=$(r rlv-a code); B=$(r rlv-b code); C=$(r rlv-c code)
echo "== no direct path: A -> C's LAN address"
docker exec rlv-a sh -c 'timeout 2 ping -c1 -W1 10.2.0.10 >/dev/null && echo REACHABLE || echo unreachable'
if [ "${INTRODUCE:-}" ]; then
  echo "== A and C don't know each other"
elif [ "${REQUEST:-}" ]; then
  echo "== only A adds C (C hasn't added A, and A's request can't reach C)"
  r rlv-a friends add --nickname Carol "$C" >/dev/null
else
  echo "== A and C add each other first, without Bob"
  r rlv-a friends add --nickname Carol "$C" >/dev/null
  r rlv-c friends add --nickname Alice "$A" >/dev/null
fi
sleep 8
r rlv-a friends
echo "== now both befriend Bob"
r rlv-b friends add --nickname Alice "$A" >/dev/null
r rlv-b friends add --nickname Carol "$C" >/dev/null
r rlv-a friends add --nickname Bob "$B" >/dev/null
r rlv-c friends add --nickname Bob "$B" >/dev/null
req_ok=0
if [ "${INTRODUCE:-}" ]; then
  for i in $(seq 1 60); do
    [ "$(r rlv-b friends | grep -cw online)" = 2 ] && break
    sleep 1
  done
  echo "== B introduces A to C"
  r rlv-b friends introduce "$(r rlv-a id | awk '/^Fingerprint:/ {print $2}')" --to all --note "You both climb"
  r rlv-a friends suggestions
  r rlv-a friends suggestions accept --message "Hi, it's Alice" all
  for i in $(seq 1 ${WAIT:-120}); do
    r rlv-c friends requests 2>/dev/null | grep -q "introduced by Bob" && break
    sleep 1
  done
  echo "== C's friend requests after ${i}s"; r rlv-c friends requests
  if ! r rlv-c friends requests | grep -q "Alice writes: Hi, it's Alice"; then
    echo "FAIL: A's request didn't reach C with its message"; req_ok=1
  fi
  r rlv-c friends accept "$(r rlv-a id | awk '/^Fingerprint:/ {print $2}')"
fi
if [ "${REQUEST:-}" ]; then
  for i in $(seq 1 ${WAIT:-120}); do
    r rlv-c friends requests 2>/dev/null | grep -q "via Bob" && break
    sleep 1
  done
  echo "== C's friend requests after ${i}s"; r rlv-c friends requests
  echo "--- a"; r rlv-a friends
  if ! r rlv-c friends requests | grep -q "via Bob"; then
    echo "FAIL: A's request didn't reach C through Bob"; req_ok=1
  elif ! r rlv-a friends | grep Carol | grep -q "sent through Bob"; then
    echo "FAIL: A doesn't show its request as sent through Bob"; req_ok=1
  fi
  fp=$(r rlv-c friends requests | awk '/via Bob/ {print $1}')
  [ -n "$fp" ] && r rlv-c friends accept "$fp"
fi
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
if [ "${INTRO:-}" ] && [ $ok = 0 ] && ! r rlv-a friends | grep Carol | grep -q "introduced by Bob"; then
  echo "FAIL: A and C connected, but not through Bob's introduction"; ok=1
fi
if [ "${RELAY:-}" ] && [ $ok = 0 ]; then
  if ! r rlv-a friends | grep Carol | grep -q "relayed by Bob"; then
    echo "FAIL: A and C connected, but not through Bob's relay"; ok=1
  else
    echo "== C shares a file; A downloads it through the relay"
    docker exec rlv-c sh -c 'mkdir -p /data/share && head -c 16777216 /dev/urandom > /data/share/file.bin'
    r rlv-c shares add --name Stuff /data/share >/dev/null
    docker exec rlv-a mkdir -p /data/dl
    for i in $(seq 1 60); do
      r rlv-a browse Carol Stuff 2>/dev/null | grep -q file.bin && break
      sleep 1
    done
    start=$(date +%s)
    r rlv-a get --to /data/dl Carol Stuff/file.bin
    want=$(docker exec rlv-c sha256sum /data/share/file.bin | cut -d' ' -f1)
    got=
    for i in $(seq 1 ${WAIT:-120}); do
      got=$(docker exec rlv-a sh -c 'sha256sum /data/dl/file.bin 2>/dev/null' | cut -d' ' -f1)
      [ "$got" = "$want" ] && break
      sleep 1
    done
    echo "--- a downloads"; r rlv-a downloads
    echo "--- b net status (relay)"; r rlv-b net status | grep -A3 "^Relay"
    if [ "$got" = "$want" ]; then
      echo "== 16 MiB downloaded through the relay in $(( $(date +%s) - start ))s, checksum ok"
    else
      echo "FAIL: the download through the relay didn't finish intact"; ok=1
    fi
  fi
fi
[ $req_ok = 0 ] || ok=1
[ "${KEEP:-}" ] || cleanup
[ $ok = 0 ] && echo "PASS: A and C connected" || echo "FAIL: A and C didn't connect"
[ $stun_ok = 0 ] || { echo "FAIL: STUN didn't give A's class before any friend"; ok=1; }
exit $ok
