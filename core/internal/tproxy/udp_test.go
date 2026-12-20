package tproxy

import (
	"bytes"
	"net"
	"testing"
	"time"

	"warp-split-core/internal/geo"
	"warp-split-core/internal/router"
)

func udpPair(t *testing.T, network, host string) (*net.UDPConn, *net.UDPConn) {
	t.Helper()
	peer, err := net.ListenUDP(network, &net.UDPAddr{IP: net.ParseIP(host)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { peer.Close() })
	conn, err := net.DialUDP(network, nil, peer.LocalAddr().(*net.UDPAddr))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return peer, conn
}

func TestConnectedClientDatagrams(t *testing.T) {
	for network, host := range map[string]string{"udp4": "127.0.0.1", "udp6": "::1"} {
		t.Run(network, func(t *testing.T) {
			client, reply := udpPair(t, network, host)
			remote, up := udpPair(t, network, host)
			rt := router.New("bypass_cn", geo.NewGeoIPMatcher(), geo.NewGeoSiteMatcher(), nil, nil)
			s := NewUDPServer(rt)
			defer s.Close()
			sess := &udpSession{action: router.ActionProxy, upstream: up, replyConn: reply, lastSeen: time.Now().Add(-2 * udpIdle), v6: network == "udp6"}
			src, dst := client.LocalAddr().(*net.UDPAddr), remote.LocalAddr().(*net.UDPAddr)
			key := src.String() + "->" + dst.String()
			s.sessions[key] = sess
			s.wg.Add(2)
			go s.pump(key, sess, true)
			go s.pump(key, sess, false)
			read := func(c, wantFrom *net.UDPConn, p []byte) {
				t.Helper()
				buf := make([]byte, 2048)
				c.SetReadDeadline(time.Now().Add(2 * time.Second))
				n, from, err := c.ReadFromUDP(buf)
				if err != nil || from.String() != wantFrom.LocalAddr().String() || !bytes.Equal(buf[:n], p) {
					t.Fatalf("got %d bytes from %v: %v", n, from, err)
				}
			}
			p := bytes.Repeat([]byte{0xa5}, 1350)
			// First packet arrives at the listener; the rest arrive at the connected socket.
			s.forwardPacket(src, dst, p)
			read(remote, up, p)
			for i := 0; i < 32; i++ {
				p[0] = byte(i)
				if _, err := client.WriteToUDP(p, reply.LocalAddr().(*net.UDPAddr)); err != nil {
					t.Fatal(err)
				}
				read(remote, up, p)
			}
			s.reap(time.Now().Add(udpIdle / 2))
			if _, err := remote.WriteToUDP(p, up.LocalAddr().(*net.UDPAddr)); err != nil {
				t.Fatal(err)
			}
			read(client, reply, p)
			deadline := time.Now().Add(time.Second)
			for s.Stats().Received != 1 && time.Now().Before(deadline) {
				time.Sleep(time.Millisecond)
			}
			st := s.Stats()
			if st.Active != 1 || st.Sent != 33 || st.Received != 1 || st.Recovered != 32 || st.Errors+st.Dropped != 0 || (st.V6 == 1) != sess.v6 {
				t.Fatal(st)
			}
			s.ResetStats()
			if st := s.Stats(); st.Active != 1 || st.Sent+st.Received+st.Recovered != 0 {
				t.Fatal(st)
			}
			s.reap(time.Now().Add(2 * udpIdle))
			s.Close()
			if st := s.Stats(); st.Active != 0 || st.Errors != 0 || st.Expired != 1 {
				t.Fatal(st)
			}
		})
	}
}

func TestUDPFailureAndReplacement(t *testing.T) {
	_, reply := udpPair(t, "udp4", "127.0.0.1")
	_, up := udpPair(t, "udp4", "127.0.0.1")
	s := NewUDPServer(nil)
	defer s.Close()
	sess := &udpSession{upstream: up, replyConn: reply}
	s.sessions["x"] = sess
	if s.deleteSession("x", &udpSession{}) {
		t.Fatal("removed replacement")
	}
	up.Close()
	if s.send("x", sess, []byte("x"), true) {
		t.Fatal("write succeeded")
	}
	if st := s.Stats(); st.Active != 0 || st.Errors != 1 || st.Dropped != 1 {
		t.Fatal(st)
	}
}
