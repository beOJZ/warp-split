package dns

import (
	"encoding/binary"
	"net/netip"
	"testing"
)

func TestParseQueryAndAnswers(t *testing.T) {
	// Construct a DNS response for www.baidu.com -> 110.242.68.66
	var msg []byte
	msg = binary.BigEndian.AppendUint16(msg, 0x1234) // ID
	msg = binary.BigEndian.AppendUint16(msg, 0x8180) // Standard response
	msg = binary.BigEndian.AppendUint16(msg, 1)      // QDCOUNT
	msg = binary.BigEndian.AppendUint16(msg, 1)      // ANCOUNT
	msg = binary.BigEndian.AppendUint16(msg, 0)      // NSCOUNT
	msg = binary.BigEndian.AppendUint16(msg, 0)      // ARCOUNT

	// Question: www.baidu.com IN A
	msg = append(msg, 3, 'w', 'w', 'w', 5, 'b', 'a', 'i', 'd', 'u', 3, 'c', 'o', 'm', 0)
	msg = binary.BigEndian.AppendUint16(msg, 1) // A
	msg = binary.BigEndian.AppendUint16(msg, 1) // IN

	// Answer: pointer to offset 12 (0xC00C), type A, class IN, TTL 60, RDLEN 4, IP 110.242.68.66
	msg = append(msg, 0xC0, 0x0C)
	msg = binary.BigEndian.AppendUint16(msg, 1)
	msg = binary.BigEndian.AppendUint16(msg, 1)
	msg = binary.BigEndian.AppendUint32(msg, 60)
	msg = binary.BigEndian.AppendUint16(msg, 4)
	msg = append(msg, 110, 242, 68, 66)

	domain, err := ParseQueryDomain(msg)
	if err != nil {
		t.Fatalf("ParseQueryDomain error: %v", err)
	}
	if domain != "www.baidu.com" {
		t.Fatalf("expected www.baidu.com, got %q", domain)
	}

	ips := ParseAnswerIPs(msg)
	if len(ips) != 1 || ips[0] != netip.MustParseAddr("110.242.68.66") {
		t.Fatalf("unexpected answer IPs: %v", ips)
	}
}
