package tproxy

import (
	"context"
	"io"
	"log"
	"net"
	"net/netip"
	"sync"
	"time"

	"warp-split-core/internal/router"
	"warp-split-core/internal/sniff"
)

type TCPServer struct {
	router    *router.Router
	listeners []net.Listener
	wg        sync.WaitGroup
}

func NewTCPServer(r *router.Router) *TCPServer {
	return &TCPServer{router: r}
}

func (s *TCPServer) Start(addrV4, addrV6 string) error {
	if addrV4 != "" {
		ln, err := ListenTProxyTCP("tcp4", addrV4)
		if err != nil {
			return err
		}
		s.listeners = append(s.listeners, ln)
		s.wg.Add(1)
		go s.serve(ln)
	}
	if addrV6 != "" {
		if ln, err := ListenTProxyTCP("tcp6", addrV6); err == nil {
			s.listeners = append(s.listeners, ln)
			s.wg.Add(1)
			go s.serve(ln)
		} else {
			log.Printf("[TPROXY TCP6] skipped (%s): %v", addrV6, err)
		}
	}
	return nil
}

func (s *TCPServer) Close() {
	for _, ln := range s.listeners {
		_ = ln.Close()
	}
	s.wg.Wait()
}

func (s *TCPServer) serve(ln net.Listener) {
	defer s.wg.Done()
	for {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		go s.handleConn(conn)
	}
}

func (s *TCPServer) handleConn(client net.Conn) {
	defer client.Close()

	dstTCP, ok := client.LocalAddr().(*net.TCPAddr)
	if !ok || dstTCP == nil {
		return
	}
	dstIP, ok := netip.AddrFromSlice(dstTCP.IP)
	if !ok {
		return
	}
	dstIP = dstIP.Unmap()

	// Peek initial payload (up to 4KB) for TLS SNI / HTTP Host sniffing.
	buf := make([]byte, 4096)
	_ = client.SetReadDeadline(time.Now().Add(180 * time.Millisecond))
	n, readErr := client.Read(buf)
	_ = client.SetReadDeadline(time.Time{})

	var sniffed string
	if n > 0 {
		sniffed = sniff.Sniff(buf[:n])
	} else if readErr != nil {
		if ne, ok := readErr.(net.Error); !ok || !ne.Timeout() {
			return
		}
	}

	dec := s.router.DecideTraffic(dstIP, sniffed)
	mark := MarkProxy
	if dec.Action == router.ActionDirect {
		mark = MarkDirect
	}

	target := netip.AddrPortFrom(dstIP, uint16(dstTCP.Port)).String()
	s.router.RecordConn("TCP", target, dec)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	upstream, err := DialTCPMarked(ctx, target, mark)
	cancel()
	if err != nil {
		return
	}
	defer upstream.Close()

	if n > 0 {
		if _, err := upstream.Write(buf[:n]); err != nil {
			return
		}
	}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, _ = io.Copy(upstream, client)
		if tc, ok := upstream.(*net.TCPConn); ok {
			_ = tc.CloseWrite()
		}
	}()
	go func() {
		defer wg.Done()
		_, _ = io.Copy(client, upstream)
		if tc, ok := client.(*net.TCPConn); ok {
			_ = tc.CloseWrite()
		}
	}()
	wg.Wait()
}
