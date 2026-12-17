package crypto

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSealerRoundTripAndWrongKey(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "secret.key")
	s, err := LoadOrCreateSealer(path)
	if err != nil {
		t.Fatalf("load sealer: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat key: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("key mode = %o, want 600", info.Mode().Perm())
	}
	first, err := s.Seal("hello world")
	if err != nil {
		t.Fatalf("seal: %v", err)
	}
	second, err := s.Seal("hello world")
	if err != nil {
		t.Fatalf("seal second: %v", err)
	}
	if first == second {
		t.Fatal("seal output is deterministic")
	}
	got, err := s.Open(first)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if got != "hello world" {
		t.Fatalf("open = %q, want hello world", got)
	}
	reloaded, err := LoadOrCreateSealer(path)
	if err != nil {
		t.Fatalf("reload sealer: %v", err)
	}
	got, err = reloaded.Open(first)
	if err != nil || got != "hello world" {
		t.Fatalf("reloaded open = %q, %v", got, err)
	}
	other, err := LoadOrCreateSealer(filepath.Join(dir, "other.key"))
	if err != nil {
		t.Fatalf("other sealer: %v", err)
	}
	if _, err := other.Open(first); err == nil {
		t.Fatal("expected error opening with wrong key")
	}
	tampered := first[:len(first)-2] + "AA"
	if tampered == first {
		tampered = first[:len(first)-2] + "BB"
	}
	if _, err := s.Open(tampered); err == nil {
		t.Fatal("expected error opening tampered ciphertext")
	}
	if _, err := s.Open("malformed"); err == nil {
		t.Fatal("expected error opening malformed value")
	}
	if !strings.Contains(first, ":") {
		t.Fatalf("sealed value missing envelope separator: %q", first)
	}
}

func TestLoadOrCreateSealerRejectsWrongSize(t *testing.T) {
	path := filepath.Join(t.TempDir(), "secret.key")
	if err := os.WriteFile(path, []byte("short"), 0o600); err != nil {
		t.Fatalf("write key: %v", err)
	}
	if _, err := LoadOrCreateSealer(path); err == nil {
		t.Fatal("expected wrong-size key error")
	}
}
