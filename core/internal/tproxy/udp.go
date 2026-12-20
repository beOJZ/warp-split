package tproxy

import (
	"log"
	"net"
	"net/netip"
	"sync"
	"time"

	"warp-split-core/internal/router"
)

type udpSession struct {
	action    router.Action
	upstream  net.Conn
	replyConn *net.UDPConn
	lastSeen  int64
}

type UDPServer struct {
	router   *router.Router
	conns    []*net.UDPConn
	mu       sync.Mutex
	sessions map[string]*udpSession
	stopCh   chan struct{}
	wg       sync.WaitGroup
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
	close(s.stopCh)
	for _, c := range s.conns {
		_ = c.Close()
	}
	s.mu.Lock()
	for k, sess := range s.sessions {
		_ = sess.upstream.Close()
		_ = sess.replyConn.Close()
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
			return
		}
		origDst, err := ParseOrigDst(oob[:oobn])
		if err != nil {
			continue
		}
		payload := make([]byte, n)
		copy(payload, buf[:n])
		s.forwardPacket(clientAddr, origDst, payload)
	}
}

func (s *UDPServer) forwardPacket(clientAddr, origDst *net.UDPAddr, payload []byte) {
	dstIP, ok := netip.AddrFromSlice(origDst.IP)
	if !ok {
		return
	}
	dstIP = dstIP.Unmap()
	target := netip.AddrPortFrom(dstIP, uint16(origDst.Port)).String()
	key := clientAddr.String() + "->" + target

	now := time.Now().Unix()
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
		s.router.RecordConn("UDP", target, dec)

		netw := "udp6"
		if dstIP.Is4() {
			netw = "udp4"
		}
		up, err := DialUDPMarked(netw, target, mark)
		if err != nil {
			return
		}
		rep, err := DialTransparentUDPReply(origDst, clientAddr)
		if err != nil {
			_ = up.Close()
			return
		}

		sess = &udpSession{action: dec.Action,
			upstream:  up,
			replyConn: rep,
			lastSeen:  now,
		}
		s.mu.Lock()
		if prev, dup := s.sessions[key]; dup {
			_ = up.Close()
			_ = rep.Close()
			sess = prev
			sess.lastSeen = now
		} else {
			s.sessions[key] = sess
			go s.readUpstream(key, sess)
		}
		s.mu.Unlock()
	}

	n, _ := sess.upstream.Write(payload)
	s.router.RecordBytes(sess.action, n)
}

func (s *UDPServer) readUpstream(key string, sess *udpSession) {
	buf := make([]byte, 65535)
	for {
		_ = sess.upstream.SetReadDeadline(time.Now().Add(65 * time.Second))
		n, err := sess.upstream.Read(buf)
		if err != nil {
			s.deleteSession(key, sess)
			return
		}
		s.mu.Lock()
		sess.lastSeen = time.Now().Unix()
		s.mu.Unlock()
		written, err := sess.replyConn.Write(buf[:n])
		s.router.RecordBytes(sess.action, written)
		if err != nil {
			s.deleteSession(key, sess)
			return
		}
	}
}

func (s *UDPServer) deleteSession(key string, target *udpSession) {
	s.mu.Lock()
	if cur, ok := s.sessions[key]; ok && cur == target {
		delete(s.sessions, key)
	}
	s.mu.Unlock()
	_ = target.upstream.Close()
	_ = target.replyConn.Close()
}

func (s *UDPServer) reapLoop() {
	defer s.wg.Done()
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-s.stopCh:
			return
		case <-ticker.C:
			cutoff := time.Now().Unix() - 60
			var expired []*udpSession
			s.mu.Lock()
			for k, sess := range s.sessions {
				if sess.lastSeen < cutoff {
					expired = append(expired, sess)
					delete(s.sessions, k)
				}
			}
			s.mu.Unlock()
			for _, sess := range expired {
				_ = sess.upstream.Close()
				_ = sess.replyConn.Close()
			}
		}
	}
}
