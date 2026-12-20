package dns

import (
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"warp-split-core/internal/tproxy"
)

// Pools never share a route or health record, even for identical IP addresses.
type health struct {
	Latency                  float64
	Loss                     float64
	OK, Failed, Streak       int
	Last, Until, LastFailure int64
}
type Candidate struct {
	Address string
	health
}
type Pool struct {
	Auto    bool
	Servers []Candidate
}
type Report struct {
	Direct, Tunnel                    Pool
	Testing                           bool
	LastProbe                         int64
	Remembered, SaveError, Persistent bool
}
type exchangeFn func(string, []byte, int, bool) ([]byte, error)
type selector struct {
	retryAt                                              int64
	pendingConfig                                        bool
	mu                                                   sync.Mutex
	history                                              map[string]health
	path                                                 string
	timer                                                *time.Timer
	closed, dirty, remembered, saveError, testing, ready bool
	lastProbe                                            time.Time
	exchange                                             exchangeFn
}

func newSelector(path string) *selector {
	s := &selector{path: path, history: make(map[string]health), exchange: exchange}
	if path != "" {
		if data, err := os.ReadFile(path); err == nil {
			var saved map[string]health
			if json.Unmarshal(data, &saved) == nil {
				for k, v := range saved {
					age := time.Since(time.Unix(v.Last, 0))
					if age >= 0 && age < 7*24*time.Hour {
						s.history[k] = v
						if v.Until > 0 && (s.retryAt == 0 || v.Until < s.retryAt) {
							s.retryAt = v.Until
						}
						s.remembered = true
					}
				}
			}
		}
	}
	return s
}

// Batch writes on active networks. Idle periods have no periodic work.
func (s *selector) flush(closeFile bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.timer != nil {
		s.timer.Stop()
		s.timer = nil
	}
	if s.closed {
		return
	}
	s.closed = closeFile
	if !s.dirty || s.path == "" {
		return
	}
	data, err := json.Marshal(s.history)
	if err == nil {
		err = os.MkdirAll(filepath.Dir(s.path), 0700)
	}
	if err == nil {
		err = os.WriteFile(s.path+".tmp", data, 0600)
	}
	if err == nil {
		err = os.Rename(s.path+".tmp", s.path)
	}
	s.saveError = err != nil
	s.dirty = s.saveError
}
func key(mark int, addr string) string { return strconv.Itoa(mark) + "/" + addr }
func (s *selector) record(mark int, addr string, took time.Duration, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	now := time.Now().Unix()
	k := key(mark, addr)
	v := s.history[k]
	v.Last = now
	v.Loss *= 0.8
	if ok {
		ms := math.Max(1, float64(took)/float64(time.Millisecond))
		if v.OK == 0 {
			v.Latency = ms
		} else {
			v.Latency = 0.75*v.Latency + 0.25*ms
		}
		v.OK++
		v.Streak = 0
		v.Until = 0
	} else {
		v.Failed++
		v.Streak++
		v.Loss += 0.2
		v.LastFailure = now
		if v.Streak >= 3 {
			v.Until = now + 60
			if s.retryAt == 0 || v.Until < s.retryAt {
				s.retryAt = v.Until
			}
		}
	}
	s.history[k] = v
	s.dirty = true
	if s.path != "" && s.timer == nil {
		s.timer = time.AfterFunc(20*time.Second, func() { s.flush(false) })
	}
}
func score(v health) float64 {
	base := v.Latency
	if v.OK == 0 {
		base = 300
	}
	return base + v.Loss*1000 + float64(v.Streak)*150
}
func (s *selector) pool(mark int, servers []string, auto bool) Pool {
	p := Pool{Auto: auto}
	s.mu.Lock()
	for _, a := range servers {
		p.Servers = append(p.Servers, Candidate{a, s.history[key(mark, a)]})
	}
	s.mu.Unlock()
	if auto {
		now := time.Now().Unix()
		sort.SliceStable(p.Servers, func(i, j int) bool {
			a, b := p.Servers[i], p.Servers[j]
			if (a.Until > now) != (b.Until > now) {
				return a.Until <= now
			}
			return score(a.health) < score(b.health)
		})
	}
	return p
}
func exchange(addr string, q []byte, mark int, tcp bool) ([]byte, error) {
	if tcp {
		return exchangeTCP(addr, q, mark)
	}
	return exchangeUDP(addr, q, mark)
}
func validReply(q, r []byte) bool {
	if len(q) < 12 || len(r) < 12 || binary.BigEndian.Uint16(q) != binary.BigEndian.Uint16(r) || r[2]&128 == 0 || q[2]&120 != r[2]&120 {
		return false
	}
	if binary.BigEndian.Uint16(q[4:]) != 1 || binary.BigEndian.Uint16(r[4:]) != 1 {
		return false
	}
	a, i, e := readName(q, 12)
	if e != nil || i+4 > len(q) {
		return false
	}
	b, j, e := readName(r, 12)
	return e == nil && j+4 <= len(r) && strings.EqualFold(a, b) && binary.BigEndian.Uint32(q[i:]) == binary.BigEndian.Uint32(r[j:])
}
func (s *selector) attempt(addr string, q []byte, mark int, tcp, probe bool) ([]byte, error) {
	start := time.Now()
	r, e := s.exchange(addr, q, mark, tcp)
	if e == nil && !tcp && validReply(q, r) && r[2]&2 != 0 {
		if !probe {
			return r, nil
		} // Let UDP clients retry over TCP.
		r, e = s.exchange(addr, q, mark, true)
	}
	good := e == nil && validReply(q, r) && r[2]&2 == 0
	if good {
		rc := r[3] & 15
		// NXDOMAIN is a valid negative result. Never route around explicit refusals.
		good = rc == 0 || rc == 3
		if probe {
			good = rc == 0 && len(ParseAnswerIPs(r)) > 0
		}
		if rc == 5 && !probe {
			s.record(mark, addr, time.Since(start), false)
			return r, nil
		}
	}
	s.record(mark, addr, time.Since(start), good)
	if !good {
		return nil, errors.New("DNS upstream failed")
	}
	return r, nil
}
func (s *selector) query(q []byte, mark int, servers []string, tcp, auto bool) ([]byte, error) {
	p := s.pool(mark, servers, auto)
	now := time.Now().Unix()
	list := p.Servers
	if auto && len(list) > 0 && list[0].Until <= now {
		for i, item := range list {
			if item.Until > now {
				list = list[:i]
				break
			}
		}
	}
	if len(list) == 0 {
		return nil, errors.New("no DNS upstream")
	}
	if !auto || len(list) == 1 {
		for _, v := range list {
			if r, e := s.attempt(v.Address, q, mark, tcp, false); e == nil {
				return r, nil
			}
		}
		return nil, errors.New("no valid DNS reply")
	}
	// One initial query. A second slot opens only after the latency budget.
	answers := make(chan []byte, len(list))
	next, active := 0, 0
	send := func() {
		a := list[next].Address
		next++
		active++
		go func() { r, _ := s.attempt(a, q, mark, tcp, false); answers <- r }()
	}
	send()
	delay := time.Duration(math.Max(90, math.Min(550, list[0].Latency*1.6+35))) * time.Millisecond
	hedge := time.NewTimer(delay)
	defer hedge.Stop()
	limit := time.NewTimer(6500 * time.Millisecond)
	defer limit.Stop()
	for active > 0 {
		select {
		case r := <-answers:
			active--
			if r != nil {
				return r, nil
			}
			if next < len(list) {
				send()
			}
		case <-hedge.C:
			if next < len(list) && active == 1 {
				send()
			}
		case <-limit.C:
			return nil, errors.New("DNS deadline exceeded")
		}
	}
	return nil, errors.New("DNS pool unavailable")
}

func probePacket(name string) []byte {
	b := make([]byte, 12)
	rand.Read(b[:2])
	b[2] = 1
	b[5] = 1
	for _, label := range strings.Split(name, ".") {
		b = append(b, byte(len(label)))
		b = append(b, label...)
	}
	return append(b, 0, 0, 1, 0, 1)
}
func (s *Server) Report() Report {
	d, p, da, pa := s.router.DNSPools()
	x := s.sel
	r := Report{Direct: x.pool(tproxy.MarkDirect, d, da), Tunnel: x.pool(tproxy.MarkProxy, p, pa)}
	x.mu.Lock()
	defer x.mu.Unlock()
	r.Testing = x.testing
	r.Persistent = x.path != ""
	r.Remembered = x.remembered
	r.SaveError = x.saveError
	if !x.lastProbe.IsZero() {
		r.LastProbe = x.lastProbe.Unix()
	}
	return r
}

// Shell sends ready only after fwmark routes exist. Never start probes at bind time.
func (s *Server) Probe(reason string) bool {
	x := s.sel
	x.mu.Lock()
	if reason == "ready" {
		x.ready = true
	}
	if x.testing && reason == "config" {
		x.pendingConfig = true
	}
	if !x.ready || x.testing || x.closed {
		x.mu.Unlock()
		return false
	}
	retryOnly := reason == "traffic" && time.Since(x.lastProbe) < 10*time.Minute
	now := time.Now().Unix()
	if retryOnly && (x.retryAt == 0 || now < x.retryAt) {
		x.mu.Unlock()
		return false
	}
	d, p, da, pa := s.router.DNSPools()
	if !da && !pa && reason != "manual" {
		x.mu.Unlock()
		return false
	}
	// Recheck cooled addresses on demand without scheduling any idle timers.
	x.retryAt = 0
	due := func(mark int, addresses []string, auto bool) []string {
		if reason == "manual" {
			return addresses
		}
		if !auto {
			return nil
		}
		var result []string
		for _, address := range addresses {
			until := x.history[key(mark, address)].Until
			if until > now {
				if x.retryAt == 0 || until < x.retryAt {
					x.retryAt = until
				}
			} else if !retryOnly || until > 0 {
				result = append(result, address)
			}
		}
		return result
	}
	d = due(tproxy.MarkDirect, d, da)
	p = due(tproxy.MarkProxy, p, pa)
	if len(d)+len(p) == 0 {
		x.mu.Unlock()
		return false
	}
	x.testing = true
	x.mu.Unlock()
	go func() {
		var wg sync.WaitGroup
		test := func(mark int, servers []string, auto bool, domain string) {
			if !auto && reason != "manual" {
				return
			}
			for _, addr := range servers {
				wg.Add(1)
				go func(a string) { defer wg.Done(); s.sel.attempt(a, probePacket(domain), mark, false, true) }(addr)
			}
		}
		test(tproxy.MarkDirect, d, da, "www.baidu.com")
		test(tproxy.MarkProxy, p, pa, "www.cloudflare.com")
		wg.Wait()
		x.mu.Lock()
		x.testing = false
		pending := x.pendingConfig
		x.pendingConfig = false
		if !retryOnly {
			x.lastProbe = time.Now()
		}
		x.mu.Unlock()
		x.flush(false)
		if pending {
			s.Probe("config")
		}
	}()
	return true
}
