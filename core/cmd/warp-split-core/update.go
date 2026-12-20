package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"warp-split-core/internal/geo"
)

const releaseAPI = "https://api.github.com/repos/Loyalsoldier/v2ray-rules-dat/releases/latest"
const assetPrefix = "https://github.com/Loyalsoldier/v2ray-rules-dat/releases/download/"

type asset struct {
	Name    string
	Size    int64
	Digest  string
	Updated time.Time `json:"updated_at"`
	URL     string    `json:"browser_download_url"`
}
type entry struct {
	Name    string
	Size    int64
	Latest  time.Time
	Local   time.Time
	Current bool
}
type progress struct {
	Phase, File, Message string
	Done, Total          int64
	Changed              int
	Checked              time.Time
	Files                []entry
}
type fetchFunc func(string, io.Writer) error

// Android's system curl uses the platform resolver and CA store.
func fetch(url string, w io.Writer) error {
	cmd := exec.Command("curl", "-q", "-fsSL", "--proto", "=https", "--connect-timeout", "12", "--max-time", "150", "-A", "WARP-Split/"+version, url)
	cmd.Stdout = w
	var errOut bytes.Buffer
	cmd.Stderr = &errOut
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("下载失败 %w %s", err, strings.TrimSpace(errOut.String()))
	}
	return nil
}
func fileHash(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	h := sha256.New()
	if _, err = io.Copy(h, f); err != nil {
		return ""
	}
	return "sha256:" + hex.EncodeToString(h.Sum(nil))
}
func atomicJSON(path string, p progress) error {
	data, err := json.Marshal(p)
	if err != nil {
		return err
	}
	if err = os.WriteFile(path+".tmp", data, 0600); err != nil {
		return err
	}
	return os.Rename(path+".tmp", path)
}

type counter struct {
	dst    io.Writer
	remain int64
	tick   func(int64)
}

func (c *counter) Write(b []byte) (int, error) {
	if int64(len(b)) > c.remain {
		return 0, errors.New("文件超出预期大小")
	}
	n, err := c.dst.Write(b)
	c.remain -= int64(n)
	if c.tick != nil {
		c.tick(int64(n))
	}
	return n, err
}
func validateDB(name, path string) error {
	tags := []string{"cn", "private"}
	if name == "geoip.dat" {
		x, err := geo.LoadGeoIP(path, tags)
		if err != nil {
			return err
		}
		if x.Count() > 0 {
			return nil
		}
	} else {
		x, err := geo.LoadGeoSite(path, tags)
		if err != nil {
			return err
		}
		if x.Count() > 0 {
			return nil
		}
	}
	return errors.New("规则库缺少有效规则")
}
func syncGeo(dir string, apply bool, get fetchFunc, validate func(string, string) error) (err error) {
	path := filepath.Join(dir, "progress.json")
	p := progress{Phase: "checking", Checked: time.Now()}
	report := func() { _ = atomicJSON(path, p) }
	if err = atomicJSON(path, p); err != nil {
		return err
	}
	defer func() {
		if err != nil {
			p.Phase = "error"
			p.Message = err.Error()
			report()
		}
	}()
	var body bytes.Buffer
	if err = get(releaseAPI, &counter{dst: &body, remain: 2 << 20}); err != nil {
		return err
	}
	var release struct{ Assets []asset }
	if err = json.Unmarshal(body.Bytes(), &release); err != nil {
		return err
	}
	var todo []asset
	for _, name := range []string{"geoip.dat", "geosite.dat"} {
		var a asset
		for _, item := range release.Assets {
			if item.Name == name {
				a = item
				break
			}
		}
		if !strings.HasPrefix(a.URL, assetPrefix) || !strings.HasSuffix(a.URL, "/"+name) || a.Size <= 0 || a.Size > 128<<20 || a.Updated.IsZero() || len(a.Digest) != 71 || !strings.HasPrefix(a.Digest, "sha256:") {
			return fmt.Errorf("%s 发布信息不完整", name)
		}
		if _, err = hex.DecodeString(a.Digest[7:]); err != nil {
			return err
		}
		dest := filepath.Join(dir, name)
		e := entry{Name: name, Size: a.Size, Latest: a.Updated}
		if st, statErr := os.Stat(dest); statErr == nil {
			e.Local = st.ModTime()
			e.Current = st.Size() == a.Size && fileHash(dest) == a.Digest
		}
		if !e.Current {
			todo = append(todo, a)
			p.Total += a.Size
		}
		p.Files = append(p.Files, e)
	}
	if len(todo) == 0 {
		p.Phase = "current"
		report()
		return nil
	}
	if !apply {
		p.Phase = "available"
		report()
		return nil
	}
	var last time.Time
	for _, a := range todo {
		p.File = a.Name
		p.Phase = "downloading"
		report()
		stage := filepath.Join(dir, a.Name+".part")
		defer os.Remove(stage)
		f, openErr := os.OpenFile(stage, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
		if openErr != nil {
			return openErr
		}
		c := &counter{dst: f, remain: a.Size, tick: func(n int64) {
			p.Done += n
			if time.Since(last) >= 200*time.Millisecond {
				report()
				last = time.Now()
			}
		}}
		err = get(a.URL, c)
		closeErr := f.Close()
		if err != nil {
			return err
		}
		if closeErr != nil {
			return closeErr
		}
		p.Phase = "verifying"
		report()
		if c.remain != 0 || fileHash(stage) != a.Digest {
			return fmt.Errorf("%s SHA-256 校验失败", a.Name)
		}
		if err = validate(a.Name, stage); err != nil {
			return err
		}
	}
	// Stage both files before switching. Keep the previous inode for rollback.
	var installed []string
	defer func() {
		for _, dest := range installed {
			if err != nil {
				if _, e := os.Stat(dest + ".prev"); e == nil {
					_ = os.Rename(dest+".prev", dest)
				} else {
					_ = os.Remove(dest)
				}
			} else {
				_ = os.Remove(dest + ".prev")
			}
		}
	}()
	for _, a := range todo {
		dest := filepath.Join(dir, a.Name)
		if err = os.Remove(dest + ".prev"); err != nil && !os.IsNotExist(err) {
			return err
		}
		if _, e := os.Stat(dest); e == nil {
			if err = os.Link(dest, dest+".prev"); err != nil {
				return err
			}
		} else if !os.IsNotExist(e) {
			return e
		}
		if err = os.Rename(dest+".part", dest); err != nil {
			_ = os.Remove(dest + ".prev")
			return err
		}
		installed = append(installed, dest)
	}
	for i := range p.Files {
		p.Files[i].Current = true
		p.Files[i].Local = p.Files[i].Latest
	}
	p.Phase = "updated"
	p.Changed = len(todo)
	p.File = ""
	return atomicJSON(path, p)
}
