package tproxy

import (
	"bytes"
	"io"
	"strings"
	"testing"

	"warp-split-core/internal/geo"
	"warp-split-core/internal/router"
)

func TestStreamingCounters(t *testing.T) {
	rt := router.New("bypass_cn", geo.NewGeoIPMatcher(), geo.NewGeoSiteMatcher(), nil, nil)
	var buf bytes.Buffer
	w := meter{&buf, rt, router.ActionDirect}
	if _, err := io.Copy(w, strings.NewReader("test payload")); err != nil {
		t.Fatal(err)
	}
	if n := rt.GetStats(false).DirectBytes; n != uint64(buf.Len()) {
		t.Fatal(n)
	}
	if _, err := (meter{io.Discard, rt, router.ActionProxy}).Write([]byte("123")); err != nil {
		t.Fatal(err)
	}
	if rt.GetStats(false).ProxyBytes != 3 {
		t.Fatal("tunnel counter")
	}
}
