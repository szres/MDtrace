// Package safari reads cookies from Safari's Cookies.binarycookies store.
//
// File layout: "cook" magic, big-endian page count and page sizes, then pages.
// Each page holds little-endian cookie records whose string fields (domain, name,
// path, value) are NUL-terminated at offsets relative to the record start, and whose
// expiry is a float64 in Mac absolute time (seconds since 2001-01-01 UTC).
package safari

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type Cookie struct {
	Domain  string
	Name    string
	Path    string
	Value   string
	Expires time.Time
}

var macEpoch = time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC)

const (
	pageMagic        = 0x00000100
	cookieHeaderSize = 56
)

// DefaultPath is where sandboxed Safari (macOS 10.14+) stores its cookies.
func DefaultPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "Library", "Containers", "com.apple.Safari", "Data", "Library", "Cookies", "Cookies.binarycookies"), nil
}

func ReadFile(path string) ([]Cookie, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrPermission) {
			return nil, fmt.Errorf("read Safari cookies (grant Full Disk Access to this program): %w", err)
		}
		return nil, fmt.Errorf("read Safari cookies: %w", err)
	}
	return Parse(raw)
}

func Parse(raw []byte) ([]Cookie, error) {
	if len(raw) < 8 || string(raw[:4]) != "cook" {
		return nil, errors.New("not a Safari binarycookies file")
	}
	numPages := int(binary.BigEndian.Uint32(raw[4:8]))
	sizesEnd := 8 + 4*numPages
	if numPages < 0 || sizesEnd > len(raw) {
		return nil, fmt.Errorf("corrupt header: %d pages", numPages)
	}

	var cookies []Cookie
	offset := sizesEnd
	for i := 0; i < numPages; i++ {
		size := int(binary.BigEndian.Uint32(raw[8+4*i:]))
		if size < 0 || offset+size > len(raw) {
			return nil, fmt.Errorf("page %d overruns file", i)
		}
		page, err := parsePage(raw[offset : offset+size])
		if err != nil {
			return nil, fmt.Errorf("page %d: %w", i, err)
		}
		cookies = append(cookies, page...)
		offset += size
	}
	return cookies, nil
}

func parsePage(page []byte) ([]Cookie, error) {
	if len(page) < 8 || binary.BigEndian.Uint32(page[:4]) != pageMagic {
		return nil, errors.New("bad page header")
	}
	count := int(binary.LittleEndian.Uint32(page[4:8]))
	if count < 0 || 8+4*count > len(page) {
		return nil, fmt.Errorf("bad cookie count %d", count)
	}
	cookies := make([]Cookie, 0, count)
	for i := 0; i < count; i++ {
		start := int(binary.LittleEndian.Uint32(page[8+4*i:]))
		c, err := parseCookie(page, start)
		if err != nil {
			return nil, fmt.Errorf("cookie %d: %w", i, err)
		}
		cookies = append(cookies, c)
	}
	return cookies, nil
}

func parseCookie(page []byte, start int) (Cookie, error) {
	if start < 0 || start+cookieHeaderSize > len(page) {
		return Cookie{}, errors.New("record header overruns page")
	}
	size := int(binary.LittleEndian.Uint32(page[start:]))
	if size < cookieHeaderSize || start+size > len(page) {
		return Cookie{}, fmt.Errorf("bad record size %d", size)
	}
	rec := page[start : start+size]
	field := func(at int) (string, error) {
		off := int(binary.LittleEndian.Uint32(rec[at:]))
		if off < cookieHeaderSize || off >= len(rec) {
			return "", fmt.Errorf("string offset %d out of range", off)
		}
		end := bytes.IndexByte(rec[off:], 0)
		if end < 0 {
			return "", errors.New("unterminated string")
		}
		return string(rec[off : off+end]), nil
	}

	var c Cookie
	var err error
	if c.Domain, err = field(16); err != nil {
		return Cookie{}, err
	}
	if c.Name, err = field(20); err != nil {
		return Cookie{}, err
	}
	if c.Path, err = field(24); err != nil {
		return Cookie{}, err
	}
	if c.Value, err = field(28); err != nil {
		return Cookie{}, err
	}
	expiry := math.Float64frombits(binary.LittleEndian.Uint64(rec[40:48]))
	if math.IsNaN(expiry) || math.IsInf(expiry, 0) {
		return Cookie{}, errors.New("invalid expiry")
	}
	c.Expires = macEpoch.Add(time.Duration(expiry * float64(time.Second)))
	return c, nil
}

// ForHost returns the unexpired cookies that domain-match host.
func ForHost(cookies []Cookie, host string, now time.Time) []Cookie {
	var out []Cookie
	for _, c := range cookies {
		if c.Name != "" && c.Expires.After(now) && domainMatches(host, c.Domain) {
			out = append(out, c)
		}
	}
	return out
}

// CookieHeader builds a "Cookie:" header value from cookies.
func CookieHeader(cookies []Cookie) string {
	parts := make([]string, 0, len(cookies))
	for _, c := range cookies {
		parts = append(parts, c.Name+"="+c.Value)
	}
	return strings.Join(parts, "; ")
}

func domainMatches(host, domain string) bool {
	domain = strings.ToLower(strings.TrimPrefix(domain, "."))
	host = strings.ToLower(host)
	return domain != "" && (host == domain || strings.HasSuffix(host, "."+domain))
}
