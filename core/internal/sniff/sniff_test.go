package sniff

import (
	"encoding/binary"
	"testing"
)

func buildClientHello(sni string) []byte {
	// Build server_name extension
	nameBytes := []byte(sni)
	var sniEntry []byte
	sniEntry = append(sniEntry, 0x00) // host_name
	sniEntry = binary.BigEndian.AppendUint16(sniEntry, uint16(len(nameBytes)))
	sniEntry = append(sniEntry, nameBytes...)

	var sniExtData []byte
	sniExtData = binary.BigEndian.AppendUint16(sniExtData, uint16(len(sniEntry)))
	sniExtData = append(sniExtData, sniEntry...)

	var ext []byte
	ext = binary.BigEndian.AppendUint16(ext, 0x0000)
	ext = binary.BigEndian.AppendUint16(ext, uint16(len(sniExtData)))
	ext = append(ext, sniExtData...)

	var body []byte
	body = append(body, 0x03, 0x03)              // TLS 1.2
	body = append(body, make([]byte, 32)...)     // Random
	body = append(body, 0x00)                    // SessionID len = 0
	body = append(body, 0x00, 0x02, 0x13, 0x01)  // Cipher suites
	body = append(body, 0x01, 0x00)              // Compression
	body = binary.BigEndian.AppendUint16(body, uint16(len(ext)))
	body = append(body, ext...)

	var hs []byte
	hs = append(hs, 0x01) // ClientHello
	hs = append(hs, byte(len(body)>>16), byte(len(body)>>8), byte(len(body)))
	hs = append(hs, body...)

	var rec []byte
	rec = append(rec, 0x16, 0x03, 0x01)
	rec = binary.BigEndian.AppendUint16(rec, uint16(len(hs)))
	rec = append(rec, hs...)
	return rec
}

func TestSniffTLS(t *testing.T) {
	pkt := buildClientHello("www.bilibili.com")
	got := Sniff(pkt)
	if got != "www.bilibili.com" {
		t.Fatalf("expected www.bilibili.com, got %q", got)
	}
}

func TestSniffHTTP(t *testing.T) {
	req := []byte("GET /index.html HTTP/1.1\r\nHost: www.baidu.com:80\r\nUser-Agent: test\r\n\r\n")
	got := Sniff(req)
	if got != "www.baidu.com" {
		t.Fatalf("expected www.baidu.com, got %q", got)
	}
}
