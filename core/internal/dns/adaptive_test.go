package dns

import (
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
	"warp-split-core/internal/geo"
	"warp-split-core/internal/router"
	"warp-split-core/internal/tproxy"
)

func reply(q []byte) []byte {
	b := append([]byte(nil), q...)
	b[2] = 129
	b[7] = 1
	return append(b, 192, 12, 0, 1, 0, 1, 0, 0, 0, 30, 0, 4, 8, 8, 4, 4)
}
func TestNetworkMemory(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "sim-1.json")
	up := []string{"a", "b"}
	s := newSelector(file)
	s.record(1, "a", 100*time.Millisecond, true)
	s.record(1, "b", 10*time.Millisecond, true)
	s.record(2, "a", 8*time.Millisecond, true)
	s.record(2, "b", 89*time.Millisecond, true)
	s.flush(true)
	other := newSelector(filepath.Join(dir, "sim-2.json"))
	if other.remembered || other.pool(1, up, true).Servers[0].Address != "a" {
		t.Fatal("SIM leak")
	}
	x := newSelector(file)
	if !x.remembered || x.pool(1, up, true).Servers[0].Address != "b" || x.pool(2, up, true).Servers[0].Address != "a" || x.pool(1, up, false).Servers[0].Address != "a" {
		t.Fatal("ranking")
	}
	for i := 0; i < 3; i++ {
		x.record(1, "b", time.Second, false)
	}
	if x.pool(1, up, true).Servers[1].Until <= time.Now().Unix() {
		t.Fatal("missing cooldown")
	}
	x.record(1, "b", time.Millisecond, true)
	if x.pool(1, up, false).Servers[1].Streak != 0 {
		t.Fatal("recovery")
	}
	x.flush(true)
	os.WriteFile(file, []byte("broken"), 0600)
	if newSelector(file).remembered {
		t.Fatal("invalid history")
	}
}
func TestHedgeAndManual(t *testing.T) {
	s := newSelector("")
	q := probePacket("example.org")
	block := make(chan struct{})
	defer close(block)
	var attempts atomic.Int32
	s.exchange = func(a string, b []byte, m int, tcp bool) ([]byte, error) {
		if m != tproxy.MarkProxy {
			panic("wrong path")
		}
		attempts.Add(1)
		if a == "slow" {
			<-block
		}
		return reply(b), nil
	}
	start := time.Now()
	if _, e := s.query(q, tproxy.MarkProxy, []string{"slow", "fast"}, false, true); e != nil || time.Since(start) < 80*time.Millisecond || attempts.Load() != 2 {
		t.Fatal("hedge", e)
	}
	x := newSelector("")
	var calls []string
	x.exchange = func(a string, b []byte, m int, tcp bool) ([]byte, error) {
		calls = append(calls, a)
		if a == "broken" {
			return nil, errors.New("timeout")
		}
		return reply(b), nil
	}
	x.record(1, "backup", time.Millisecond, true)
	if _, e := x.query(q, 1, []string{"first", "backup"}, false, false); e != nil || len(calls) != 1 || calls[0] != "first" {
		t.Fatal("manual")
	}
	if _, e := x.query(q, 1, []string{"broken", "backup"}, false, false); e != nil || len(calls) != 3 {
		t.Fatal("failover")
	}
}
func TestAnswerChecks(t *testing.T) {
	q := probePacket("example.org")
	for _, i := range []int{0, 2, 5, 14, len(q) - 1} {
		r := reply(q)
		r[i] ^= 128
		if validReply(q, r) {
			t.Fatalf("accepted mismatched answer %d", i)
		}
	}
	s := newSelector("")
	calls := 0
	s.exchange = func(_ string, b []byte, _ int, _ bool) ([]byte, error) {
		calls++
		r := reply(b)
		r[3] = 3
		r[7] = 0
		return r[:len(b)], nil
	}
	if _, e := s.query(q, 1, []string{"first", "second"}, false, true); e != nil || calls != 1 {
		t.Fatal("NXDOMAIN")
	}
}
func TestProbeRoutes(t *testing.T) {
	r := router.New("bypass_cn", geo.NewGeoIPMatcher(), geo.NewGeoSiteMatcher(), nil, nil)
	r.Configure([]string{"d"}, []string{"p"}, geo.NewGeoSiteMatcher(), geo.NewGeoSiteMatcher(), true, true, false)
	s := NewServer(Config{}, r)
	defer s.Close()
	s.sel.exchange = func(a string, q []byte, m int, tcp bool) ([]byte, error) {
		if (a == "d" && m != tproxy.MarkDirect) || (a == "p" && m != tproxy.MarkProxy) {
			panic("wrong mark")
		}
		return reply(q), nil
	}
	if s.Probe("traffic") {
		t.Fatal("probe before routes")
	}
	wait := func() {
		for i := 0; i < 200; i++ {
			if !s.Report().Testing {
				return
			}
			time.Sleep(time.Millisecond)
		}
		t.Fatal("timeout")
	}
	s.Probe("ready")
	wait()
	if s.Report().Direct.Servers[0].OK != 1 || s.Report().Tunnel.Servers[0].OK != 0 {
		t.Fatal("manual pool auto-probed")
	}
	if s.Probe("traffic") {
		t.Fatal("too frequent")
	}
	s.sel.mu.Lock()
	k := key(tproxy.MarkDirect, "d")
	h := s.sel.history[k]
	h.Until = time.Now().Unix() - 1
	h.Streak = 3
	s.sel.retryAt = h.Until
	s.sel.history[k] = h
	s.sel.mu.Unlock()
	if !s.Probe("traffic") {
		t.Fatal("no recovery after cooldown")
	}
	wait()
	if s.Report().Direct.Servers[0].OK != 2 || s.Report().Direct.Servers[0].Streak != 0 {
		t.Fatal("failed recovery")
	}
	s.Probe("manual")
	wait()
	if s.Report().Tunnel.Servers[0].OK != 1 {
		t.Fatal("manual test")
	}
}
