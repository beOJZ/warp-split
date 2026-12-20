#!/system/bin/sh
export PATH="/data/adb/ksu/bin:/data/adb/ap/bin:/system/bin:/vendor/bin:$PATH"

MODDIR="${0%/*}/.."
MODDIR_ABS="$(readlink -f "$MODDIR")"
CORE_BIN="$MODDIR/bin/warp-split-core"
DATA_DIR="/data/adb/warp_split"
GEO_DIR="$DATA_DIR/data"
CONF_FILE="$DATA_DIR/warp_split.conf"
PID_FILE="$DATA_DIR/daemon.pid"
DAEMON_ID="$DATA_DIR/daemon.identity"
QUIC_STATE="$DATA_DIR/chrome.compat"
CORE_PID_FILE="$DATA_DIR/core.pid"
LOG_FILE="$DATA_DIR/warp_split.log"
CORE_LOG_FILE="$DATA_DIR/core.log"
STATE_FILE="$DATA_DIR/last_state"
LOCK_FILE="$DATA_DIR/operation.lock"
RULES="$DATA_DIR/owned.rules.$(cat /proc/sys/kernel/random/boot_id)"
CF_PACKAGE=com.cloudflare.cloudflareoneagent
umask 077
VERSION=$(sed -n 's/^version=//p' "$MODDIR/module.prop" 2>/dev/null)
SOCKET="$DATA_DIR/run/core.sock"
POLICY_FILE="$DATA_DIR/applied.policy"
GEO_LOCK="$DATA_DIR/geo-update.lock"

# 固定路由优先级（高于 Android VPN 的 13000）
PREF_TPROXY=9900
PREF_DIRECT_MARK=9901
PREF_PROXY_MARK=9902
PREF_PLAY_FIX=10000

TABLE_TPROXY=100
MARK_TPROXY="0x10000000/0xff000000"
MARK_DIRECT="0x20000000/0xff000000"
MARK_PROXY="0x30000000/0xff000000"
MARK_BYPASS="0x40000000/0xff000000"

mkdir -p "$DATA_DIR" "$GEO_DIR"

ipt() {
    iptables -w 2 "$@"
}

ip6t() {
    ip6tables -w 2 "$@"
}

log() {
    local ts
    ts="$(date '+%Y-%m-%d %H:%M:%S')"
    echo "[$ts] $*" >> "$LOG_FILE"
    if [ -f "$LOG_FILE" ] && [ "$(wc -l < "$LOG_FILE")" -gt 300 ]; then
        tail -n 150 "$LOG_FILE" > "${LOG_FILE}.tmp" && mv -f "${LOG_FILE}.tmp" "$LOG_FILE"
    fi
}

# mksh closes nonstandard FDs on exec. Use stdin for this call only.
# The kernel releases the lock even after SIGKILL. Never unlink its inode.
locked_call() {
    local retry=0
    while ! flock -n 0 2>/dev/null; do
        retry=$((retry + 1))
        if [ "$retry" -ge 40 ]; then
            log "操作锁超时，请检查 flock 和正在运行的任务：$1"
            return 1
        fi
        sleep 0.1
    done
    "$@" </dev/null
}

with_lock() {
    locked_call "$@" 0<>"$LOCK_FILE"
}

daemon_alive() {
    case "$1" in ''|*[!0-9]*) return 1;; esac
    [ -r "/proc/$1/cmdline" ] || return 1
    local args
    args="$(tr '\000' ' ' < "/proc/$1/cmdline" 2>/dev/null)"
    case "$args" in
        "$MODDIR_ABS/bin/warp-split.sh daemon "|"/system/bin/sh $MODDIR_ABS/bin/warp-split.sh daemon "|"sh $MODDIR_ABS/bin/warp-split.sh daemon ") return 0;;
        *) return 1;;
    esac
}

load_conf() {
    AUTO_DIRECT=""
    AUTO_PROXY=""
    QUIC_COMPAT=0
    ACCESS_LOG=1
    ENABLED=1
    MODE="bypass_cn"
    FIX_GOOGLE_PLAY=1
    PLAY_STORE_PKG="com.android.vending"
    POLL_INTERVAL=3
    VPN_IFACE="tun0"
    TPROXY_PORT=7894
    DNS_PORT=1053
    CN_DNS="223.5.5.5:53,119.29.29.29:53"
    PROXY_DNS="1.1.1.1:53,8.8.8.8:53"
    CUSTOM_DIRECT_DOMAINS=""
    CUSTOM_PROXY_DOMAINS=""

    if [ ! -f "$CONF_FILE" ] && [ -f "$MODDIR/config/warp_split.conf" ]; then
        cp -f "$MODDIR/config/warp_split.conf" "$CONF_FILE"
    fi
    [ -f "$CONF_FILE" ] && . "$CONF_FILE"
    # Preserve explicit ordering on upgrades with custom DNS lists.
    if [ -z "$AUTO_DIRECT" ] && [ "$CN_DNS" = "223.5.5.5:53,119.29.29.29:53" ]; then AUTO_DIRECT=1; fi
    if [ -z "$AUTO_PROXY" ] && [ "$PROXY_DNS" = "1.1.1.1:53,8.8.8.8:53" ]; then AUTO_PROXY=1; fi
    [ "$AUTO_DIRECT" = 1 ] || AUTO_DIRECT=0
    [ "$AUTO_PROXY" = 1 ] || AUTO_PROXY=0
    [ "$QUIC_COMPAT" = 1 ] || QUIC_COMPAT=0
    case "$ACCESS_LOG" in 1) ;; *) ACCESS_LOG=0;; esac
}

get_pkg_uids() {
    local pkg="$1"
    cmd package list packages -U "$pkg" 2>/dev/null | awk -v p="package:${pkg}" '
        $1 == p {
            sub(/^uid:/, "", $2)
            gsub(/,/, " ", $2)
            print $2
        }
    '
}

# 动态获取 Cloudflare One 自身所有 UID，防止外层隧道流量回环
get_cf_uids() {
    cmd package list packages -U 2>/dev/null | awk '
        $1 ~ /^package:com\.cloudflare\./ {
            sub(/^uid:/, "", $2)
            gsub(/,/, " ", $2)
            print $2
        }
    '
}

# Require a unique connected VPN, exact app, interface and package UID.
# A different app may immediately reuse tun0 after a disconnect.
network_info() {
    if [ -n "$snapshot" ]; then printf '%s\n' "$snapshot"; else dumpsys connectivity 2>/dev/null; fi
}

capture_network() {
    dumpsys connectivity 2>/dev/null | grep -E 'Active default network:|NetworkAgentInfo.*ni\{(MOBILE|VPN|WIFI|ETHERNET)'
}

cf_network() {
    local owner
    owner=$(network_info | awk -v dev="$VPN_IFACE" -v pkg="$CF_PACKAGE" '
        /NetworkAgentInfo.*ni\{VPN CONNECTED/ {
            count++
            if (!index($0, "extra: VPN:" pkg "}") || !index($0, "InterfaceName: " dev " ")) next
            if (!match($0, /OwnerUid: [0-9]+/)) next
            uid=substr($0, RSTART+10, RLENGTH-10)
        }
        END { if (count == 1 && uid != "") print uid }
    ')
    [ -n "$owner" ] || return 1
    get_pkg_uids "$CF_PACKAGE" | tr ' ' '\n' | grep -qx "$owner"
}

# Store numeric table IDs so cleanup still works after an interface disappears.
table_id() {
    case "$1" in
        '') return 1 ;;
        *[!0-9]*) awk -v n="$1" '$2 == n && $1 ~ /^[0-9]+$/ {print $1;exit}' /data/misc/net/rt_tables ;;
        *) echo "$1" ;;
    esac
}

get_vpn_table() {
    local tbl
    ip link show "$VPN_IFACE" 2>/dev/null | grep -q "UP" || return 1
    cf_network || return 1
    tbl=$(ip route show table all 2>/dev/null | awk -v dev="$VPN_IFACE" '
        $1 == "default" && $2 == "dev" && $3 == dev {
            for (i=4; i<=NF; i++) if ($i=="table") {print $(i+1); exit}
        }')
    table_id "$tbl"
}

# Match the exact active physical network. Never take the first rmnet route.
# During a SIM handoff, leave traffic in Cloudflare until Android agrees.
get_direct_table() {
    local info dev sub kind expected tbl format="$1" profile=unknown fingerprint netid
    info=$(network_info | awk '
        /Active default network:/ { active=$NF }
        /NetworkAgentInfo.*ni\{(MOBILE|WIFI|ETHERNET)[^}]* CONNECTED/ {
            if (!match($0,/network\{[0-9]+\}/)) next
            n=substr($0,RSTART+8,RLENGTH-9)
            if (!match($0,/InterfaceName: [[:alnum:]_.-]+/)) next
            dev[n]=substr($0,RSTART+15,RLENGTH-15)
            kind[n]=($0 ~ /ni\{MOBILE/) ? "mobile" : (($0 ~ /ni\{WIFI/) ? "wifi" : "physical")
            if (match($0,/SubscriptionIds: \{[0-9]+\}/)) {
                val=substr($0,RSTART,RLENGTH)
                gsub(/[^0-9]/,"",val)
                subid[n]=val
            }
        }
        END { if (active in dev) print dev[active],kind[active],active,subid[active] }
    ')
    [ -n "$info" ] || return 1
    set -- $info
    dev="$1"; kind="$2"; netid="$3"; sub="$4"
    case "$dev" in ""|lo|tun*|dummy*|"$VPN_IFACE") return 1;; esac
    if [ "$kind" = mobile ]; then
        expected=$(settings get global multi_sim_data_call 2>/dev/null)
        case "$expected" in
            ""|null|-1) ;; # Some single-SIM devices expose only the network ID.
            *[!0-9]*) return 1 ;;
            *) [ "$expected" = "$sub" ] || return 1 ;;
        esac
    fi
    tbl=$(ip route show table all 2>/dev/null | awk -v target="$dev" '
        $1=="default" {
            d=""; t=""
            for (i=2;i<=NF;i++) {
                if ($i=="dev") d=$(i+1)
                if ($i=="table") t=$(i+1)
            }
            if (d==target && t!="" && t!="main" && t!="local") {print t;exit}
        }')
    [ -n "$tbl" ] || return 1
    tbl="$(table_id "$tbl")"
    [ -n "$tbl" ] || return 1
    if [ "$format" = profile ]; then
        if [ "$kind" = mobile ] && [ -n "$sub" ]; then
            profile="sim-$sub"
        elif [ "$kind" = wifi ]; then
            # Only pass the digest to the core. Never store or log the SSID.
            fingerprint=$(network_info | awk -v n="$netid" '
                index($0,"network{" n "}") && /ni\{WIFI/ && match($0,/SSID: "[^"]+"/){
                    v=substr($0,RSTART,RLENGTH)
                    if (v !~ /unknown ssid/) print v
                    exit
                }')
            profile="session-$netid"
            if [ -n "$fingerprint" ]; then
                fingerprint=$(printf '%s' "$fingerprint" | sha256sum | cut -c1-16)
                [ -n "$fingerprint" ] && profile="wifi-$fingerprint"
            fi
        fi
        printf '%s %s\n' "$tbl" "$profile"
    else
        echo "$tbl"
    fi
}

clear_compat() {
    local tool
    for tool in ipt ip6t; do
        "$tool" -t filter -D OUTPUT -m mark --mark "$MARK_TPROXY" -p udp --dport 443 -j WARP_SPLIT_QUIC 2>/dev/null
        "$tool" -t filter -F WARP_SPLIT_QUIC 2>/dev/null
        "$tool" -t filter -X WARP_SPLIT_QUIC 2>/dev/null
    done
    rm -f "$QUIC_STATE"
}

# Only Chrome datagrams already selected for TPROXY, never the outer tunnel.
install_compat() {
    local tool="$1" uid
    "$tool" -t filter -N WARP_SPLIT_QUIC || return 1
    for uid in $2; do
        case "$uid" in ''|*[!0-9]*) return 1;; esac
        "$tool" -t filter -A WARP_SPLIT_QUIC -m owner --uid-owner "$uid" -j REJECT || return 1
    done
    "$tool" -t filter -I OUTPUT 1 -m mark --mark "$MARK_TPROXY" -p udp --dport 443 -j WARP_SPLIT_QUIC
}

sync_compat() {
    local uids
    if [ "$QUIC_COMPAT" != 1 ]; then
        [ ! -f "$QUIC_STATE" ] || clear_compat
        return 0
    fi
    [ ! -f "$QUIC_STATE" ] || return 0
    uids="$(get_pkg_uids com.android.chrome)"
    [ -n "$uids" ] || { log "未找到 Chrome，未启用兼容模式"; return 1; }
    if install_compat ipt "$uids" && install_compat ip6t "$uids" && echo 1 > "$QUIC_STATE"; then
        return 0
    fi
    clear_compat
    log "Chrome 兼容模式安装失败，已撤销"
    return 1
}

clear_iptables() {
    clear_compat
    # IPv4 mangle & nat
    ipt -t mangle -D PREROUTING -j WARP_SPLIT_PRE 2>/dev/null
    ipt -t mangle -D OUTPUT -j WARP_SPLIT_OUT 2>/dev/null
    ipt -t mangle -F WARP_SPLIT_PRE 2>/dev/null
    ipt -t mangle -X WARP_SPLIT_PRE 2>/dev/null
    ipt -t mangle -F WARP_SPLIT_OUT 2>/dev/null
    ipt -t mangle -X WARP_SPLIT_OUT 2>/dev/null

    ipt -t nat -D OUTPUT -j WARP_SPLIT_DNS 2>/dev/null
    ipt -t nat -F WARP_SPLIT_DNS 2>/dev/null
    ipt -t nat -X WARP_SPLIT_DNS 2>/dev/null

    # IPv6 mangle, nat & filter
    ip6t -t mangle -D PREROUTING -j WARP_SPLIT_PRE6 2>/dev/null
    ip6t -t mangle -D OUTPUT -j WARP_SPLIT_OUT6 2>/dev/null
    ip6t -t mangle -F WARP_SPLIT_PRE6 2>/dev/null
    ip6t -t mangle -X WARP_SPLIT_PRE6 2>/dev/null
    ip6t -t mangle -F WARP_SPLIT_OUT6 2>/dev/null
    ip6t -t mangle -X WARP_SPLIT_OUT6 2>/dev/null

    ip6t -t nat -D OUTPUT -j WARP_SPLIT_DNS6 2>/dev/null
    ip6t -t nat -F WARP_SPLIT_DNS6 2>/dev/null
    ip6t -t nat -X WARP_SPLIT_DNS6 2>/dev/null

    ip6t -t filter -D OUTPUT -j WARP_SPLIT_DNS6_BLK 2>/dev/null
    ip6t -t filter -F WARP_SPLIT_DNS6_BLK 2>/dev/null
    ip6t -t filter -X WARP_SPLIT_DNS6_BLK 2>/dev/null
}

# Only remove exact entries successfully added during this boot.
add_owned() {
    local family="$1" kind="$2"
    shift 2
    if ip "$family" "$kind" add "$@"; then
        echo "$family $kind $*" >> "$RULES" || {
            ip "$family" "$kind" del "$@"
            return 1
        }
    else
        log "规则添加失败: $family $kind $*"
        return 1
    fi
}

clear_ip_rules() {
    [ -f "$RULES" ] || return 0
    local family kind args
    while read -r family kind args; do
        case "$family:$kind" in -4:rule|-6:rule|-4:route|-6:route) ;; *) continue ;; esac
        # Arguments are numeric route selectors written by add_owned.
        ip "$family" "$kind" del $args 2>/dev/null
    done < "$RULES"
    rm -f "$RULES"
}

# A module update can unlink the old executable, or lose core.pid after
# a failed start. Never signal a process based on a port or PID alone.
owned_core() {
    local exe
    case "$1" in ''|0|1|*[!0-9]*) return 1;; esac
    exe="$(readlink "/proc/$1/exe" 2>/dev/null)" || return 1
    case "$exe" in "$MODDIR_ABS/bin/warp-split-core"|"$MODDIR_ABS/bin/warp-split-core (deleted)") ;; *) return 1;; esac
    tr '\000' '\n' < "/proc/$1/cmdline" 2>/dev/null | grep -Fxq -- '-tproxy-port'
}

stop_owned_core() {
    local i=0
    owned_core "$1" || return 0
    kill "$1" 2>/dev/null
    while owned_core "$1"; do
        i=$((i+1))
        if [ "$i" = 15 ]; then kill -9 "$1" 2>/dev/null; fi
        [ "$i" -lt 25 ] || { log "旧核心未能退出 PID=$1"; return 1; }
        sleep 0.1
    done
}

stop_core() {
    if [ -f "$CORE_PID_FILE" ]; then
        stop_owned_core "$(cat "$CORE_PID_FILE")" || return 1
        rm -f "$CORE_PID_FILE"
    fi
}

stop_orphans() {
    local candidate
    for candidate in $(pidof warp-split-core 2>/dev/null); do
        stop_owned_core "$candidate" || return 1
    done
}

is_core_running() {
    [ -f "$CORE_PID_FILE" ] && owned_core "$(cat "$CORE_PID_FILE")"
}

ready_core() {
    local info
    info="$(control status 2>/dev/null)" || return 1
    # The Go encoder currently emits pid last. Normalize the closing
    # brace to a delimiter, matching the entire numeric value in any position.
    case "${info%\}}," in *\"pid\":${1},*) ;; *) return 1;; esac
    case "$info" in *\"version\":\"$VERSION\"*) return 0;; *) return 1;; esac
}

control() {
    "$CORE_BIN" -socket "$SOCKET" -ctl "$1"
}

configure_core() {
    "$CORE_BIN" -socket "$SOCKET" -ctl "$1" -logging="$ACCESS_LOG" \
        -auto-direct="$AUTO_DIRECT" -auto-proxy="$AUTO_PROXY" \
        -cn-dns "$CN_DNS" -proxy-dns "$PROXY_DNS" \
        -custom-direct "$CUSTOM_DIRECT_DOMAINS" -custom-proxy "$CUSTOM_PROXY_DOMAINS"
}

reload_geo() {
    is_core_running || return 0
    control reload-geo >/dev/null || return 1
    rm -f "$DATA_DIR/geo-warning"
}

start_core() {
    stop_core && stop_orphans || return 1
    if [ ! -x "$CORE_BIN" ]; then
        log "错误: 找不到可执行核心 $CORE_BIN，已跳过 TPROXY 拦截以防断网"
        return 1
    fi

    if [ -z "$VERSION" ] || [ "$("$CORE_BIN" -version 2>/dev/null)" != "$VERSION" ]; then
        log "模块与核心版本不匹配，请覆盖安装完整 ZIP 后重启"
        return 1
    fi

    # 补充默认数据库（如数据目录为空）
    for db in geoip.dat geosite.dat; do
        if [ ! -f "$GEO_DIR/$db" ] && [ -f "$MODDIR/data/$db" ]; then
            cp -f "$MODDIR/data/$db" "$GEO_DIR/$db"
        fi
    done

    nohup "$CORE_BIN" -network "$network_key" -socket "$SOCKET" -logging="$ACCESS_LOG" -mode "$MODE" \
        -tproxy-port "$TPROXY_PORT" -dns-port "$DNS_PORT" \
        -geoip "$GEO_DIR/geoip.dat" -geosite "$GEO_DIR/geosite.dat" \
        -auto-direct="$AUTO_DIRECT" -auto-proxy="$AUTO_PROXY" \
        -cn-dns "$CN_DNS" -proxy-dns "$PROXY_DNS" \
        -custom-direct "$CUSTOM_DIRECT_DOMAINS" -custom-proxy "$CUSTOM_PROXY_DOMAINS" \
        </dev/null > "$CORE_LOG_FILE" 2>&1 &

    local cpid=$!
    echo "$cpid" > "$CORE_PID_FILE" || { kill "$cpid"; return 1; }
    local tries=0
    while kill -0 "$cpid" 2>/dev/null && [ "$tries" -lt 50 ]; do
        if [ -S "$SOCKET" ] && ready_core "$cpid"; then break; fi
        tries=$((tries + 1))
        sleep 0.1
    done
    if [ "$tries" -ge 50 ] || ! kill -0 "$cpid" 2>/dev/null; then
        stop_core
        log "错误: warp-split-core 启动失败，请查看 $CORE_LOG_FILE"
        rm -f "$CORE_PID_FILE"
        return 1
    fi
    rm -f "$DATA_DIR/geo-warning"
    log "warp-split-core 已启动 (PID=$cpid, mode=$MODE)"
    return 0
}

apply_play_store_fix() {
    local vpn_tbl="$1"
    local uid count=0
    [ "$FIX_GOOGLE_PLAY" != "1" ] && return 0
    for uid in $(get_pkg_uids "$PLAY_STORE_PKG"); do
        add_owned -4 rule pref "$PREF_PLAY_FIX" uidrange "${uid}-${uid}" lookup "$vpn_tbl" 2>/dev/null || continue
        add_owned -6 rule pref "$PREF_PLAY_FIX" uidrange "${uid}-${uid}" lookup "$vpn_tbl" 2>/dev/null
        count=$((count + 1))
    done
    log "Google Play IPv4 规则已添加 (pref ${PREF_PLAY_FIX} -> ${vpn_tbl}, ${count} UID)"
}

apply_bypass_cn_rules() {
    local vpn_tbl="$1"
    local direct_tbl="$2"

    # 1. 配置本地回环路由表 100 及高比特 fwmark 策略路由
    add_owned -4 route local 0.0.0.0/0 dev lo table "$TABLE_TPROXY" 2>/dev/null
    add_owned -4 rule pref "$PREF_TPROXY" fwmark "$MARK_TPROXY" lookup "$TABLE_TPROXY" 2>/dev/null
    add_owned -4 rule pref "$PREF_DIRECT_MARK" fwmark "$MARK_DIRECT" lookup "$direct_tbl" 2>/dev/null
    add_owned -4 rule pref "$PREF_PROXY_MARK" fwmark "$MARK_PROXY" lookup "$vpn_tbl" 2>/dev/null

    local has_v6=0
    if command -v ip6tables >/dev/null 2>&1 && ip -6 route show table "$vpn_tbl" 2>/dev/null | grep -q "default"; then
        has_v6=1
        add_owned -6 route local ::/0 dev lo table "$TABLE_TPROXY" 2>/dev/null
        add_owned -6 rule pref "$PREF_TPROXY" fwmark "$MARK_TPROXY" lookup "$TABLE_TPROXY" 2>/dev/null
        add_owned -6 rule pref "$PREF_DIRECT_MARK" fwmark "$MARK_DIRECT" lookup "$direct_tbl" 2>/dev/null
        add_owned -6 rule pref "$PREF_PROXY_MARK" fwmark "$MARK_PROXY" lookup "$vpn_tbl" 2>/dev/null
    fi

    local cf_uids play_uids uid
    cf_uids="$(get_cf_uids)"
    play_uids="$(get_pkg_uids "$PLAY_STORE_PKG")"

    # 2. IPv4 Split DNS 重定向 (nat OUTPUT -> 127.0.0.1:DNS_PORT)
    ipt -t nat -N WARP_SPLIT_DNS 2>/dev/null
    ipt -t nat -F WARP_SPLIT_DNS
    ipt -t nat -A WARP_SPLIT_DNS -m mark --mark "$MARK_DIRECT" -j RETURN
    ipt -t nat -A WARP_SPLIT_DNS -m mark --mark "$MARK_PROXY" -j RETURN
    ipt -t nat -A WARP_SPLIT_DNS -m mark --mark "$MARK_BYPASS" -j RETURN
    for uid in $cf_uids; do
        ipt -t nat -A WARP_SPLIT_DNS -m owner --uid-owner "$uid" -j RETURN
    done
    # 放行 Android network_stack (UID 1073)，避免影响系统 VALIDATED 探测
    ipt -t nat -A WARP_SPLIT_DNS -m owner --uid-owner 1073 -j RETURN
    ipt -t nat -A WARP_SPLIT_DNS -p udp --dport 53 -j REDIRECT --to-ports "$DNS_PORT"
    ipt -t nat -A WARP_SPLIT_DNS -p tcp --dport 53 -j REDIRECT --to-ports "$DNS_PORT"
    ipt -t nat -I OUTPUT 1 -j WARP_SPLIT_DNS

    # 3. IPv4 mangle OUTPUT（标记流量到回环表 100）
    ipt -t mangle -N WARP_SPLIT_OUT 2>/dev/null
    ipt -t mangle -F WARP_SPLIT_OUT
    ipt -t mangle -A WARP_SPLIT_OUT -m mark --mark "$MARK_DIRECT" -j RETURN
    ipt -t mangle -A WARP_SPLIT_OUT -m mark --mark "$MARK_PROXY" -j RETURN
    ipt -t mangle -A WARP_SPLIT_OUT -m mark --mark "$MARK_BYPASS" -j RETURN
    # 放行本地发往本机地址的流量
    ipt -t mangle -A WARP_SPLIT_OUT -m addrtype --dst-type LOCAL -j RETURN 2>/dev/null
    # 放行 Cloudflare One 外层隧道与系统网络验证 UID
    for uid in $cf_uids; do
        ipt -t mangle -A WARP_SPLIT_OUT -m owner --uid-owner "$uid" -j RETURN
    done
    ipt -t mangle -A WARP_SPLIT_OUT -m owner --uid-owner 1073 -j RETURN
    # 放行 Google Play Store，保持 v0.1 原生 pref 10000 隧道修复不受干扰
    if [ "$FIX_GOOGLE_PLAY" = "1" ]; then
        for uid in $play_uids; do
            ipt -t mangle -A WARP_SPLIT_OUT -m owner --uid-owner "$uid" -j RETURN
        done
    fi
    # 放行私有/局域网/保留网段
    for cidr in 0.0.0.0/8 10.0.0.0/8 100.64.0.0/10 127.0.0.0/8 169.254.0.0/16 172.16.0.0/12 192.168.0.0/16 224.0.0.0/4 240.0.0.0/4; do
        ipt -t mangle -A WARP_SPLIT_OUT -d "$cidr" -j RETURN
    done
    # 53 端口已由 WARP_SPLIT_DNS 处理
    ipt -t mangle -A WARP_SPLIT_OUT -p udp --dport 53 -j RETURN
    ipt -t mangle -A WARP_SPLIT_OUT -p tcp --dport 53 -j RETURN
    # 其余 TCP/UDP 打 TPROXY 标记
    ipt -t mangle -A WARP_SPLIT_OUT -p tcp -j MARK --set-xmark "$MARK_TPROXY"
    ipt -t mangle -A WARP_SPLIT_OUT -p udp -j MARK --set-xmark "$MARK_TPROXY"
    ipt -t mangle -I OUTPUT 1 -j WARP_SPLIT_OUT

    # 4. IPv4 mangle PREROUTING（将 lo 回环进入的标记包交给 TPROXY）
    ipt -t mangle -N WARP_SPLIT_PRE 2>/dev/null
    ipt -t mangle -F WARP_SPLIT_PRE
    ipt -t mangle -A WARP_SPLIT_PRE -i lo -m mark --mark "$MARK_TPROXY" -p tcp -j TPROXY --on-ip 127.0.0.1 --on-port "$TPROXY_PORT" --tproxy-mark "$MARK_TPROXY"
    ipt -t mangle -A WARP_SPLIT_PRE -i lo -m mark --mark "$MARK_TPROXY" -p udp -j TPROXY --on-ip 127.0.0.1 --on-port "$TPROXY_PORT" --tproxy-mark "$MARK_TPROXY"
    ipt -t mangle -I PREROUTING 1 -j WARP_SPLIT_PRE

    # 5. IPv6 TPROXY 与 DNS 处理
    if [ "$has_v6" = "1" ]; then
        # 优先尝试 ip6tables nat 重定向 53；不支持时拒绝 IPv6 53 让客户端回落到 IPv4 Split DNS（仍可返回 AAAA）
        if ip6t -t nat -N WARP_SPLIT_DNS6 2>/dev/null; then
            ip6t -t nat -F WARP_SPLIT_DNS6
            ip6t -t nat -A WARP_SPLIT_DNS6 -m mark --mark "$MARK_DIRECT" -j RETURN
            ip6t -t nat -A WARP_SPLIT_DNS6 -m mark --mark "$MARK_PROXY" -j RETURN
            ip6t -t nat -A WARP_SPLIT_DNS6 -m mark --mark "$MARK_BYPASS" -j RETURN
            for uid in $cf_uids; do
                ip6t -t nat -A WARP_SPLIT_DNS6 -m owner --uid-owner "$uid" -j RETURN
            done
            ip6t -t nat -A WARP_SPLIT_DNS6 -m owner --uid-owner 1073 -j RETURN
            ip6t -t nat -A WARP_SPLIT_DNS6 -p udp --dport 53 -j REDIRECT --to-ports "$DNS_PORT"
            ip6t -t nat -A WARP_SPLIT_DNS6 -p tcp --dport 53 -j REDIRECT --to-ports "$DNS_PORT"
            ip6t -t nat -I OUTPUT 1 -j WARP_SPLIT_DNS6
        else
            ip6t -t filter -N WARP_SPLIT_DNS6_BLK 2>/dev/null
            ip6t -t filter -F WARP_SPLIT_DNS6_BLK
            ip6t -t filter -A WARP_SPLIT_DNS6_BLK -m mark --mark "$MARK_DIRECT" -j RETURN
            ip6t -t filter -A WARP_SPLIT_DNS6_BLK -m mark --mark "$MARK_PROXY" -j RETURN
            ip6t -t filter -A WARP_SPLIT_DNS6_BLK -m mark --mark "$MARK_BYPASS" -j RETURN
            for uid in $cf_uids; do
                ip6t -t filter -A WARP_SPLIT_DNS6_BLK -m owner --uid-owner "$uid" -j RETURN
            done
            ip6t -t filter -A WARP_SPLIT_DNS6_BLK -m owner --uid-owner 1073 -j RETURN
            ip6t -t filter -A WARP_SPLIT_DNS6_BLK -p udp --dport 53 -j REJECT
            ip6t -t filter -A WARP_SPLIT_DNS6_BLK -p tcp --dport 53 -j REJECT
            ip6t -t filter -I OUTPUT 1 -j WARP_SPLIT_DNS6_BLK
        fi

        ip6t -t mangle -N WARP_SPLIT_OUT6 2>/dev/null
        ip6t -t mangle -F WARP_SPLIT_OUT6
        ip6t -t mangle -A WARP_SPLIT_OUT6 -m mark --mark "$MARK_DIRECT" -j RETURN
        ip6t -t mangle -A WARP_SPLIT_OUT6 -m mark --mark "$MARK_PROXY" -j RETURN
        ip6t -t mangle -A WARP_SPLIT_OUT6 -m mark --mark "$MARK_BYPASS" -j RETURN
        ip6t -t mangle -A WARP_SPLIT_OUT6 -m addrtype --dst-type LOCAL -j RETURN 2>/dev/null
        for uid in $cf_uids; do
            ip6t -t mangle -A WARP_SPLIT_OUT6 -m owner --uid-owner "$uid" -j RETURN
        done
        ip6t -t mangle -A WARP_SPLIT_OUT6 -m owner --uid-owner 1073 -j RETURN
        if [ "$FIX_GOOGLE_PLAY" = "1" ]; then
            for uid in $play_uids; do
                ip6t -t mangle -A WARP_SPLIT_OUT6 -m owner --uid-owner "$uid" -j RETURN
            done
        fi
        for cidr6 in ::1/128 fc00::/7 fe80::/10 ff00::/8; do
            ip6t -t mangle -A WARP_SPLIT_OUT6 -d "$cidr6" -j RETURN
        done
        ip6t -t mangle -A WARP_SPLIT_OUT6 -p udp --dport 53 -j RETURN
        ip6t -t mangle -A WARP_SPLIT_OUT6 -p tcp --dport 53 -j RETURN
        ip6t -t mangle -A WARP_SPLIT_OUT6 -p tcp -j MARK --set-xmark "$MARK_TPROXY"
        ip6t -t mangle -A WARP_SPLIT_OUT6 -p udp -j MARK --set-xmark "$MARK_TPROXY"
        ip6t -t mangle -I OUTPUT 1 -j WARP_SPLIT_OUT6

        ip6t -t mangle -N WARP_SPLIT_PRE6 2>/dev/null
        ip6t -t mangle -F WARP_SPLIT_PRE6
        ip6t -t mangle -A WARP_SPLIT_PRE6 -i lo -m mark --mark "$MARK_TPROXY" -p tcp -j TPROXY --on-ip ::1 --on-port "$TPROXY_PORT" --tproxy-mark "$MARK_TPROXY"
        ip6t -t mangle -A WARP_SPLIT_PRE6 -i lo -m mark --mark "$MARK_TPROXY" -p udp -j TPROXY --on-ip ::1 --on-port "$TPROXY_PORT" --tproxy-mark "$MARK_TPROXY"
        ip6t -t mangle -I PREROUTING 1 -j WARP_SPLIT_PRE6
    fi

    log "绕过大陆 TPROXY + Split DNS 规则已生效 (vpn=${vpn_tbl}, direct=${direct_tbl}, ipv6=${has_v6})"
}

apply_rules_internal() {
    local force="$1" policy snapshot link network_key
    snapshot=""
    load_conf

    local vpn_tbl direct_tbl sig old_sig core_alive
    vpn_tbl=""
    if [ "$ENABLED" = 1 ]; then
        snapshot="$(capture_network)"
        vpn_tbl="$(get_vpn_table)"
    fi
    if [ -z "$vpn_tbl" ]; then
        if [ -f "$STATE_FILE" ] || [ -f "$RULES" ] || [ -f "$CORE_PID_FILE" ]; then
            cleanup
            log "已撤销分流，等待 Cloudflare One 连接或启用"
        fi
        return 0
    fi

    link="$(get_direct_table profile)"
    direct_tbl="${link%% *}"
    network_key="${link#* }"
    snapshot=""
    core_alive="0"
    is_core_running && core_alive="1"

    sig="$VERSION|${ENABLED}|${MODE}|${FIX_GOOGLE_PLAY}|${vpn_tbl}|${direct_tbl}|$VPN_IFACE|$TPROXY_PORT|$DNS_PORT|$PLAY_STORE_PKG|$network_key"
    policy="$AUTO_DIRECT|$AUTO_PROXY|$ACCESS_LOG|${CN_DNS}|${PROXY_DNS}|${CUSTOM_DIRECT_DOMAINS}|${CUSTOM_PROXY_DOMAINS}"
    old_sig=""
    [ -f "$STATE_FILE" ] && old_sig="$(cat "$STATE_FILE" 2>/dev/null)"

    # 若绕过大陆模式下核心意外退出，强制重建
    if [ "$ENABLED" = "1" ] && [ "$MODE" = "bypass_cn" ] && [ -n "$vpn_tbl" ] && [ -n "$direct_tbl" ] && [ "$core_alive" = "0" ]; then
        force="force"
    fi

    if [ "$force" != "force" ] && [ "$sig" = "$old_sig" ]; then
        if [ "$core_alive" = 1 ] && [ "$MODE" = bypass_cn ] && [ -n "$direct_tbl" ] &&
            [ "$policy" != "$(cat "$POLICY_FILE" 2>/dev/null)" ]; then
            configure_core configure >/dev/null || { log "热重载失败，保留原配置"; return 1; }
            printf '%s\n' "$policy" > "$POLICY_FILE"
            log "已热重载 DNS、自定义域名与记录设置"
        fi
        if [ "$core_alive" = 1 ] && [ "$MODE" = bypass_cn ] && [ -n "$direct_tbl" ]; then
            sync_compat || return 1
        fi
        return 0
    fi

    cleanup
    printf '%s\n' "$sig" > "$STATE_FILE" || return 1
    [ "$(get_vpn_table)" = "$vpn_tbl" ] || { cleanup; return 1; }

    # 只有确认当前 VPN 为 Cloudflare One 后才能接管 Play。
    apply_play_store_fix "$vpn_tbl"

    if [ "$MODE" = "global" ]; then
        log "当前为全局 Zero Trust 模式（原生隧道零开销 + Google Play 修复）"
        return 0
    fi

    if [ -z "$direct_tbl" ]; then
        log "警告: 未检测到活动物理网卡，暂退回全局模式（保留 Google Play 修复）"
        return 0
    fi

    # 启动 Go TPROXY + Split DNS 核心；只有确认存活后才下发 iptables 拦截规则
    if start_core; then
        [ "$(get_direct_table profile)" = "$link" ] || { cleanup; return 1; }
        [ "$(get_vpn_table)" = "$vpn_tbl" ] || { cleanup; return 1; }
        printf '%s\n' "$policy" > "$POLICY_FILE"
        apply_bypass_cn_rules "$vpn_tbl" "$direct_tbl"
        sync_compat || log "保持 QUIC 默认行为"
        control dns-ready >/dev/null || log "DNS 测速初始化失败"
    else
        return 1
    fi
}

cleanup() {
    clear_iptables
    clear_ip_rules
    stop_core
    rm -f "$STATE_FILE" "$POLICY_FILE"
}

apply_once() {
    with_lock apply_rules_internal "$1"
}

# Use an independent lock so downloads never block VPN cleanup.
geo_worker() {
    flock -n 0 || return 2
    local task="$1" msg
    if "$CORE_BIN" -geo-action "$task" -geo-dir "$GEO_DIR"; then
        if grep -q '"Phase":"updated"' "$GEO_DIR/progress.json"; then
            msg="规则库更新完成"
            if ! with_lock reload_geo; then
                msg="规则库已保存，重载失败，请重新加载"
                echo "$msg" > "$DATA_DIR/geo-warning"
            fi
        else
            msg="规则库已是最新，未重复下载"
        fi
    else
        msg="规则库检查或更新失败，请查看 WebUI"
    fi
    if [ "$task" = update ]; then
        log "$msg"
        # Some ROMs silently drop notification posts from UID 0. Only fixed messages above.
        su 2000 -c "cmd notification post -t 'WARP Split' warp_split_geo '$msg'" </dev/null >/dev/null 2>&1 ||
            cmd notification post -t 'WARP Split' warp_split_geo "$msg" >/dev/null 2>&1 ||
            log "系统通知不可用，请查看 WebUI"
    fi
}

geo_status() {
    if flock -n 0; then echo IDLE; else echo BUSY; fi
    if [ -s "$GEO_DIR/progress.json" ]; then cat "$GEO_DIR/progress.json"; else echo '{}'; fi
    echo
    if [ -s "$DATA_DIR/geo-warning" ]; then cat "$DATA_DIR/geo-warning"; fi
    return 0
}

stop_daemon() {
    local pid
    pid="$(cat "$PID_FILE" 2>/dev/null)"
    if daemon_alive "$pid"; then
        kill "$pid" 2>/dev/null
    fi
    rm -f "$PID_FILE" "$DAEMON_ID"
    cleanup
    log "守护进程已停止并清理模块规则"
}

register_daemon() {
    local old_pid
    old_pid="$(cat "$PID_FILE" 2>/dev/null)"
    if daemon_alive "$old_pid"; then
        if [ "$(cat "$DAEMON_ID" 2>/dev/null)" = "$old_pid $VERSION" ]; then
            log "守护进程已在运行 (PID=$old_pid)"
            return 1
        fi
        # Transfer ownership under operation.lock. Old exit traps check daemon.pid.
        log "升级接管旧守护进程 PID=$old_pid"
        kill "$old_pid" 2>/dev/null || return 1
    fi
    echo "$$" > "$PID_FILE" || return 1
    echo "$$ $VERSION" > "$DAEMON_ID" || return 1
    # The v0.2.0 mkdir lock is obsolete. Only remove an empty directory.
    rmdir "$DATA_DIR/.lock" 2>/dev/null || :
    log "WARP Split $VERSION 守护进程已启动 (PID=$$)"
    cleanup
    stop_orphans || return 1
    for file in "$DATA_DIR"/owned.rules.*; do
        [ -f "$file" ] && [ "$file" != "$RULES" ] && rm -f "$file"
    done
    return 0
}

daemon_exit() {
    [ "$(cat "$PID_FILE" 2>/dev/null)" = "$$" ] || return 0
    rm -f "$PID_FILE" "$DAEMON_ID"
    cleanup
}

daemon_tick() {
    [ "$(cat "$PID_FILE" 2>/dev/null)" = "$$" ] || exit 0
    apply_rules_internal auto
}

run_daemon() {
    with_lock register_daemon || return 1
    trap 'with_lock daemon_exit; exit 0' INT TERM
    while true; do
        with_lock daemon_tick || :
        load_conf
        sleep "${POLL_INTERVAL:-3}"
    done
}

# Only expose slot and carrier, never subscriber identifiers or phone numbers.
mobile_info() {
    local sub slot carrier rat
    sub="$(settings get global multi_sim_data_call 2>/dev/null)"
    case "$sub" in ''|*[!0-9]*) return;; esac
    slot=$(dumpsys isub 2>/dev/null | awk -v wanted="$sub" '
        /simSlotIndex=/ {
            if (!match($0,/(^|[ {,])(id|subscriptionId)=[0-9]+/)) next
            id=substr($0,RSTART,RLENGTH);sub(/.*=/,"",id)
            if (id==wanted && match($0,/simSlotIndex=[0-9]+/)) {
                s=substr($0,RSTART,RLENGTH);sub(/.*=/,"",s);print s+1;exit
            }
        }')
    [ -n "$slot" ] || return
    carrier=$(getprop gsm.sim.operator.alpha | awk -F, -v i="$slot" '{print $i}')
    rat=$(getprop gsm.network.type | awk -F, -v i="$slot" '{print $i}')
    case "$rat" in NR*|5G*) rat=5G;; LTE*|4G*) rat=4G;; UNKNOWN) rat="";; esac
    printf 'SIM_SLOT=%s\nCARRIER=%s\nRADIO=%s\n' "$slot" "$carrier" "$rat"
}

print_status() {
    load_conf
    local pid alive core_alive vpn_tbl direct_tbl api_json
    pid="$(cat "$PID_FILE" 2>/dev/null)"
    alive="stopped"
    daemon_alive "$pid" && alive="running"
    core_alive="stopped"
    is_core_running && core_alive="running"
    local snapshot
    snapshot="$(capture_network)"
    vpn_tbl="$(get_vpn_table)"
    direct_tbl="$(get_direct_table)"
    mobile_info

    api_json="{}"
    if [ "$core_alive" = running ]; then
        api_json="$(control "$1" 2>/dev/null)" || api_json="{}"
    fi
    echo "AUTO_DIRECT=$AUTO_DIRECT"
    echo "AUTO_PROXY=$AUTO_PROXY"
    echo "QUIC_COMPAT=$QUIC_COMPAT"
    if [ -f "$QUIC_STATE" ]; then echo QUIC_ACTIVE=1; else echo QUIC_ACTIVE=0; fi
    echo "ACCESS_LOG=$ACCESS_LOG"
    echo "VPN_IFACE=$VPN_IFACE"
    local gip_sz gsite_sz
    gip_sz=$(wc -c < "$GEO_DIR/geoip.dat" 2>/dev/null || echo 0)
    gsite_sz=$(wc -c < "$GEO_DIR/geosite.dat" 2>/dev/null || echo 0)

    echo "VERSION=$VERSION"
    echo "CORE_VERSION=$(printf '%s' "$api_json" | sed -n 's/.*"version":"\([^"]*\)".*/\1/p')"
    echo "DIRECT_IFACE=$(awk -v t="$direct_tbl" '$1==t {print $2;exit}' /data/misc/net/rt_tables)"
    echo "GEOIP_MTIME=$(stat -c %Y "$GEO_DIR/geoip.dat" 2>/dev/null)"
    echo "GEOSITE_MTIME=$(stat -c %Y "$GEO_DIR/geosite.dat" 2>/dev/null)"
    echo "ENABLED=${ENABLED}"
    echo "MODE=${MODE}"
    echo "FIX_GOOGLE_PLAY=${FIX_GOOGLE_PLAY}"
    echo "DAEMON=${alive}"
    echo "CORE=${core_alive}"
    echo "VPN_TABLE=${vpn_tbl:-disconnected}"
    echo "DIRECT_TABLE=${direct_tbl:-none}"
    echo "CN_DNS=${CN_DNS}"
    echo "PROXY_DNS=${PROXY_DNS}"
    echo "CUSTOM_DIRECT_DOMAINS=${CUSTOM_DIRECT_DOMAINS}"
    echo "CUSTOM_PROXY_DOMAINS=${CUSTOM_PROXY_DOMAINS}"
    echo "GEOIP_SIZE=${gip_sz}"
    echo "GEOSITE_SIZE=${gsite_sz}"
    echo "---CORE_JSON---"
    printf '%s\n' "$api_json"
    echo "---RULES_V4---"
    [ "$1" = logs ] || return 0
    ip rule show | grep -E "^(${PREF_TPROXY}|${PREF_DIRECT_MARK}|${PREF_PROXY_MARK}|${PREF_PLAY_FIX}):"
    echo "---LOGS---"
    tail -n 12 "$LOG_FILE" 2>/dev/null || :
}

case "$1" in
    daemon) run_daemon ;;
    reload) apply_once auto ;;
    apply) apply_once force ;;
    sample) control status ;;
    dns-status|dns-test) control "$1" ;;
    records) control logs ;;
    clear-cache|clear-logs|reset-stats) control "$1" ;;
    reload-geo) is_core_running && with_lock reload_geo ;;
    geo-status) geo_status 0<>"$GEO_LOCK" ;;
    geo-worker) geo_worker "$2" 0<>"$GEO_LOCK" ;;
    geo-start)
        case "$2" in check|update) ;; *) exit 1;; esac
        nohup /system/bin/sh "$0" geo-worker "$2" </dev/null >>"$DATA_DIR/geo-worker.log" 2>&1 &
        echo "$!"
        ;;
    update-geo) geo_worker update 0<>"$GEO_LOCK" ;;
    clear) with_lock cleanup ;;
    stop) with_lock stop_daemon ;;

    status) print_status logs ;;
    summary) print_status status ;;
    *)
        echo "Usage: $0 {daemon|reload|apply|update-geo|reload-geo|clear|stop|status|summary|sample|dns-status|dns-test|records|clear-cache|clear-logs|reset-stats}"
        exit 1
        ;;
esac
