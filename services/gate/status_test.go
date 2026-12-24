package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestParseStatusMaxProtocol(t *testing.T) {
	n, ok := parseStatusMaxProtocol([]byte("# comment\n\nmax-protocol = 779\nother = 1\n"))
	if !ok || n != 779 {
		t.Fatalf("got %d %v", n, ok)
	}
	if _, ok := parseStatusMaxProtocol([]byte("max-protocol = nope\n")); ok {
		t.Fatal("invalid value accepted")
	}
	if _, ok := parseStatusMaxProtocol([]byte("other = 1\n")); ok {
		t.Fatal("missing key accepted")
	}
}

func TestLoadStatusMaxProtocol(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "status.toml")
	if err := os.WriteFile(path, []byte("max-protocol = 781\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := loadStatusMaxProtocol(path); got != 781 {
		t.Fatalf("got %d want 781", got)
	}
	if got := loadStatusMaxProtocol(filepath.Join(dir, "missing.toml")); got != defaultStatusMaxProtocol {
		t.Fatalf("missing file fallback got %d", got)
	}
}
