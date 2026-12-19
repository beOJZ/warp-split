package router

import (
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"warp-split-core/internal/geo"
)

type Action string

const (
	ActionDirect Action = "DIRECT"
	ActionProxy  Action = "ZEROTRUST"
)

type Decision struct {
	Action Action
	Reason string
	Domain string
}

type dnsCacheEntry struct {
	domain  string
	action  Action
	reason  string
	expires time.Time
}

type LogEntry struct {
	Time   string `json:"time"`
	Proto  string `json:"proto"`
	Target string `json:"target"`
	Domain string `json:"domain,omitempty"`
	Action Action `json:"action"`
	Reason string `json:"reason"`
}

type Stats struct {
	Mode          string     `json:"mode"`
	GeoIPCount    int        `json:"geoip_count"`
	GeoSiteCount  int        `json:"geosite_count"`
	DirectConns   uint64     `json:"direct_conns"`
	ProxyConns    uint64     `json:"proxy_conns"`
	DNSDirectHits uint64     `json:"dns_direct_hits"`
	DNSProxyHits  uint64     `json:"dns_proxy_hits"`
	CacheSize     int        `json:"cache_size"`
	RecentLogs    []LogEntry `json:"recent_logs"`
}

type Router struct {
	mu           sync.RWMutex
	mode         string // "bypass_cn" or "global"
	geoIP        *geo.GeoIPMatcher
	geoSite      *geo.GeoSiteMatcher
	customDirect *geo.GeoSiteMatcher
	customProxy  *geo.GeoSiteMatcher

	cacheMu  sync.RWMutex
	dnsCache map[netip.Addr]dnsCacheEntry

	directConns   atomic.Uint64
	proxyConns    atomic.Uint64
	dnsDirectHits atomic.Uint64
	dnsProxyHits  atomic.Uint64

	logMu      sync.Mutex
	recentLogs []LogEntry
}

func New(mode string, geoIP *geo.GeoIPMatcher, geoSite *geo.GeoSiteMatcher, customDirectRules, customProxyRules []string) *Router {
	cd := geo.NewGeoSiteMatcher()
	for _, r := range customDirectRules {
		cd.AddRule(r)
	}
	cp := geo.NewGeoSiteMatcher()
	for _, r := range customProxyRules {
		cp.AddRule(r)
	}
	if mode != "global" {
		mode = "bypass_cn"
	}
	return &Router{
		mode:         mode,
		geoIP:        geoIP,
		geoSite:      geoSite,
		customDirect: cd,
		customProxy:  cp,
		dnsCache:     make(map[netip.Addr]dnsCacheEntry, 1024),
		recentLogs:   make([]LogEntry, 0, 50),
	}
}

// DecideDomain determines whether a domain should be resolved/routed via Direct or Zero Trust.
func (r *Router) DecideDomain(domain string) Decision {
	d := geo.NormalizeDomain(domain)
	r.mu.RLock()
	defer r.mu.RUnlock()

	if r.mode == "global" {
		if r.customDirect.Match(d) {
			return Decision{Action: ActionDirect, Reason: "custom-direct", Domain: d}
		}
		return Decision{Action: ActionProxy, Reason: "global", Domain: d}
	}

	if r.customProxy.Match(d) {
		return Decision{Action: ActionProxy, Reason: "custom-proxy", Domain: d}
	}
	if r.customDirect.Match(d) {
		return Decision{Action: ActionDirect, Reason: "custom-direct", Domain: d}
	}
	if r.geoSite.Match(d) {
		return Decision{Action: ActionDirect, Reason: "geosite:cn", Domain: d}
	}
	return Decision{Action: ActionProxy, Reason: "default", Domain: d}
}

// DecideTraffic determines routing for an intercepted TCP/UDP connection given destination IP and optional sniffed domain.
func (r *Router) DecideTraffic(dstIP netip.Addr, sniffedDomain string) Decision {
	dstIP = dstIP.Unmap()
	if geo.IsPrivateOrReserved(dstIP) {
		return Decision{Action: ActionDirect, Reason: "private-ip", Domain: sniffedDomain}
	}

	r.mu.RLock()
	mode := r.mode
	geoIP := r.geoIP
	geoSite := r.geoSite
	customDirect := r.customDirect
	customProxy := r.customProxy
	r.mu.RUnlock()

	if mode == "global" {
		return Decision{Action: ActionProxy, Reason: "global", Domain: sniffedDomain}
	}

	// 1. Sniffed TLS SNI / HTTP Host takes highest precedence
	if sniffedDomain != "" {
		d := geo.NormalizeDomain(sniffedDomain)
		if customProxy.Match(d) {
			return Decision{Action: ActionProxy, Reason: "sniff:custom-proxy", Domain: d}
		}
		if customDirect.Match(d) {
			return Decision{Action: ActionDirect, Reason: "sniff:custom-direct", Domain: d}
		}
		if geoSite.Match(d) {
			return Decision{Action: ActionDirect, Reason: "sniff:geosite:cn", Domain: d}
		}
		// If sniffed domain is not CN, still check if destination IP is explicitly CN (e.g. unlisted CN domain)
		if geoIP.Match(dstIP) {
			return Decision{Action: ActionDirect, Reason: "geoip:cn", Domain: d}
		}
		return Decision{Action: ActionProxy, Reason: "sniff:default", Domain: d}
	}

	// 2. Check reverse DNS cache (maps IP back to domain decision from Split DNS)
	if entry, ok := r.lookupDNSCache(dstIP); ok {
		return Decision{Action: entry.action, Reason: "dns:" + entry.reason, Domain: entry.domain}
	}

	// 3. Fallback to GeoIP database
	if geoIP.Match(dstIP) {
		return Decision{Action: ActionDirect, Reason: "geoip:cn"}
	}

	return Decision{Action: ActionProxy, Reason: "default"}
}

func (r *Router) RecordDNS(ips []netip.Addr, dec Decision) {
	if dec.Action == ActionDirect {
		r.dnsDirectHits.Add(1)
	} else {
		r.dnsProxyHits.Add(1)
	}
	if len(ips) == 0 || dec.Domain == "" {
		return
	}
	exp := time.Now().Add(10 * time.Minute)
	r.cacheMu.Lock()
	if len(r.dnsCache) > 8192 {
		now := time.Now()
		for k, v := range r.dnsCache {
			if now.After(v.expires) {
				delete(r.dnsCache, k)
			}
		}
		if len(r.dnsCache) > 8192 {
			r.dnsCache = make(map[netip.Addr]dnsCacheEntry, 1024)
		}
	}
	for _, ip := range ips {
		ip = ip.Unmap()
		if ip.IsValid() && !geo.IsPrivateOrReserved(ip) {
			r.dnsCache[ip] = dnsCacheEntry{
				domain:  dec.Domain,
				action:  dec.Action,
				reason:  dec.Reason,
				expires: exp,
			}
		}
	}
	r.cacheMu.Unlock()
}

func (r *Router) lookupDNSCache(ip netip.Addr) (dnsCacheEntry, bool) {
	r.cacheMu.RLock()
	e, ok := r.dnsCache[ip]
	r.cacheMu.RUnlock()
	if !ok || time.Now().After(e.expires) {
		return dnsCacheEntry{}, false
	}
	return e, true
}

func (r *Router) RecordConn(proto, target string, dec Decision) {
	if dec.Action == ActionDirect {
		r.directConns.Add(1)
	} else {
		r.proxyConns.Add(1)
	}
	entry := LogEntry{
		Time:   time.Now().Format("15:04:05"),
		Proto:  proto,
		Target: target,
		Domain: dec.Domain,
		Action: dec.Action,
		Reason: dec.Reason,
	}
	r.logMu.Lock()
	if len(r.recentLogs) >= 40 {
		copy(r.recentLogs, r.recentLogs[1:])
		r.recentLogs[len(r.recentLogs)-1] = entry
	} else {
		r.recentLogs = append(r.recentLogs, entry)
	}
	r.logMu.Unlock()
}

func (r *Router) GetStats() Stats {
	r.mu.RLock()
	mode := r.mode
	gip := r.geoIP.Count()
	gs := r.geoSite.Count()
	r.mu.RUnlock()

	r.cacheMu.RLock()
	csize := len(r.dnsCache)
	r.cacheMu.RUnlock()

	r.logMu.Lock()
	logsCopy := make([]LogEntry, len(r.recentLogs))
	copy(logsCopy, r.recentLogs)
	r.logMu.Unlock()

	// Reverse logs so newest is first
	for i, j := 0, len(logsCopy)-1; i < j; i, j = i+1, j-1 {
		logsCopy[i], logsCopy[j] = logsCopy[j], logsCopy[i]
	}

	return Stats{
		Mode:          mode,
		GeoIPCount:    gip,
		GeoSiteCount:  gs,
		DirectConns:   r.directConns.Load(),
		ProxyConns:    r.proxyConns.Load(),
		DNSDirectHits: r.dnsDirectHits.Load(),
		DNSProxyHits:  r.dnsProxyHits.Load(),
		CacheSize:     csize,
		RecentLogs:    logsCopy,
	}
}

func SplitRuleList(raw string) []string {
	fields := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ' ' || r == ',' || r == ';' || r == '\n' || r == '\r' || r == '\t'
	})
	out := make([]string, 0, len(fields))
	for _, f := range fields {
		f = strings.TrimSpace(f)
		if f != "" {
			out = append(out, f)
		}
	}
	return out
}
