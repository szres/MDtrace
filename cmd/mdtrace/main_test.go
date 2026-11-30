package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"mdtrace/internal/intel"
)

func TestReadCookieHeader(t *testing.T) {
	path := filepath.Join(t.TempDir(), "intel.cookie")
	if _, err := readCookieHeader(path); !errors.Is(err, intel.ErrAuth) || !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing cookie file should be an auth error, got %v", err)
	}
	if err := os.WriteFile(path, []byte("Cookie: SACSID=s; csrftoken=c\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	header, err := readCookieHeader(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := intel.NewClient(nil, intel.DefaultBaseURL, header, ""); err != nil {
		t.Fatalf("cookie file contents should build a client: %v", err)
	}
}

func TestSafariCookieHeaderNeedsUsableStore(t *testing.T) {
	dir := t.TempDir()
	if _, err := safariCookieHeader(filepath.Join(dir, "missing"), time.Now()); !errors.Is(err, intel.ErrAuth) || !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing store should be an auth error, got %v", err)
	}
	empty := filepath.Join(dir, "Cookies.binarycookies")
	if err := os.WriteFile(empty, []byte("cook\x00\x00\x00\x00"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := safariCookieHeader(empty, time.Now()); !errors.Is(err, intel.ErrAuth) {
		t.Fatalf("a store without Intel cookies should be an auth error, got %v", err)
	}
	broken := filepath.Join(dir, "broken")
	if err := os.WriteFile(broken, []byte("not cookies"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := safariCookieHeader(broken, time.Now()); !errors.Is(err, intel.ErrAuth) {
		t.Fatalf("a corrupt store should be an auth error, got %v", err)
	}
}
