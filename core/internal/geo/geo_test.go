package geo

import (
	"encoding/binary"
	"net/netip"
	"testing"
)

func appendVarint(b []byte, v uint64) []byte {
	var tmp [10]byte
	n := binary.PutUvarint(tmp[:], v)
	return append(b, tmp[:n]...)
}

func appendBytesField(b []byte, fieldNum int, data []byte) []byte {
	b = appendVarint(b, uint64(fieldNum<<3|2))
	b = appendVarint(b, uint64(len(data)))
	return append(b, data...)
}

func appendVarintField(b []byte, fieldNum int, val uint64) []byte {
	b = appendVarint(b, uint64(fieldNum<<3|0))
	return appendVarint(b, val)
}

func TestParseGeoIPAndMatch(t *testing.T) {
	// Build CIDR 114.114.0.0/16 and 2408:8200::/24 under country_code "CN"
	var cidrV4 []byte
	cidrV4 = appendBytesField(cidrV4, 1, []byte{114, 114, 0, 0})
	cidrV4 = appendVarintField(cidrV4, 2, 16)

	var cidrV6 []byte
	v6 := netip.MustParseAddr("2408:8200::").As16()
	cidrV6 = appendBytesField(cidrV6, 1, v6[:])
	cidrV6 = appendVarintField(cidrV6, 2, 24)

	var entryCN []byte
	entryCN = appendBytesField(entryCN, 1, []byte("CN"))
	entryCN = appendBytesField(entryCN, 2, cidrV4)
	entryCN = appendBytesField(entryCN, 2, cidrV6)

	var entryUS []byte
	var cidrUS []byte
	cidrUS = appendBytesField(cidrUS, 1, []byte{8, 8, 8, 0})
	cidrUS = appendVarintField(cidrUS, 2, 24)
	entryUS = appendBytesField(entryUS, 1, []byte("US"))
	entryUS = appendBytesField(entryUS, 2, cidrUS)

	var list []byte
	list = appendBytesField(list, 1, entryCN)
	list = appendBytesField(list, 1, entryUS)

	m, err := ParseGeoIP(list, []string{"cn"})
	if err != nil {
		t.Fatalf("ParseGeoIP failed: %v", err)
	}
	if m.Count() != 2 {
		t.Fatalf("expected 2 CIDRs, got %d", m.Count())
	}
	if !m.Match(netip.MustParseAddr("114.114.114.114")) {
		t.Fatal("expected 114.114.114.114 to match CN")
	}
	if !m.Match(netip.MustParseAddr("2408:8276:14::1")) {
		t.Fatal("expected 2408:8276:14::1 to match CN")
	}
	if m.Match(netip.MustParseAddr("8.8.8.8")) {
		t.Fatal("did not expect 8.8.8.8 to match CN")
	}
}

func TestParseGeoSiteAndMatch(t *testing.T) {
	var d1 []byte
	d1 = appendVarintField(d1, 1, domainTypeRootDomain)
	d1 = appendBytesField(d1, 2, []byte("baidu.com"))

	var d2 []byte
	d2 = appendVarintField(d2, 1, domainTypeFull)
	d2 = appendBytesField(d2, 2, []byte("exact.example.cn"))

	var d3 []byte
	d3 = appendVarintField(d3, 1, domainTypePlain)
	d3 = appendBytesField(d3, 2, []byte("wechatpay"))

	var entryCN []byte
	entryCN = appendBytesField(entryCN, 1, []byte("CN"))
	entryCN = appendBytesField(entryCN, 2, d1)
	entryCN = appendBytesField(entryCN, 2, d2)
	entryCN = appendBytesField(entryCN, 2, d3)

	var list []byte
	list = appendBytesField(list, 1, entryCN)

	m, err := ParseGeoSite(list, []string{"cn"})
	if err != nil {
		t.Fatalf("ParseGeoSite failed: %v", err)
	}
	if !m.Match("www.baidu.com.") || !m.Match("baidu.com") {
		t.Fatal("expected baidu.com suffix match")
	}
	if m.Match("notbaidu.com") {
		t.Fatal("did not expect notbaidu.com to match")
	}
	if !m.Match("exact.example.cn") || m.Match("sub.exact.example.cn") {
		t.Fatal("full domain match behavior incorrect")
	}
	if !m.Match("api.wechatpay.service") {
		t.Fatal("expected plain keyword match")
	}
}
