package tproxy

import (
	"errors"
	"log"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"

	"warp-split-core/internal/router"
)

type udpSession struct {
	action    router.Action
	upstream  net.Conn
	replyConn *net.UDPConn
	lastSeen  time.Time
	v6        bool
}

const udpIdle = 60 * time.Second

type UDPStats struct {
	Active    int    `json:"active"`
	V6        int    `json:"v6"`
	Sent      uint64 `json:"sent"`
	Received  uint64 `json:"received"`
	Recovered uint64 `json:"recovered"`
	Dropped   uint64 `json:"dropped"`
	Errors    uint64 `json:"errors"`
	Expired   uint64 `json:"expired"`
}

type UDPServer struct {
	closed                     bool
	sent, received, recovered  atomic.Uint64
	dropped, failures, expired atomic.Uint64
	router                     *router.Router
	conns                      []*net.UDPConn
	mu                         sync.Mutex
	sessions                   map[string]*udpSession
	stopCh                     chan struct{}
	wg                         sync.WaitGroup
}

func NewUDPServer(r *router.Router) *UDPServer {
	return &UDPServer{
		router:   r,
		sessions: make(map[string]*udpSession),
		stopCh:   make(chan struct{}),
	}
}

func (s *UDPServer) Start(addrV4, addrV6 string) error {
	if addrV4 != "" {
		uc, err := ListenTProxyUDP("udp4", addrV4)
		if err != nil {
			return err
		}
		s.conns = append(s.conns, uc)
		s.wg.Add(1)
		go s.serve(uc)
	}
	if addrV6 != "" {
		if uc, err := ListenTProxyUDP("udp6", addrV6); err == nil {
			s.conns = append(s.conns, uc)
			s.wg.Add(1)
			go s.serve(uc)
		} else {
			log.Printf("[TPROXY UDP6] skipped (%s): %v", addrV6, err)
		}
	}
	s.wg.Add(1)
	go s.reapLoop()
	return nil
}

func (s *UDPServer) Close() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		s.wg.Wait()
		return
	}
	s.closed = true
	close(s.stopCh)
	s.mu.Unlock()
	for _, c := range s.conns {
		_ = c.Close()
	}
	s.mu.Lock()
	for k, sess := range s.sessions {
		sess.close()
		delete(s.sessions, k)
	}
	s.mu.Unlock()
	s.wg.Wait()
}

func (s *UDPServer) serve(uc *net.UDPConn) {
	defer s.wg.Done()
	buf := make([]byte, 65535)
	oob := make([]byte, 1024)
	for {
		n, oobn, _, clientAddr, err := uc.ReadMsgUDP(buf, oob)
		if err != nil {
			if !errors.Is(err, net.ErrClosed) {
				s.failures.Add(1)
				log.Printf("[UDP] listener: %v", err)
			}
			return
		}
		origDst, err := ParseOrigDst(oob[:oobn])
		if err != nil {
			s.dropped.Add(1)
			continue
		}
		s.forwardPacket(clientAddr, origDst, buf[:n])
	}
}

func (s *UDPServer) forwardPacket(clientAddr, origDst *net.UDPAddr, payload []byte) {
	dstIP, ok := netip.AddrFromSlice(origDst.IP)
	if !ok {
		s.dropped.Add(1)
		return
	}
	dstIP = dstIP.Unmap()
	target := netip.AddrPortFrom(dstIP, uint16(origDst.Port)).String()
	key := clientAddr.String() + "->" + target

	now := time.Now()
	s.mu.Lock()
	sess, exists := s.sessions[key]
	if exists {
		sess.lastSeen = now
	}
	s.mu.Unlock()

	if !exists {
		dec := s.router.DecideTraffic(dstIP, "")
		mark := MarkProxy
		if dec.Action == router.ActionDirect {
			mark = MarkDirect
		}

		netw := "udp6"
		if dstIP.Is4() {
			netw = "udp4"
		}
		up, err := DialUDPMarked(netw, target, mark)
		if err != nil {
			s.reject()
			return
		}
		rep, err := DialTransparentUDPReply(origDst, clientAddr)
		if err != nil {
			s.reject()
			_ = up.Close()
			return
		}

		sess = &udpSession{
			action:    dec.Action,
			upstream:  up,
			replyConn: rep,
			lastSeen:  now,
			v6:        dstIP.Is6(),
		}
		s.mu.Lock()
		if s.closed {
			s.mu.Unlock()
			sess.close()
			return
		}
		if prev := s.sessions[key]; prev != nil {
			sess.close()
			sess = prev
			sess.lastSeen = now
		} else {
			s.sessions[key] = sess
			s.router.RecordConn("UDP", target, dec)
			// Send the first datagram before draining the connected socket.
			s.wg.Add(2)
			s.mu.Unlock()
			s.send(key, sess, payload, true)
			go s.pump(key, sess, true)
			go s.pump(key, sess, false)
			return
		}
		s.mu.Unlock()
	}
	s.send(key, sess, payload, true)
}

func (s *UDPServer) reject() { s.failures.Add(1); s.dropped.Add(1) }

func (s *UDPServer) send(key string, sess *udpSession, packet []byte, upload bool) bool {
	dst, counter := sess.upstream, &s.sent
	if !upload {
		dst, counter = sess.replyConn, &s.received
	}
	n, err := dst.Write(packet)
	if err != nil || n != len(packet) {
		if s.deleteSession(key, sess) {
			s.reject()
		}
		return false
	}
	counter.Add(1)
	s.router.RecordBytes(sess.action, n)
	return true
}

// Linux TPROXY may select the connected transparent socket for later
// datagrams in this flow. Both ingress paths must share one marked upstream.
func (s *UDPServer) pump(key string, sess *udpSession, upload bool) {
	defer s.wg.Done()
	src := sess.upstream
	if upload {
		src = sess.replyConn
	}
	buf := make([]byte, 65535)
	for {
		n, err := src.Read(buf)
		if err != nil {
			if s.deleteSession(key, sess) {
				s.failures.Add(1)
			}
			return
		}
		s.mu.Lock()
		if s.sessions[key] != sess {
			s.mu.Unlock()
			return
		}
		sess.lastSeen = time.Now()
		s.mu.Unlock()
		if !s.send(key, sess, buf[:n], upload) {
			return
		}
		if upload {
			s.recovered.Add(1)
		}
	}
}

func (sess *udpSession) close() {
	_ = sess.upstream.Close()
	_ = sess.replyConn.Close()
}

func (s *UDPServer) deleteSession(key string, target *udpSession) bool {
	s.mu.Lock()
	if s.sessions[key] != target {
		s.mu.Unlock()
		return false
	}
	delete(s.sessions, key)
	s.mu.Unlock()
	target.close()
	return true
}

func (s *UDPServer) reapLoop() {
	defer s.wg.Done()
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-s.stopCh:
			return
		case now := <-ticker.C:
			s.reap(now)
		}
	}
}

func (s *UDPServer) reap(now time.Time) {
	var expired []*udpSession
	s.mu.Lock()
	for k, sess := range s.sessions {
		if now.Sub(sess.lastSeen) >= udpIdle {
			expired = append(expired, sess)
			delete(s.sessions, k)
		}
	}
	s.mu.Unlock()
	for _, sess := range expired {
		sess.close()
		s.expired.Add(1)
	}
}

func (s *UDPServer) Stats() UDPStats {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := UDPStats{
		Active:    len(s.sessions),
		Sent:      s.sent.Load(),
		Received:  s.received.Load(),
		Recovered: s.recovered.Load(),
		Dropped:   s.dropped.Load(),
		Errors:    s.failures.Load(),
		Expired:   s.expired.Load(),
	}
	for _, sess := range s.sessions {
		if sess.v6 {
			st.V6++
		}
	}
	return st
}

func (s *UDPServer) ResetStats() {
	for _, c := range []*atomic.Uint64{&s.sent, &s.received, &s.recovered, &s.dropped, &s.failures, &s.expired} {
		c.Store(0)
	}
}
