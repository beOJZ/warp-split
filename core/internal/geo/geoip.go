package geo

import (
	"fmt"
	"net/netip"
	"os"
	"strings"
)

type trieNode struct {
	child [2]*trieNode
	leaf  bool
}

func (t *trieNode) insert(bits []byte, prefix int) {
	cur := t
	maxBits := len(bits) * 8
	if prefix > maxBits {
		prefix = maxBits
	}
	if prefix < 0 {
		prefix = 0
	}
	for i := 0; i < prefix; i++ {
		if cur.leaf {
			return
		}
		bit := (bits[i/8] >> (7 - uint(i%8))) & 1
		if cur.child[bit] == nil {
			cur.child[bit] = &trieNode{}
		}
		cur = cur.child[bit]
	}
	cur.leaf = true
	cur.child[0] = nil
	cur.child[1] = nil
}

func (t *trieNode) match(bits []byte) bool {
	cur := t
	for i := 0; i < len(bits)*8; i++ {
		if cur == nil {
			return false
		}
		if cur.leaf {
			return true
		}
		bit := (bits[i/8] >> (7 - uint(i%8))) & 1
		cur = cur.child[bit]
	}
	return cur != nil && cur.leaf
}

// GeoIPMatcher matches IPv4 and IPv6 addresses against loaded GeoIP categories.
type GeoIPMatcher struct {
	v4    *trieNode
	v6    *trieNode
	count int
}

func NewGeoIPMatcher() *GeoIPMatcher {
	return &GeoIPMatcher{
		v4: &trieNode{},
		v6: &trieNode{},
	}
}

func (m *GeoIPMatcher) Count() int {
	if m == nil {
		return 0
	}
	return m.count
}

func (m *GeoIPMatcher) InsertCIDR(ip []byte, prefix int) {
	if len(ip) == 4 {
		m.v4.insert(ip, prefix)
		m.count++
	} else if len(ip) == 16 {
		m.v6.insert(ip, prefix)
		m.count++
	}
}

func (m *GeoIPMatcher) Match(addr netip.Addr) bool {
	if m == nil || !addr.IsValid() {
		return false
	}
	addr = addr.Unmap()
	if addr.Is4() {
		b := addr.As4()
		return m.v4.match(b[:])
	}
	b := addr.As16()
	return m.v6.match(b[:])
}

// IsPrivateOrReserved returns true for LAN, loopback, CGNAT, link-local, multicast, or unspecified IPs.
func IsPrivateOrReserved(addr netip.Addr) bool {
	if !addr.IsValid() {
		return true
	}
	addr = addr.Unmap()
	if addr.IsPrivate() || addr.IsLoopback() || addr.IsLinkLocalUnicast() ||
		addr.IsLinkLocalMulticast() || addr.IsMulticast() || addr.IsUnspecified() {
		return true
	}
	if addr.Is4() {
		b := addr.As4()
		// 100.64.0.0/10 (CGNAT / Cloudflare WARP virtual range)
		if b[0] == 100 && b[1] >= 64 && b[1] <= 127 {
			return true
		}
		// 0.0.0.0/8, 240.0.0.0/4 (reserved & broadcast)
		if b[0] == 0 || b[0] >= 240 {
			return true
		}
	}
	return false
}

// LoadGeoIP parses a v2ray/Loyalsoldier geoip.dat protobuf file and loads the requested country codes.
func LoadGeoIP(path string, codes []string) (*GeoIPMatcher, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return ParseGeoIP(raw, codes)
}

// ParseGeoIP parses raw geoip.dat protobuf bytes for the given lowercase country codes.
func ParseGeoIP(raw []byte, codes []string) (*GeoIPMatcher, error) {
	want := make(map[string]struct{}, len(codes))
	for _, c := range codes {
		c = strings.ToLower(strings.TrimSpace(c))
		if c != "" {
			want[c] = struct{}{}
		}
	}

	matcher := NewGeoIPMatcher()
	r := newPBReader(raw)
	for !r.eof() {
		fieldNum, wireType, err := r.readTag()
		if err != nil {
			return nil, fmt.Errorf("geoip root: %w", err)
		}
		if fieldNum == 1 && wireType == 2 {
			entryBytes, err := r.readBytes()
			if err != nil {
				return nil, fmt.Errorf("geoip entry: %w", err)
			}
			if err := parseGeoIPEntry(entryBytes, want, matcher); err != nil {
				return nil, err
			}
		} else {
			if err := r.skipField(wireType); err != nil {
				return nil, err
			}
		}
	}
	return matcher, nil
}

func parseGeoIPEntry(b []byte, want map[string]struct{}, matcher *GeoIPMatcher) error {
	r := newPBReader(b)
	var code string
	var cidrs [][]byte

	for !r.eof() {
		fieldNum, wireType, err := r.readTag()
		if err != nil {
			return err
		}
		switch {
		case fieldNum == 1 && wireType == 2:
			val, err := r.readBytes()
			if err != nil {
				return err
			}
			code = strings.ToLower(string(val))
		case fieldNum == 2 && wireType == 2:
			val, err := r.readBytes()
			if err != nil {
				return err
			}
			cidrs = append(cidrs, val)
		default:
			if err := r.skipField(wireType); err != nil {
				return err
			}
		}
	}

	if _, ok := want[code]; !ok {
		return nil
	}

	for _, cb := range cidrs {
		cr := newPBReader(cb)
		var ipBytes []byte
		var prefix uint64
		for !cr.eof() {
			fn, wt, err := cr.readTag()
			if err != nil {
				return err
			}
			switch {
			case fn == 1 && wt == 2:
				ipBytes, err = cr.readBytes()
				if err != nil {
					return err
				}
			case fn == 2 && wt == 0:
				prefix, err = cr.readVarint()
				if err != nil {
					return err
				}
			default:
				if err := cr.skipField(wt); err != nil {
					return err
				}
			}
		}
		if len(ipBytes) == 4 || len(ipBytes) == 16 {
			matcher.InsertCIDR(ipBytes, int(prefix))
		}
	}
	return nil
}
