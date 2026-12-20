package main

import (
	"encoding/json"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"
	"warp-split-core/internal/geo"
	"warp-split-core/internal/router"
	"warp-split-core/internal/tproxy"
)

func fixture(t *testing.T) (*manager, policy) {
	t.Helper()
	m := &manager{rt: router.New("bypass_cn", geo.NewGeoIPMatcher(), geo.NewGeoSiteMatcher(), nil, nil), started: time.Now()}
	p := policy{"223.5.5.5", "[2606:4700:4700::1111]:53", "example.org", "", true, false, false}
	if err := p.apply(m.rt); err != nil {
		t.Fatal(err)
	}
	return m, p
}
func TestPolicySwap(t *testing.T) {
	m, p := fixture(t)
	r := m.rt
	old, up := r.Resolve("example.org")
	if old.Action != router.ActionDirect || up[0] != "223.5.5.5:53" {
		t.Fatal(old, up)
	}
	ip := netip.MustParseAddr("8.8.8.8")
	r.RecordDNS([]netip.Addr{ip}, old)
	if r.DecideTraffic(ip, "").Action != router.ActionDirect {
		t.Fatal("cache miss")
	}
	p.Direct = ""
	p.Proxy = "example.org"
	if err := m.change(request{"configure", p}); err != nil {
		t.Fatal(err)
	}
	r.RecordDNS([]netip.Addr{ip}, old)
	dec, up := r.Resolve("example.org")
	if dec.Action != router.ActionProxy || up[0] != p.ProxyDNS || r.GetStats(false).CacheSize != 0 {
		t.Fatal("stale policy")
	}
	p.ProxyDNS = "1.1.1.1:65536"
	if p.apply(r) == nil {
		t.Fatal("invalid DNS accepted")
	}
	if m.change(request{Op: "reload-geo"}) == nil || r.GetStats(false).Generation != 2 {
		t.Fatal("failed reload committed")
	}
	r.RecordDNS([]netip.Addr{ip}, dec)
	r.ClearCache()
	r.RecordDNS([]netip.Addr{ip}, dec)
	if r.GetStats(false).CacheSize != 0 {
		t.Fatal("inflight record survived clear")
	}
}
func TestPrivacyAndCounters(t *testing.T) {
	m, _ := fixture(t)
	r := m.rt
	d := r.DecideDomain("example.org")
	r.RecordConn("TCP", "host", d)
	if len(r.GetStats(false).RecentLogs) != 0 || len(r.GetStats(true).RecentLogs) != 1 {
		t.Fatal("detail selection")
	}
	r.SetLogging(false)
	r.RecordConn("UDP", "host", d)
	r.SetLogging(true)
	r.RecordBytes(router.ActionDirect, 31)
	r.RecordBytes(router.ActionProxy, 49)
	s := r.GetStats(true)
	if len(s.RecentLogs) != 0 || s.DirectConns != 2 || s.DirectBytes != 31 || s.ProxyBytes != 49 {
		t.Fatal(s)
	}
	r.ResetStats()
	s = r.GetStats(true)
	if s.DirectBytes+s.ProxyBytes+s.DirectConns != 0 {
		t.Fatal(s)
	}
}
func TestConcurrentReload(t *testing.T) {
	m, p := fixture(t)
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 200; j++ {
				switch i {
				case 0:
					p.apply(m.rt)
				case 1:
					m.rt.ClearCache()
					m.rt.SetLogging(j%2 == 0)
				case 2:
					m.rt.GetStats(true)
				case 3:
					m.rt.ResetStats()
					m.rt.ClearLogs()
				default:
					d, _ := m.rt.Resolve("example.org")
					ip := netip.MustParseAddr("1.1.1.1")
					m.rt.RecordDNS([]netip.Addr{ip}, d)
					m.rt.RecordConn("TCP", "host", m.rt.DecideTraffic(ip, ""))
				}
			}
		}(i)
	}
	wg.Wait()
}
func TestPrivateSocket(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix permissions")
	}
	m, _ := fixture(t)
	dir := filepath.Join(t.TempDir(), "run")
	path := filepath.Join(dir, "core.sock")
	ln, err := m.listen(path)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	for f, mode := range map[string]os.FileMode{dir: 0700, path: 0600} {
		st, e := os.Stat(f)
		if e != nil || st.Mode().Perm() != mode {
			t.Fatal(f, e)
		}
	}
	if _, e := m.listen(path); e == nil {
		t.Fatal("live socket replaced")
	}
	if err = call(path, request{Op: "clear-cache"}); err != nil {
		t.Fatal(err)
	}
	if call(path, request{Op: "invalid"}) == nil {
		t.Fatal("unknown command accepted")
	}
	ln.Close()
	if err = os.WriteFile(path, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, e := m.listen(path); e == nil {
		t.Fatal("regular file replaced")
	}
}

func TestUDPStatusIdentity(t *testing.T) {
	m, _ := fixture(t)
	m.udp = tproxy.NewUDPServer(m.rt)
	defer m.udp.Close()
	for _, op := range []string{"status", "logs", "reset-stats"} {
		client, server := net.Pipe()
		go m.serve(server)
		if err := json.NewEncoder(client).Encode(request{Op: op}); err != nil {
			t.Fatal(err)
		}
		var resp response
		if err := json.NewDecoder(client).Decode(&resp); err != nil {
			t.Fatal(err)
		}
		client.Close()
		if resp.Error != "" {
			t.Fatal(resp.Error)
		}
		if op != "reset-stats" {
			st := resp.Snapshot
			if st == nil || st.PID != os.Getpid() || st.Version != version || st.UDP == nil || st.UDP.Active != 0 {
				t.Fatalf("%+v", st)
			}
		}
	}
}
