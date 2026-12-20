package main

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestUpdate(t *testing.T) {
	dir := t.TempDir()
	ip := filepath.Join(dir, "geoip.dat")
	site := filepath.Join(dir, "geosite.dat")
	put := func(file, value string) {
		t.Helper()
		if err := os.WriteFile(file, []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	put(ip, "aaa")
	put(site, "old")
	data := map[string]string{"geoip.dat": "aaa", "geosite.dat": "bbb"}
	var assets []asset
	for name, b := range data {
		assets = append(assets, asset{Name: name, Digest: fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(b))), Updated: time.Now(), URL: assetPrefix + "test/" + name, Size: 3})
	}
	downloads := 0
	get := func(url string, w io.Writer) error {
		if url == releaseAPI {
			return json.NewEncoder(w).Encode(map[string]any{"assets": assets})
		}
		downloads++
		_, err := io.WriteString(w, data[url[strings.LastIndex(url, "/")+1:]])
		return err
	}
	run := func(apply bool, want string, n int) {
		t.Helper()
		err := syncGeo(dir, apply, get, func(name, path string) error { return nil })
		var p progress
		b, _ := os.ReadFile(filepath.Join(dir, "progress.json"))
		if json.Unmarshal(b, &p) != nil || p.Phase != want || downloads != n || (err != nil) != (want == "error") {
			t.Fatalf("phase=%s downloads=%d err=%v", p.Phase, downloads, err)
		}
	}
	run(false, "available", 0)
	run(true, "updated", 1)
	run(true, "current", 1)
	put(ip, "old")
	put(site, "old")
	data["geosite.dat"] = "bad"
	run(true, "error", 3)
	for _, name := range []string{ip, site} {
		if b, _ := os.ReadFile(name); string(b) != "old" {
			t.Fatal("partial install")
		}
	}
	data["geosite.dat"] = "bbb"
	run(true, "updated", 5)
	run(true, "current", 5)
}
