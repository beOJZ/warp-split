package sniff

import (
	"bytes"
	"encoding/binary"
	"net/netip"
	"strings"
)

// Sniff attempts to extract the target domain from a TLS ClientHello (SNI) or HTTP Host header.
func Sniff(data []byte) string {
	if len(data) < 5 {
		return ""
	}
	if host := sniffTLS(data); host != "" {
		return host
	}
	return sniffHTTP(data)
}

func sniffTLS(data []byte) string {
	// TLS Record Header: ContentType(1)=0x16, Version(2)=0x03xx, Length(2)
	if len(data) < 43 || data[0] != 0x16 || data[1] != 0x03 {
		return ""
	}
	recordLen := int(binary.BigEndian.Uint16(data[3:5]))
	end := 5 + recordLen
	if end > len(data) {
		end = len(data)
	}
	// Handshake Header: HandshakeType(1)=0x01 (ClientHello), Length(3)
	if data[5] != 0x01 {
		return ""
	}
	// Skip HandshakeType(1) + Length(3) + ClientVersion(2) + Random(32)
	pos := 5 + 1 + 3 + 2 + 32
	if pos+1 > end {
		return ""
	}
	// Session ID
	sessLen := int(data[pos])
	pos += 1 + sessLen
	if pos+2 > end {
		return ""
	}
	// Cipher Suites
	cipherLen := int(binary.BigEndian.Uint16(data[pos : pos+2]))
	pos += 2 + cipherLen
	if pos+1 > end {
		return ""
	}
	// Compression Methods
	compLen := int(data[pos])
	pos += 1 + compLen
	if pos+2 > end {
		return ""
	}
	// Extensions
	extTotalLen := int(binary.BigEndian.Uint16(data[pos : pos+2]))
	pos += 2
	extEnd := pos + extTotalLen
	if extEnd > end {
		extEnd = end
	}

	for pos+4 <= extEnd {
		extType := binary.BigEndian.Uint16(data[pos : pos+2])
		extLen := int(binary.BigEndian.Uint16(data[pos+2 : pos+4]))
		pos += 4
		if pos+extLen > extEnd {
			break
		}
		if extType == 0x0000 { // server_name (SNI)
			if extLen < 2 {
				return ""
			}
			listLen := int(binary.BigEndian.Uint16(data[pos : pos+2]))
			spos := pos + 2
			send := spos + listLen
			if send > pos+extLen {
				send = pos + extLen
			}
			for spos+3 <= send {
				nameType := data[spos]
				nameLen := int(binary.BigEndian.Uint16(data[spos+1 : spos+3]))
				spos += 3
				if spos+nameLen > send {
					break
				}
				if nameType == 0x00 { // host_name
					return sanitizeHost(string(data[spos : spos+nameLen]))
				}
				spos += nameLen
			}
		}
		pos += extLen
	}
	return ""
}

var httpMethods = [][]byte{
	[]byte("GET "),
	[]byte("POST "),
	[]byte("HEAD "),
	[]byte("PUT "),
	[]byte("DELETE "),
	[]byte("OPTIONS "),
	[]byte("PATCH "),
	[]byte("CONNECT "),
}

func sniffHTTP(data []byte) string {
	isHTTP := false
	for _, m := range httpMethods {
		if bytes.HasPrefix(data, m) {
			isHTTP = true
			break
		}
	}
	if !isHTTP {
		return ""
	}
	head := data
	if idx := bytes.Index(data, []byte("\r\n\r\n")); idx > 0 {
		head = data[:idx]
	}
	lines := bytes.Split(head, []byte("\r\n"))
	for i := 1; i < len(lines); i++ {
		line := string(lines[i])
		if len(line) > 5 && strings.EqualFold(line[:5], "Host:") {
			return sanitizeHost(line[5:])
		}
	}
	return ""
}

func sanitizeHost(h string) string {
	h = strings.TrimSpace(strings.ToLower(h))
	h = strings.TrimSuffix(h, ".")
	if h == "" {
		return ""
	}
	// Strip IPv6 bracket or host:port
	if strings.HasPrefix(h, "[") {
		return ""
	}
	if idx := strings.LastIndexByte(h, ':'); idx > 0 {
		h = h[:idx]
	}
	if _, err := netip.ParseAddr(h); err == nil {
		return ""
	}
	return h
}
