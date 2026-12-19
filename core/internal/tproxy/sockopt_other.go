//go:build !linux

package tproxy

import (
	"context"
	"errors"
	"net"
	"time"
)

const (
	MarkTproxy = 0x10000000
	MarkDirect = 0x20000000
	MarkProxy  = 0x30000000
	MarkBypass = 0x40000000
)

func DialTCPMarked(ctx context.Context, addr string, mark int) (net.Conn, error) {
	d := &net.Dialer{Timeout: 10 * time.Second}
	return d.DialContext(ctx, "tcp", addr)
}

func DialUDPMarked(network, addr string, mark int) (net.Conn, error) {
	d := &net.Dialer{Timeout: 5 * time.Second}
	return d.Dial(network, addr)
}

func ListenTProxyTCP(network, addr string) (net.Listener, error) {
	return nil, errors.New("TPROXY is only supported on Linux")
}

func ListenTProxyUDP(network, addr string) (*net.UDPConn, error) {
	return nil, errors.New("TPROXY is only supported on Linux")
}

func DialTransparentUDPReply(origDst, clientAddr *net.UDPAddr) (*net.UDPConn, error) {
	return nil, errors.New("TPROXY is only supported on Linux")
}

func ParseOrigDst(oob []byte) (*net.UDPAddr, error) {
	return nil, errors.New("TPROXY is only supported on Linux")
}
