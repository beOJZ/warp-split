package geo

import (
	"fmt"
	"os"
	"regexp"
	"strings"
)

// Domain matching types matching v2ray routercommon.Domain.Type.
const (
	domainTypePlain      = 0
	domainTypeRegex      = 1
	domainTypeRootDomain = 2
	domainTypeFull       = 3
)

// GeoSiteMatcher matches domains against loaded GeoSite categories.
type GeoSiteMatcher struct {
	full    map[string]struct{}
	root    map[string]struct{}
	plain   []string
	regexps []*regexp.Regexp
	count   int
}

func NewGeoSiteMatcher() *GeoSiteMatcher {
	return &GeoSiteMatcher{
		full: make(map[string]struct{}),
		root: make(map[string]struct{}),
	}
}

func (m *GeoSiteMatcher) Count() int {
	if m == nil {
		return 0
	}
	return m.count
}

func NormalizeDomain(d string) string {
	d = strings.TrimSpace(strings.ToLower(d))
	d = strings.TrimSuffix(d, ".")
	return d
}

// AddRule adds a custom domain rule. Supports prefixes "full:", "keyword:", or default suffix/root domain.
func (m *GeoSiteMatcher) AddRule(rule string) {
	rule = strings.TrimSpace(strings.ToLower(rule))
	if rule == "" || strings.HasPrefix(rule, "#") {
		return
	}
	switch {
	case strings.HasPrefix(rule, "full:"):
		d := NormalizeDomain(strings.TrimPrefix(rule, "full:"))
		if d != "" {
			m.full[d] = struct{}{}
			m.count++
		}
	case strings.HasPrefix(rule, "keyword:"):
		kw := strings.TrimSpace(strings.TrimPrefix(rule, "keyword:"))
		if kw != "" {
			m.plain = append(m.plain, kw)
			m.count++
		}
	default:
		d := NormalizeDomain(strings.TrimPrefix(rule, "domain:"))
		d = strings.TrimPrefix(d, ".")
		if d != "" {
			m.root[d] = struct{}{}
			m.count++
		}
	}
}

func (m *GeoSiteMatcher) addDomain(dtype int, val string) {
	val = strings.TrimSpace(val)
	if val == "" {
		return
	}
	switch dtype {
	case domainTypeFull:
		m.full[NormalizeDomain(val)] = struct{}{}
		m.count++
	case domainTypeRootDomain:
		d := strings.TrimPrefix(NormalizeDomain(val), ".")
		if d != "" {
			m.root[d] = struct{}{}
			m.count++
		}
	case domainTypePlain:
		m.plain = append(m.plain, strings.ToLower(val))
		m.count++
	case domainTypeRegex:
		if re, err := regexp.Compile(val); err == nil {
			m.regexps = append(m.regexps, re)
			m.count++
		}
	}
}

func (m *GeoSiteMatcher) Match(domain string) bool {
	if m == nil || m.count == 0 {
		return false
	}
	d := NormalizeDomain(domain)
	if d == "" {
		return false
	}
	if _, ok := m.full[d]; ok {
		return true
	}
	// Walk label boundaries for O(labels) suffix matching:
	// e.g. "a.b.baidu.com" checks "a.b.baidu.com", "b.baidu.com", "baidu.com", "com".
	cur := d
	for {
		if _, ok := m.root[cur]; ok {
			return true
		}
		idx := strings.IndexByte(cur, '.')
		if idx < 0 {
			break
		}
		cur = cur[idx+1:]
	}
	for _, kw := range m.plain {
		if strings.Contains(d, kw) {
			return true
		}
	}
	for _, re := range m.regexps {
		if re.MatchString(d) {
			return true
		}
	}
	return false
}

// LoadGeoSite parses a v2ray/Loyalsoldier geosite.dat protobuf file and loads the requested categories.
func LoadGeoSite(path string, codes []string) (*GeoSiteMatcher, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return ParseGeoSite(raw, codes)
}

// ParseGeoSite parses raw geosite.dat protobuf bytes for the given lowercase category codes.
func ParseGeoSite(raw []byte, codes []string) (*GeoSiteMatcher, error) {
	want := make(map[string]struct{}, len(codes))
	for _, c := range codes {
		c = strings.ToLower(strings.TrimSpace(c))
		if c != "" {
			want[c] = struct{}{}
		}
	}

	matcher := NewGeoSiteMatcher()
	r := newPBReader(raw)
	for !r.eof() {
		fieldNum, wireType, err := r.readTag()
		if err != nil {
			return nil, fmt.Errorf("geosite root: %w", err)
		}
		if fieldNum == 1 && wireType == 2 {
			entryBytes, err := r.readBytes()
			if err != nil {
				return nil, fmt.Errorf("geosite entry: %w", err)
			}
			if err := parseGeoSiteEntry(entryBytes, want, matcher); err != nil {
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

func parseGeoSiteEntry(b []byte, want map[string]struct{}, matcher *GeoSiteMatcher) error {
	r := newPBReader(b)
	var code string
	var domains [][]byte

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
			domains = append(domains, val)
		default:
			if err := r.skipField(wireType); err != nil {
				return err
			}
		}
	}

	if _, ok := want[code]; !ok {
		return nil
	}

	for _, db := range domains {
		dr := newPBReader(db)
		var dtype uint64
		var val string
		for !dr.eof() {
			fn, wt, err := dr.readTag()
			if err != nil {
				return err
			}
			switch {
			case fn == 1 && wt == 0:
				dtype, err = dr.readVarint()
				if err != nil {
					return err
				}
			case fn == 2 && wt == 2:
				vb, err := dr.readBytes()
				if err != nil {
					return err
				}
				val = string(vb)
			default:
				if err := dr.skipField(wt); err != nil {
					return err
				}
			}
		}
		if val != "" {
			matcher.addDomain(int(dtype), val)
		}
	}
	return nil
}
