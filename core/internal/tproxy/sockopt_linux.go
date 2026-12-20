//go:build linux

package tproxy

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"syscall"
	"time"
)

const (
	solSocket           = 1
	soReuseAddr         = 2
	soMark              = 36
	solIP               = 0
	ipTransparent       = 19
	ipRecvOrigDstAddr   = 20
	ipOrigDstAddr       = 20
	solIPv6             = 41
	ipv6V6Only          = 26
	ipv6OrigDstAddr     = 74
	ipv6RecvOrigDstAddr = 74
	ipv6Transparent     = 75

	// High-bit fwmarks above Android netd's 0x000fffff range to avoid collisions.
	MarkTproxy = 0x10000000
	MarkDirect = 0x20000000
	MarkProxy  = 0x30000000
	MarkBypass = 0x40000000
)

func setMarkControl(mark int) func(network, address string, c syscall.RawConn) error {
	return func(network, address string, c syscall.RawConn) error {
		var sockErr error
		if err := c.Control(func(fd uintptr) {
			sockErr = syscall.SetsockoptInt(int(fd), solSocket, soMark, mark)
			// Leave encapsulation headroom for large TCP writes on the VPN path.
			// Never change direct traffic, UDP, or the system interface MTU.
			if sockErr == nil && mark == MarkProxy && (network == "tcp4" || network == "tcp6" || network == "tcp") {
				_ = syscall.SetsockoptInt(int(fd), syscall.IPPROTO_TCP, syscall.TCP_MAXSEG, 1040)
			}
		}); err != nil {
			return err
		}
		return sockErr
	}
}

func DialTCPMarked(ctx context.Context, addr string, mark int) (net.Conn, error) {
	d := &net.Dialer{
		Timeout:   10 * time.Second,
		KeepAlive: 30 * time.Second,
		Control:   setMarkControl(mark),
	}
	return d.DialContext(ctx, "tcp", addr)
}

func DialUDPMarked(network, addr string, mark int) (net.Conn, error) {
	d := &net.Dialer{
		Timeout: 5 * time.Second,
		Control: setMarkControl(mark),
	}
	return d.Dial(network, addr)
}

func ListenTProxyTCP(network, addr string) (net.Listener, error) {
	lc := net.ListenConfig{
		Control: func(netw, address string, c syscall.RawConn) error {
			var sockErr error
			if err := c.Control(func(fd uintptr) {
				f := int(fd)
				if err := syscall.SetsockoptInt(f, solSocket, soReuseAddr, 1); err != nil {
					sockErr = err
					return
				}
				if err := syscall.SetsockoptInt(f, solSocket, soMark, MarkBypass); err != nil {
					sockErr = err
					return
				}
				if netw == "tcp6" {
					_ = syscall.SetsockoptInt(f, solIPv6, ipv6V6Only, 1)
					if err := syscall.SetsockoptInt(f, solIPv6, ipv6Transparent, 1); err != nil {
						sockErr = err
						return
					}
				} else {
					if err := syscall.SetsockoptInt(f, solIP, ipTransparent, 1); err != nil {
						sockErr = err
						return
					}
				}
			}); err != nil {
				return err
			}
			return sockErr
		},
	}
	return lc.Listen(context.Background(), network, addr)
}

func ListenTProxyUDP(network, addr string) (*net.UDPConn, error) {
	lc := net.ListenConfig{
		Control: func(netw, address string, c syscall.RawConn) error {
			var sockErr error
			if err := c.Control(func(fd uintptr) {
				f := int(fd)
				if err := syscall.SetsockoptInt(f, solSocket, soReuseAddr, 1); err != nil {
					sockErr = err
					return
				}
				if err := syscall.SetsockoptInt(f, solSocket, soMark, MarkBypass); err != nil {
					sockErr = err
					return
				}
				if netw == "udp6" {
					_ = syscall.SetsockoptInt(f, solIPv6, ipv6V6Only, 1)
					if err := syscall.SetsockoptInt(f, solIPv6, ipv6Transparent, 1); err != nil {
						sockErr = err
						return
					}
					if err := syscall.SetsockoptInt(f, solIPv6, ipv6RecvOrigDstAddr, 1); err != nil {
						sockErr = err
						return
					}
				} else {
					if err := syscall.SetsockoptInt(f, solIP, ipTransparent, 1); err != nil {
						sockErr = err
						return
					}
					if err := syscall.SetsockoptInt(f, solIP, ipRecvOrigDstAddr, 1); err != nil {
						sockErr = err
						return
					}
				}
			}); err != nil {
				return err
			}
			return sockErr
		},
	}
	pc, err := lc.ListenPacket(context.Background(), network, addr)
	if err != nil {
		return nil, err
	}
	uc, ok := pc.(*net.UDPConn)
	if !ok {
		_ = pc.Close()
		return nil, errors.New("not a UDPConn")
	}
	return uc, nil
}

// DialTransparentUDPReply opens a transparent UDP socket spoofing origDst as source to reply to clientAddr.
func DialTransparentUDPReply(origDst, clientAddr *net.UDPAddr) (*net.UDPConn, error) {
	network := "udp6"
	localAddr := &net.UDPAddr{IP: origDst.IP, Port: origDst.Port}
	remoteAddr := &net.UDPAddr{IP: clientAddr.IP, Port: clientAddr.Port}
	if ip4 := origDst.IP.To4(); ip4 != nil {
		network = "udp4"
		localAddr.IP = ip4
		if r4 := clientAddr.IP.To4(); r4 != nil {
			remoteAddr.IP = r4
		}
	}

	d := net.Dialer{
		LocalAddr: localAddr,
		Control: func(netw, address string, c syscall.RawConn) error {
			var sockErr error
			if err := c.Control(func(fd uintptr) {
				f := int(fd)
				if err := syscall.SetsockoptInt(f, solSocket, soReuseAddr, 1); err != nil {
					sockErr = err
					return
				}
				if err := syscall.SetsockoptInt(f, solSocket, soMark, MarkBypass); err != nil {
					sockErr = err
					return
				}
				if netw == "udp6" {
					if err := syscall.SetsockoptInt(f, solIPv6, ipv6Transparent, 1); err != nil {
						sockErr = err
						return
					}
				} else {
					if err := syscall.SetsockoptInt(f, solIP, ipTransparent, 1); err != nil {
						sockErr = err
						return
					}
				}
			}); err != nil {
				return err
			}
			return sockErr
		},
	}
	conn, err := d.Dial(network, remoteAddr.String())
	if err != nil {
		return nil, err
	}
	uc, ok := conn.(*net.UDPConn)
	if !ok {
		_ = conn.Close()
		return nil, errors.New("reply conn is not UDPConn")
	}
	return uc, nil
}

func ParseOrigDst(oob []byte) (*net.UDPAddr, error) {
	msgs, err := syscall.ParseSocketControlMessage(oob)
	if err != nil {
		return nil, err
	}
	for _, m := range msgs {
		if m.Header.Level == solIP && m.Header.Type == ipOrigDstAddr && len(m.Data) >= 8 {
			port := int(binary.BigEndian.Uint16(m.Data[2:4]))
			ip := make(net.IP, 4)
			copy(ip, m.Data[4:8])
			return &net.UDPAddr{IP: ip, Port: port}, nil
		}
		if m.Header.Level == solIPv6 && m.Header.Type == ipv6OrigDstAddr && len(m.Data) >= 24 {
			port := int(binary.BigEndian.Uint16(m.Data[2:4]))
			ip := make(net.IP, 16)
			copy(ip, m.Data[8:24])
			return &net.UDPAddr{IP: ip, Port: port}, nil
		}
	}
	return nil, fmt.Errorf("orig dst address not found in OOB (%d bytes)", len(oob))
}
