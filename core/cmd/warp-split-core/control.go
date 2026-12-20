package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"warp-split-core/internal/dns"
	"warp-split-core/internal/geo"
	"warp-split-core/internal/router"
	"warp-split-core/internal/tproxy"
)

type policy struct {
	DirectDNS, ProxyDNS, Direct, Proxy string
	Logging                            bool
	AutoD, AutoP                       bool
}
type request struct {
	Op     string
	Policy policy
}
type snapshot struct {
	router.Stats
	UDP     *tproxy.UDPStats `json:"udp,omitempty"`
	Version string           `json:"version"`
	Uptime  int64            `json:"uptime"`
	RSS     uint64           `json:"rss"`
	PID     int              `json:"pid"`
}
type response struct {
	DNS      *dns.Report
	Error    string
	Snapshot *snapshot
}
type manager struct {
	udp              *tproxy.UDPServer
	dns              *dns.Server
	rt               *router.Router
	ipPath, sitePath string
	started          time.Time
	mu               sync.Mutex
}

func parseServers(raw string) ([]string, error) {
	var out []string
	for _, entry := range strings.Split(raw, ",") {
		value := strings.TrimSpace(entry)
		if ip, err := netip.ParseAddr(value); err == nil {
			value = netip.AddrPortFrom(ip, 53).String()
		}
		ap, err := netip.ParseAddrPort(value)
		if err != nil || ap.Port() == 0 || ap.Addr().IsUnspecified() {
			return nil, errors.New("DNS 地址或端口无效")
		}
		seen := false
		for _, v := range out {
			if v == ap.String() {
				seen = true
				break
			}
		}
		if !seen {
			out = append(out, ap.String())
		}
		if len(out) > 16 {
			return nil, errors.New("每组最多 16 个 DNS 地址")
		}
	}
	return out, nil
}
func domainRules(raw string) (*geo.GeoSiteMatcher, error) {
	g := geo.NewGeoSiteMatcher()
	for _, v := range router.SplitRuleList(raw) {
		rule := v
		if prefix, rest, ok := strings.Cut(v, ":"); ok {
			switch prefix {
			case "full", "keyword", "domain":
			default:
				return nil, errors.New("不支持的域名规则前缀")
			}
			v = rest
		}
		if len(v) > 253 || strings.Trim(v, ".") == "" || strings.ContainsAny(v, ":/") || strings.Contains(v, "..") {
			return nil, errors.New("域名规则无效")
		}
		g.AddRule(rule)
	}
	return g, nil
}
func (p policy) apply(rt *router.Router) error {
	a, e := parseServers(p.DirectDNS)
	if e != nil {
		return e
	}
	b, e := parseServers(p.ProxyDNS)
	if e != nil {
		return e
	}
	d, e := domainRules(p.Direct)
	if e != nil {
		return e
	}
	x, e := domainRules(p.Proxy)
	if e != nil {
		return e
	}
	if rt != nil {
		rt.Configure(a, b, d, x, p.Logging, p.AutoD, p.AutoP)
	}
	return nil
}
func (m *manager) change(q request) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	switch q.Op {
	case "configure":
		beforeD, beforeP, da, pa := m.rt.DNSPools()
		if err := q.Policy.apply(m.rt); err != nil {
			return err
		}
		d, p, newD, newP := m.rt.DNSPools()
		if m.dns != nil && (newD != da || newP != pa || strings.Join(beforeD, ",") != strings.Join(d, ",") || strings.Join(beforeP, ",") != strings.Join(p, ",")) {
			m.dns.Probe("config")
		}
	case "dns-ready":
		m.dns.Probe("ready")
	case "dns-test":
		if !m.dns.Probe("manual") {
			return errors.New("正在测速或路由尚未就绪")
		}
	case "reload-geo":
		tags := []string{"cn", "private"}
		ip, e := geo.LoadGeoIP(m.ipPath, tags)
		if e != nil {
			return e
		}
		site, e := geo.LoadGeoSite(m.sitePath, tags)
		if e != nil {
			return e
		}
		if ip.Count() == 0 || site.Count() == 0 {
			return errors.New("规则库为空，保留当前规则")
		}
		m.rt.ReplaceGeo(ip, site)
	case "clear-cache":
		m.rt.ClearCache()
	case "clear-logs":
		m.rt.ClearLogs()
	case "reset-stats":
		m.rt.ResetStats()
		if m.udp != nil {
			m.udp.ResetStats()
		}
	default:
		return errors.New("unknown command")
	}
	return nil
}
func rss() uint64 {
	b, _ := os.ReadFile("/proc/self/statm")
	if f := strings.Fields(string(b)); len(f) > 1 {
		n, _ := strconv.ParseUint(f[1], 10, 64)
		return n * uint64(os.Getpagesize())
	}
	return 0
}
func (m *manager) serve(c net.Conn) {
	defer c.Close()
	c.SetDeadline(time.Now().Add(12 * time.Second))
	var q request
	var reply response
	if err := json.NewDecoder(io.LimitReader(c, 128<<10)).Decode(&q); err != nil {
		reply.Error = "invalid request"
	} else if q.Op == "dns-status" {
		report := m.dns.Report()
		reply.DNS = &report
	} else if q.Op == "status" || q.Op == "logs" {
		reply.Snapshot = &snapshot{Stats: m.rt.GetStats(q.Op == "logs"), Uptime: int64(time.Since(m.started).Seconds()), RSS: rss(), PID: os.Getpid(), Version: version}
		if m.udp != nil {
			u := m.udp.Stats()
			reply.Snapshot.UDP = &u
		}
	} else if err := m.change(q); err != nil {
		reply.Error = err.Error()
	}
	json.NewEncoder(c).Encode(reply)
}

// The socket lives in a dedicated, non-traversable directory. Only remove a
// stale socket on ECONNREFUSED, never an ordinary file or a live listener.
func (m *manager) listen(path string) (net.Listener, error) {
	dir := filepath.Dir(path)
	if filepath.Base(dir) != "run" || filepath.Base(path) != "core.sock" {
		return nil, errors.New("expected run/core.sock")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	st, err := os.Lstat(dir)
	if err != nil || !st.IsDir() {
		return nil, errors.New("unsafe run directory")
	}
	if err = os.Chmod(dir, 0700); err != nil {
		return nil, err
	}
	if f, e := os.Lstat(path); e == nil {
		if f.Mode()&os.ModeSocket == 0 {
			return nil, errors.New("refusing to replace non-socket")
		}
		c, e := net.DialTimeout("unix", path, time.Second)
		if e == nil {
			c.Close()
			return nil, errors.New("core already running")
		}
		if !errors.Is(e, syscall.ECONNREFUSED) {
			return nil, e
		}
		if err = os.Remove(path); err != nil {
			return nil, err
		}
	} else if !os.IsNotExist(e) {
		return nil, e
	}
	ln, e := net.Listen("unix", path)
	if e != nil {
		return nil, e
	}
	if err = os.Chmod(path, 0600); err != nil {
		ln.Close()
		return nil, err
	}
	go func() {
		for {
			c, e := ln.Accept()
			if e != nil {
				return
			}
			go m.serve(c)
		}
	}()
	return ln, nil
}
func call(path string, q request) error {
	if q.Op == "validate" {
		return q.Policy.apply(nil)
	}
	c, e := net.DialTimeout("unix", path, time.Second)
	if e != nil {
		return e
	}
	defer c.Close()
	timeout := 2 * time.Second
	if q.Op == "reload-geo" {
		timeout = 12 * time.Second
	}
	c.SetDeadline(time.Now().Add(timeout))
	if e = json.NewEncoder(c).Encode(q); e != nil {
		return e
	}
	var reply response
	if e = json.NewDecoder(c).Decode(&reply); e != nil {
		return e
	}
	if reply.Error != "" {
		return errors.New(reply.Error)
	}
	if reply.DNS != nil {
		return json.NewEncoder(os.Stdout).Encode(reply.DNS)
	}
	if reply.Snapshot != nil {
		return json.NewEncoder(os.Stdout).Encode(reply.Snapshot)
	}
	fmt.Println("OK")
	return nil
}
