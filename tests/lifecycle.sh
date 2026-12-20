#!/bin/sh
# Run from repo root with sh tests/lifecycle.sh. Network commands are stubs.
set -e
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
export WS_TEST_DIR="$tmp"
sed -e '/^case "\$1" in/,$d' -e 's|^DATA_DIR=.*|DATA_DIR="$WS_TEST_DIR"|' module/bin/warp-split.sh > "$tmp/functions.sh"
grep -q '^apply_rules_internal()' "$tmp/functions.sh"
set +e
. "$tmp/functions.sh"
# Test definitions are sourced with an isolated DATA_DIR and no real network writes.
# Upgrade from v0.4 without new mode flags.
printf '%s\n' 'CN_DNS="9.9.9.9:53"' > "$CONF_FILE"
load_conf
[ "$AUTO_DIRECT:$AUTO_PROXY" = "0:1" ] || exit 1
printf '%s\n' 'AUTO_DIRECT=1' 'AUTO_PROXY=0' > "$CONF_FILE"
load_conf
[ "$AUTO_DIRECT:$AUTO_PROXY" = "1:0" ] || exit 1
rm -f "$CONF_FILE"
echo 'PASS DNS migration and explicit overrides'
fail() { echo "FAIL: $*" >&2; exit 1; }
TRACE="$DATA_DIR/trace"
pidof() { :; }
(
    VERSION=v0.5.1
    control() { echo "$reply"; }
    reply='{"pid":123,"version":"v0.5.1","uptime":0}'
    ready_core 123 || fail "correct core rejected"
    ready_core 12 && fail "pid prefix"
    reply='{"version":"v0.5.0","pid":123,"uptime":30}'
    ready_core 123 && fail "stale version"
    reply='{"version":"v0.5.1","pid":123,"uptime":0}'
    ready_core 123 || fail "current version"
    reply='{"udp":{"active":0},"version":"v0.5.1","uptime":1,"rss":43696128,"pid":1636}'
    ready_core 1636 || fail "real snapshot with pid last"
    ready_core 163 && fail "pid suffix truncated"
    ready_core 16360 && fail "pid suffix extended"
    daemon_alive() { [ "$1" = 42 ]; }
    kill() { echo "$*" >> "$TRACE"; }
    cleanup() { :; }
    echo 42 > "$PID_FILE"
    echo "42 v0.5.1" > "$DAEMON_ID"
    register_daemon && fail "duplicate daemon"
    [ ! -s "$TRACE" ] || fail "killed current daemon"
    echo "42 v0.5.0" > "$DAEMON_ID"
    register_daemon || fail "no takeover"
    grep -qx 42 "$TRACE" || fail "wrong takeover"
    rm -f "$TRACE" "$PID_FILE" "$DAEMON_ID"
) || exit 1
echo 'PASS core PID, version, daemon handover'
(
    pidof() { echo '42 43 44'; }
    owned_core() { [ "$1" = 42 ] && [ ! -s "$TRACE" ]; }
    kill() { echo "$1" >> "$TRACE"; }
    echo 43 > "$CORE_PID_FILE"
    stop_core && stop_orphans || fail "orphan cleanup"
    [ "$(cat "$TRACE")" = 42 ] || fail "foreign PID signalled"
    rm -f "$TRACE"
) || exit 1
echo 'PASS stale pid file and scoped orphan recovery'

ip() {
    case "$*" in
        "link show tun0") echo 'tun0: <UP,LOWER_UP>' ;;
        "link show wlan0") echo 'wlan0: <UP,LOWER_UP>' ;;
        "route show table all") echo "default dev tun0 table $table"; echo "default dev rmnet_data1 table 1017"; echo "default dev rmnet_data2 table 1018"; echo "default dev wlan0 table 1024" ;;
        "-6 route show table "*) echo "default dev tun0" ;;
        *) echo "ip $*" >> "$TRACE" ;;
    esac
}
cmd() {
    echo 'package:com.android.chrome uid:10370'
    echo 'package:com.cloudflare.cloudflareoneagent uid:10340'
    echo 'package:com.android.vending uid:10114,1010114'
}
active=102
sim=2
settings() { echo "$sim"; }
dumpsys() {
    echo "Active default network: $active"
    echo "NetworkAgentInfo{network{128} ni{MOBILE[NR] CONNECTED extra: ctnet} lp{{InterfaceName: rmnet_data1 LinkAddresses: []}} SubscriptionIds: {1}}"
    echo "NetworkAgentInfo{network{127} ni{MOBILE[NR] CONNECTED extra: internet} lp{{InterfaceName: rmnet_data2 LinkAddresses: []}} SubscriptionIds: {2}}"
    echo "NetworkAgentInfo{network{102} ni{WIFI CONNECTED extra: } lp{{InterfaceName: wlan0 LinkAddresses: []}}}"
    [ "$mock_pkg" != none ] || return 0
    echo "NetworkAgentInfo{network{104} ni{VPN CONNECTED extra: VPN:$mock_pkg} lp{{InterfaceName: $iface LinkAddresses: []}} OwnerUid: $uid }"
    if [ "$multi" = 1 ]; then echo 'NetworkAgentInfo{ni{VPN CONNECTED extra: VPN:other}'; fi
}
ipt() { echo "ipt $*" >> "$TRACE"; }
ip6t() { echo "ip6t $*" >> "$TRACE"; }
ip6tables() { :; }
control() { [ "$1" = dns-ready ] || fail unexpected-control; }
start_core() { echo core-start >> "$TRACE"; }
stop_core() { echo core-stop >> "$TRACE"; }
is_core_running() { return 0; }
load_conf() {
    ENABLED=1
    FIX_GOOGLE_PLAY=1
    PLAY_STORE_PKG=com.android.vending
    VPN_IFACE=tun0
    MODE=$mode
    DNS_PORT=1053
    TPROXY_PORT=7894
}
no_state() { [ ! -e "$STATE_FILE" ] && [ ! -e "$RULES" ] || fail "leftover state"; }
check_lock() {
    if flock -n 0 < "$LOCK_FILE"; then fail "concurrent lock"; fi
    return 0
}
with_lock check_lock || fail "lock"
with_lock check_lock || fail "release"
# Reproduce abrupt exit while holding the lock, without killing a real daemon.
sh -c 'flock -n 0 || exit 1; echo ok > "$1"; while :; do sleep 1 </dev/null; done' sh "$TRACE" 0<>"$LOCK_FILE" &
holder=$!
i=0
while [ ! -s "$TRACE" ] && [ "$i" -lt 30 ]; do sleep 0.1; i=$((i+1)); done
[ -s "$TRACE" ] || fail "holder did not start"
kill -9 "$holder" || fail kill
wait "$holder" 2>/dev/null || :
with_lock check_lock || fail "SIGKILL recovery"
echo 'PASS SIGKILL recovery'
mkdir "$DATA_DIR/.lock" || fail mkdir
with_lock register_daemon || fail daemon
[ ! -d "$DATA_DIR/.lock" ] || fail "old lock"
: > "$TRACE"
table=1083
iface=tun0
uid=10340
multi=0
mode=bypass_cn
for mock_pkg in none com.other.vpn com.cloudflare.cloudflareoneagent.fake; do
    apply_once force || fail "$mock_pkg"
    no_state
done
mock_pkg=$CF_PACKAGE
uid=10040
apply_once auto
no_state
uid=10340
multi=1
apply_once auto
no_state
multi=0
iface=tun2
apply_once auto
no_state
iface=tun0
[ ! -s "$TRACE" ] || fail "idle touched network"
apply_once auto || fail "connect"
grep -q 'rule add pref 10000 uidrange 10114-10114 lookup 1083' "$TRACE" || fail play
grep -q 'core-start' "$TRACE" || fail core
grep -q 'WARP_SPLIT_OUT' "$TRACE" || fail firewall
apply_once auto
[ "$(grep -c core-start "$TRACE")" = 1 ] || fail "unstable"
grep -q 'OUTPUT 1 .*WARP_SPLIT_QUIC' "$TRACE" && fail "disabled QUIC"
QUIC_COMPAT=1
apply_once auto || fail compat
apply_once auto || fail idempotent
[ "$(grep -c 'OUTPUT 1 .*--dport 443 -j WARP_SPLIT_QUIC' "$TRACE")" = 2 ] || fail "dual-stack compat"
[ "$(grep -c 'WARP_SPLIT_QUIC -m owner --uid-owner 10370 -j REJECT' "$TRACE")" = 2 ] || fail "Chrome owner"
[ "$(grep -c core-start "$TRACE")" = 1 ] || fail "compat restarted core"
mock_pkg=com.other.vpn
apply_once auto
[ ! -f "$QUIC_STATE" ] || fail "compat leaked"
QUIC_COMPAT=0
echo "PASS QUIC default, Chrome fallback, VPN cleanup"
no_state
grep -q 'ip -6 rule del pref 10000 uidrange 10114-10114 lookup 1083' "$TRACE" || fail "IPv6 cleanup"
grep -q 'ip -4 rule del pref 10000 uidrange 10114-10114 lookup 1083' "$TRACE" || fail "IPv4 cleanup"
grep -q 'route flush\|rule del pref [0-9]*$' "$TRACE" && fail "broad delete"
[ "$(tail -1 "$TRACE")" = core-stop ] || fail "core not stopped"
mock_pkg=$CF_PACKAGE
table=1094
mode=global
apply_once auto || fail "reconnect"
grep -q '10114-10114 lookup 1094' "$TRACE" || fail "new table"
[ "$(grep -c core-start "$TRACE")" = 1 ] || fail "global started core"
mock_pkg=none
apply_once auto
no_state
echo 'PASS lock, stale directory, disconnected, foreign/similar/ambiguous VPN, UID, interface, bypass, global, reconnect, scoped cleanup'

mock_pkg=$CF_PACKAGE
mode=bypass_cn
active=127
apply_once auto
grep -q '9901 fwmark .* lookup 1018' "$RULES" || fail 'second SIM'
grep -q 'sim-2$' "$STATE_FILE" || fail 'SIM2 profile'
active=128
apply_once auto
if grep -q '9901 fwmark' "$RULES"; then fail 'handoff mismatch'; fi
sim=1
apply_once auto
grep -q '9901 fwmark .* lookup 1017' "$RULES" || fail 'first SIM'
grep -q 'sim-1$' "$STATE_FILE" || fail 'SIM1 profile'
active=102
apply_once auto
grep -q '9901 fwmark .* lookup 1024' "$RULES" || fail 'wifi recovery'
configure_core() { echo "config $1" >> "$TRACE"; }
before=$(grep -c core-start "$TRACE")
CUSTOM_DIRECT_DOMAINS=example.org
apply_once auto || fail 'domain reload'
CN_DNS=119.29.29.29:53
apply_once auto || fail 'dns reload'
ACCESS_LOG=0
apply_once auto || fail 'privacy reload'
apply_once auto
[ "$(grep -c 'config configure' "$TRACE")" = 3 ] || fail 'reload dispatch'
[ "$(grep -c core-start "$TRACE")" = "$before" ] || fail 'restarted on config'
echo "PASS hot configuration changes without core restart"
active=333
apply_once auto
if grep -q '9901 fwmark' "$RULES"; then fail 'unknown active net'; fi
echo "PASS dual SIM, reversed route order, mismatch, Wi-Fi recovery, missing network"
