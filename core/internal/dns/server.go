package dns

import (
	"encoding/binary"
	"errors"
	"io"
	"log"
	"net"
	"net/netip"
	"strings"
	"sync"
	"time"

	"warp-split-core/internal/router"
	"warp-split-core/internal/tproxy"
)

type Config struct {
	ListenV4         string
	ListenV6         string
	DirectUpstreams  []string
	ProxyUpstreams   []string
}

type Server struct {
	cfg    Config
	router *router.Router

	udpConns []*net.UDPConn
	tcpLns   []net.Listener
	wg       sync.WaitGroup
}

func NewServer(cfg Config, r *router.Router) *Server {
	if len(cfg.DirectUpstreams) == 0 {
		cfg.DirectUpstreams = []string{"223.5.5.5:53", "119.29.29.29:53"}
	}
	if len(cfg.ProxyUpstreams) == 0 {
		cfg.ProxyUpstreams = []string{"1.1.1.1:53", "8.8.8.8:53"}
	}
	return &Server{cfg: cfg, router: r}
}

func (s *Server) Start() error {
	if s.cfg.ListenV4 != "" {
		if err := s.listenUDP("udp4", s.cfg.ListenV4); err != nil {
			return err
		}
		if err := s.listenTCP("tcp4", s.cfg.ListenV4); err != nil {
			return err
		}
	}
	if s.cfg.ListenV6 != "" {
		if err := s.listenUDP("udp6", s.cfg.ListenV6); err != nil {
			log.Printf("[DNS UDP6] skipped (%s): %v", s.cfg.ListenV6, err)
		}
		if err := s.listenTCP("tcp6", s.cfg.ListenV6); err != nil {
			log.Printf("[DNS TCP6] skipped (%s): %v", s.cfg.ListenV6, err)
		}
	}
	return nil
}

func (s *Server) Close() {
	for _, uc := range s.udpConns {
		_ = uc.Close()
	}
	for _, ln := range s.tcpLns {
		_ = ln.Close()
	}
	s.wg.Wait()
}

func (s *Server) listenUDP(network, addr string) error {
	ua, err := net.ResolveUDPAddr(network, addr)
	if err != nil {
		return err
	}
	uc, err := net.ListenUDP(network, ua)
	if err != nil {
		return err
	}
	s.udpConns = append(s.udpConns, uc)
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		buf := make([]byte, 4096)
		for {
			n, remote, err := uc.ReadFromUDP(buf)
			if err != nil {
				return
			}
			req := make([]byte, n)
			copy(req, buf[:n])
			go func() {
				resp, err := s.handleQuery(req, false)
				if err == nil && len(resp) > 0 {
					_, _ = uc.WriteToUDP(resp, remote)
				}
			}()
		}
	}()
	return nil
}

func (s *Server) listenTCP(network, addr string) error {
	ln, err := net.Listen(network, addr)
	if err != nil {
		return err
	}
	s.tcpLns = append(s.tcpLns, ln)
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go s.handleTCPConn(conn)
		}
	}()
	return nil
}

func (s *Server) handleTCPConn(conn net.Conn) {
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(8 * time.Second))
	var lenBuf [2]byte
	if _, err := io.ReadFull(conn, lenBuf[:]); err != nil {
		return
	}
	qLen := int(binary.BigEndian.Uint16(lenBuf[:]))
	if qLen == 0 || qLen > 65535 {
		return
	}
	req := make([]byte, qLen)
	if _, err := io.ReadFull(conn, req); err != nil {
		return
	}
	resp, err := s.handleQuery(req, true)
	if err != nil || len(resp) == 0 {
		return
	}
	binary.BigEndian.PutUint16(lenBuf[:], uint16(len(resp)))
	_, _ = conn.Write(lenBuf[:])
	_, _ = conn.Write(resp)
}

func (s *Server) handleQuery(req []byte, useTCP bool) ([]byte, error) {
	domain, _ := ParseQueryDomain(req)
	dec := s.router.DecideDomain(domain)

	upstreams := s.cfg.ProxyUpstreams
	mark := tproxy.MarkProxy
	if dec.Action == router.ActionDirect {
		upstreams = s.cfg.DirectUpstreams
		mark = tproxy.MarkDirect
	}

	var resp []byte
	var lastErr error
	for _, up := range upstreams {
		if useTCP {
			resp, lastErr = exchangeTCP(up, req, mark)
		} else {
			resp, lastErr = exchangeUDP(up, req, mark)
		}
		if lastErr == nil && len(resp) >= 12 {
			break
		}
	}
	if lastErr != nil {
		return nil, lastErr
	}

	ips := ParseAnswerIPs(resp)
	s.router.RecordDNS(ips, dec)
	return resp, nil
}

func exchangeUDP(upstream string, req []byte, mark int) ([]byte, error) {
	conn, err := tproxy.DialUDPMarked("udp", upstream, mark)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
	if _, err := conn.Write(req); err != nil {
		return nil, err
	}
	buf := make([]byte, 4096)
	n, err := conn.Read(buf)
	if err != nil {
		return nil, err
	}
	return buf[:n], nil
}

func exchangeTCP(upstream string, req []byte, mark int) ([]byte, error) {
	conn, err := tproxy.DialUDPMarked("tcp", upstream, mark)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(4 * time.Second))
	var lenBuf [2]byte
	binary.BigEndian.PutUint16(lenBuf[:], uint16(len(req)))
	if _, err := conn.Write(lenBuf[:]); err != nil {
		return nil, err
	}
	if _, err := conn.Write(req); err != nil {
		return nil, err
	}
	if _, err := io.ReadFull(conn, lenBuf[:]); err != nil {
		return nil, err
	}
	respLen := int(binary.BigEndian.Uint16(lenBuf[:]))
	if respLen == 0 || respLen > 65535 {
		return nil, errors.New("invalid tcp dns response length")
	}
	resp := make([]byte, respLen)
	if _, err := io.ReadFull(conn, resp); err != nil {
		return nil, err
	}
	return resp, nil
}

// ParseQueryDomain extracts the first QNAME from a raw RFC 1035 DNS message.
func ParseQueryDomain(msg []byte) (string, error) {
	if len(msg) < 12 {
		return "", errors.New("dns message too short")
	}
	qdCount := binary.BigEndian.Uint16(msg[4:6])
	if qdCount == 0 {
		return "", errors.New("dns message has no questions")
	}
	name, _, err := readName(msg, 12)
	return name, err
}

// ParseAnswerIPs extracts A and AAAA record IPs from a raw RFC 1035 DNS response.
func ParseAnswerIPs(msg []byte) []netip.Addr {
	if len(msg) < 12 {
		return nil
	}
	qdCount := int(binary.BigEndian.Uint16(msg[4:6]))
	anCount := int(binary.BigEndian.Uint16(msg[6:8]))
	if anCount == 0 {
		return nil
	}
	off := 12
	for i := 0; i < qdCount; i++ {
		next, err := skipName(msg, off)
		if err != nil || next+4 > len(msg) {
			return nil
		}
		off = next + 4
	}
	ips := make([]netip.Addr, 0, anCount)
	for i := 0; i < anCount; i++ {
		next, err := skipName(msg, off)
		if err != nil || next+10 > len(msg) {
			break
		}
		rtype := binary.BigEndian.Uint16(msg[next : next+2])
		rdlen := int(binary.BigEndian.Uint16(msg[next+8 : next+10]))
		rdataOff := next + 10
		if rdataOff+rdlen > len(msg) {
			break
		}
		if rtype == 1 && rdlen == 4 {
			var b [4]byte
			copy(b[:], msg[rdataOff:rdataOff+4])
			ips = append(ips, netip.AddrFrom4(b))
		} else if rtype == 28 && rdlen == 16 {
			var b [16]byte
			copy(b[:], msg[rdataOff:rdataOff+16])
			ips = append(ips, netip.AddrFrom16(b))
		}
		off = rdataOff + rdlen
	}
	return ips
}

func readName(msg []byte, offset int) (string, int, error) {
	var labels []string
	cur := offset
	endOff := -1
	jumps := 0

	for {
		if cur >= len(msg) {
			return "", 0, errors.New("dns name truncated")
		}
		l := int(msg[cur])
		if l == 0 {
			if endOff == -1 {
				endOff = cur + 1
			}
			break
		}
		if l&0xC0 == 0xC0 {
			if cur+1 >= len(msg) {
				return "", 0, errors.New("dns pointer truncated")
			}
			if endOff == -1 {
				endOff = cur + 2
			}
			ptr := int(binary.BigEndian.Uint16(msg[cur:cur+2]) & 0x3FFF)
			jumps++
			if jumps > 16 || ptr >= len(msg) {
				return "", 0, errors.New("dns pointer loop")
			}
			cur = ptr
			continue
		}
		cur++
		if cur+l > len(msg) {
			return "", 0, errors.New("dns label out of bounds")
		}
		labels = append(labels, strings.ToLower(string(msg[cur:cur+l])))
		cur += l
	}
	return strings.Join(labels, "."), endOff, nil
}

func skipName(msg []byte, offset int) (int, error) {
	cur := offset
	for {
		if cur >= len(msg) {
			return 0, errors.New("dns skip truncated")
		}
		l := int(msg[cur])
		if l == 0 {
			return cur + 1, nil
		}
		if l&0xC0 == 0xC0 {
			if cur+1 >= len(msg) {
				return 0, errors.New("dns skip pointer truncated")
			}
			return cur + 2, nil
		}
		cur += 1 + l
	}
}
