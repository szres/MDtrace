package safari

import (
	"bytes"
	"encoding/binary"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func encodeCookie(c Cookie) []byte {
	strs := []string{c.Domain, c.Name, c.Path, c.Value}
	header := make([]byte, cookieHeaderSize)
	var body []byte
	offset := cookieHeaderSize
	for i, s := range strs {
		binary.LittleEndian.PutUint32(header[16+4*i:], uint32(offset))
		body = append(body, append([]byte(s), 0)...)
		offset += len(s) + 1
	}
	expiry := c.Expires.Sub(macEpoch).Seconds()
	binary.LittleEndian.PutUint64(header[40:], math.Float64bits(expiry))
	rec := append(header, body...)
	binary.LittleEndian.PutUint32(rec[0:], uint32(len(rec)))
	return rec
}

func encodeFile(pages ...[]Cookie) []byte {
	var pageBlobs [][]byte
	for _, cookies := range pages {
		var recs [][]byte
		for _, c := range cookies {
			recs = append(recs, encodeCookie(c))
		}
		head := make([]byte, 8+4*len(recs)+4)
		binary.BigEndian.PutUint32(head[0:], pageMagic)
		binary.LittleEndian.PutUint32(head[4:], uint32(len(recs)))
		off := len(head)
		for i, r := range recs {
			binary.LittleEndian.PutUint32(head[8+4*i:], uint32(off))
			off += len(r)
		}
		pageBlobs = append(pageBlobs, append(head, bytes.Join(recs, nil)...))
	}
	var buf bytes.Buffer
	buf.WriteString("cook")
	binary.Write(&buf, binary.BigEndian, uint32(len(pageBlobs)))
	for _, p := range pageBlobs {
		binary.Write(&buf, binary.BigEndian, uint32(len(p)))
	}
	for _, p := range pageBlobs {
		buf.Write(p)
	}
	buf.Write(make([]byte, 8)) // checksum/footer area, ignored by the parser
	return buf.Bytes()
}

func TestParseAndBuildHeader(t *testing.T) {
	now := time.Date(2026, 11, 6, 0, 0, 0, 0, time.UTC)
	future := now.Add(24 * time.Hour)
	want := []Cookie{
		{Domain: "intel.ingress.com", Name: "SACSID", Path: "/", Value: "sess", Expires: future},
		{Domain: ".ingress.com", Name: "csrftoken", Path: "/", Value: "tok", Expires: future},
		{Domain: "intel.ingress.com", Name: "old", Path: "/", Value: "x", Expires: now.Add(-time.Hour)},
		{Domain: "example.com", Name: "other", Path: "/", Value: "y", Expires: future},
		{Domain: "notingress.com", Name: "evil", Path: "/", Value: "z", Expires: future},
	}
	got, err := Parse(encodeFile(want[:2], want[2:]))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(want) {
		t.Fatalf("got %d cookies, want %d", len(got), len(want))
	}
	for i := range want {
		if got[i].Name != want[i].Name || got[i].Value != want[i].Value || got[i].Domain != want[i].Domain ||
			got[i].Expires.Sub(want[i].Expires).Abs() > time.Millisecond {
			t.Errorf("cookie %d: got %+v, want %+v", i, got[i], want[i])
		}
	}
	if h := CookieHeader(ForHost(got, "intel.ingress.com", now)); h != "SACSID=sess; csrftoken=tok" {
		t.Fatalf("header = %q", h)
	}
}

func TestParseRejectsCorruptInput(t *testing.T) {
	valid := encodeFile([]Cookie{{Domain: "a", Name: "b", Path: "/", Value: "c", Expires: time.Now()}})
	cases := map[string][]byte{
		"empty":          nil,
		"bad magic":      []byte("xxxx\x00\x00\x00\x00"),
		"too many pages": []byte("cook\x00\x00\x00\x09"),
		"truncated":      valid[:len(valid)-30],
	}
	for name, raw := range cases {
		if _, err := Parse(raw); err == nil {
			t.Errorf("%s: expected error", name)
		}
	}
}

func TestReadFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "Cookies.binarycookies")
	exp := time.Now().Add(time.Hour)
	if err := os.WriteFile(path, encodeFile([]Cookie{{Domain: "intel.ingress.com", Name: "SACSID", Path: "/", Value: "v", Expires: exp}}), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := ReadFile(path)
	if err != nil || len(got) != 1 || got[0].Value != "v" {
		t.Fatalf("got %+v, err %v", got, err)
	}
	if _, err := ReadFile(filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Fatal("expected error for missing file")
	}
}
