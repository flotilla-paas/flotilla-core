package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/flotilla-paas/flotilla-core/internal/auth"
	"github.com/flotilla-paas/flotilla-core/internal/store"
)

func TestDeliverSetupTokenNonInteractiveWritesFileAndLogsOnlyPath(t *testing.T) {
	root := t.TempDir()
	token := "stp_secret_token_value"
	var logs []string
	logf := func(f string, a ...any) {
		logs = append(logs, fmt.Sprintf(f, a...))
	}
	err := deliverSetupToken(root, token, false, func(string) error {
		t.Fatal("interactive printer called in non-interactive mode")
		return nil
	}, logf)
	if err != nil {
		t.Fatalf("deliver setup token: %v", err)
	}
	path := filepath.Join(root, "data", "setup-token")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read setup token file: %v", err)
	}
	if string(data) != token+"\n" {
		t.Fatalf("setup token file = %q", data)
	}
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat setup token file: %v", err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("setup token file mode = %o, want 600", fi.Mode().Perm())
	}
	dirInfo, err := os.Stat(filepath.Join(root, "data"))
	if err != nil {
		t.Fatalf("stat data dir: %v", err)
	}
	if dirInfo.Mode().Perm() != 0o700 {
		t.Fatalf("data dir mode = %o, want 700", dirInfo.Mode().Perm())
	}
	if len(logs) != 1 {
		t.Fatalf("logs = %v", logs)
	}
	if !strings.Contains(logs[0], path) {
		t.Fatalf("log does not contain path: %q", logs[0])
	}
	if strings.Contains(logs[0], token) {
		t.Fatalf("log leaked raw token: %q", logs[0])
	}
}

func TestDeliverSetupTokenNonInteractiveTightensExistingPermissions(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "data")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("create data dir: %v", err)
	}
	path := filepath.Join(dir, "setup-token")
	if err := os.WriteFile(path, []byte("old-token\n"), 0o644); err != nil {
		t.Fatalf("write existing token: %v", err)
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatalf("chmod existing token: %v", err)
	}
	if err := deliverSetupToken(root, "stp_new", false, func(string) error { return nil }, func(string, ...any) {}); err != nil {
		t.Fatalf("deliver setup token: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read setup token: %v", err)
	}
	if string(data) != "stp_new\n" {
		t.Fatalf("setup token file = %q", data)
	}
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat setup token: %v", err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("setup token file mode = %o, want 600", fi.Mode().Perm())
	}
	dirInfo, err := os.Stat(dir)
	if err != nil {
		t.Fatalf("stat data dir: %v", err)
	}
	if dirInfo.Mode().Perm() != 0o700 {
		t.Fatalf("data dir mode = %o, want 700", dirInfo.Mode().Perm())
	}
}

func TestDeliverSetupTokenInteractivePrintsOnceAndRemovesStaleFile(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "data", "setup-token")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatalf("create data dir: %v", err)
	}
	if err := os.WriteFile(path, []byte("stale\n"), 0o600); err != nil {
		t.Fatalf("write stale token: %v", err)
	}
	token := "stp_interactive_token"
	var printed []string
	var logs []string
	err := deliverSetupToken(root, token, true, func(raw string) error {
		printed = append(printed, raw)
		return nil
	}, func(f string, a ...any) {
		logs = append(logs, fmt.Sprintf(f, a...))
	})
	if err != nil {
		t.Fatalf("deliver setup token: %v", err)
	}
	if len(printed) != 1 || printed[0] != token {
		t.Fatalf("printed tokens = %v", printed)
	}
	if len(logs) != 0 {
		t.Fatalf("interactive delivery logged %v", logs)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("setup token file still exists: %v", err)
	}
}

func TestDeliverSetupTokenInteractivePrintFailure(t *testing.T) {
	root := t.TempDir()
	err := deliverSetupToken(root, "stp_fail", true, func(string) error {
		return errors.New("broken terminal")
	}, func(string, ...any) {})
	if err == nil {
		t.Fatal("interactive print failure succeeded")
	}
	if _, statErr := os.Stat(filepath.Join(root, "data", "setup-token")); !os.IsNotExist(statErr) {
		t.Fatalf("setup token file created despite print failure: %v", statErr)
	}
}

func TestDeliverSetupTokenNonInteractiveWriteFailure(t *testing.T) {
	root := t.TempDir()
	blocker := filepath.Join(root, "data")
	if err := os.WriteFile(blocker, []byte("not a directory"), 0o600); err != nil {
		t.Fatalf("write blocker: %v", err)
	}
	var logged bool
	err := deliverSetupToken(root, "stp_fail", false, func(string) error {
		return nil
	}, func(string, ...any) {
		logged = true
	})
	if err == nil {
		t.Fatal("non-interactive write failure succeeded")
	}
	if logged {
		t.Fatal("delivery failure logged path as if file was written")
	}
}

func TestWriteSetupTokenNonTTYWritesFileWithoutLeaking(t *testing.T) {
	root := t.TempDir()
	token := "stp_wrapper_token"
	oldStdout := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("open pipe: %v", err)
	}
	os.Stdout = w
	defer func() {
		os.Stdout = oldStdout
	}()
	var logs []string
	err = writeSetupToken(root, token, func(f string, a ...any) {
		logs = append(logs, fmt.Sprintf(f, a...))
	})
	os.Stdout = oldStdout
	if closeErr := w.Close(); closeErr != nil {
		t.Fatalf("close pipe writer: %v", closeErr)
	}
	var out strings.Builder
	buf := make([]byte, 256)
	for {
		n, readErr := r.Read(buf)
		if n > 0 {
			out.Write(buf[:n])
		}
		if readErr != nil {
			break
		}
	}
	if err := r.Close(); err != nil {
		t.Fatalf("close pipe reader: %v", err)
	}
	if err != nil {
		t.Fatalf("write setup token: %v", err)
	}
	if strings.Contains(out.String(), token) {
		t.Fatalf("stdout leaked raw token: %q", out.String())
	}
	if len(logs) != 1 || strings.Contains(logs[0], token) {
		t.Fatalf("logs leaked token or missing path: %v", logs)
	}
	path := filepath.Join(root, "data", "setup-token")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read setup token file: %v", err)
	}
	if string(data) != token+"\n" {
		t.Fatalf("setup token file = %q", data)
	}
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat setup token file: %v", err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("setup token file mode = %o, want 600", fi.Mode().Perm())
	}
}

func TestStdoutIsTerminalErrors(t *testing.T) {
	if _, err := stdoutIsTerminal(nil); err == nil {
		t.Fatal("nil stdout accepted")
	}
	f, err := os.CreateTemp(t.TempDir(), "closed-*")
	if err != nil {
		t.Fatalf("create temp file: %v", err)
	}
	name := f.Name()
	if err := f.Close(); err != nil {
		t.Fatalf("close temp file: %v", err)
	}
	if _, err := stdoutIsTerminal(f); err == nil {
		t.Fatal("closed stdout accepted")
	}
	if err := os.Remove(name); err != nil {
		t.Fatalf("remove temp file: %v", err)
	}
}

func TestStdoutIsTerminalRejectsDevNull(t *testing.T) {
	f, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		t.Fatalf("open dev null: %v", err)
	}
	t.Cleanup(func() {
		if err := f.Close(); err != nil {
			t.Errorf("close dev null: %v", err)
		}
	})
	interactive, err := stdoutIsTerminal(f)
	if err != nil {
		t.Fatalf("check dev null: %v", err)
	}
	if interactive {
		t.Fatal("dev null treated as terminal")
	}
}

func TestDeliverSetupTokenCleansStaleTemps(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "data")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("create data dir: %v", err)
	}
	stale := filepath.Join(dir, ".setup-token-crashed")
	if err := os.WriteFile(stale, []byte("stp_stale\n"), 0o600); err != nil {
		t.Fatalf("write stale temp: %v", err)
	}
	if err := deliverSetupToken(root, "stp_fresh", false, func(string) error { return nil }, func(string, ...any) {}); err != nil {
		t.Fatalf("deliver setup token: %v", err)
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Fatalf("stale temp not removed: %v", err)
	}
}

func TestPrepareSetupTokenRemovesFilesWhenAdminExists(t *testing.T) {
	root := t.TempDir()
	st, err := store.Open(filepath.Join(root, "flotilla.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer func() {
		if err := st.Close(); err != nil {
			t.Fatalf("close store: %v", err)
		}
	}()
	authSvc := auth.New(st, auth.DefaultConfig())
	if _, err := authSvc.Bootstrap(context.Background(), "admin", "password123"); err != nil {
		t.Fatalf("bootstrap: %v", err)
	}
	dir := filepath.Join(root, "data")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("create data dir: %v", err)
	}
	tokenPath := filepath.Join(dir, "setup-token")
	if err := os.WriteFile(tokenPath, []byte("stp_stale\n"), 0o600); err != nil {
		t.Fatalf("write stale token: %v", err)
	}
	tmpPath := filepath.Join(dir, ".setup-token-old")
	if err := os.WriteFile(tmpPath, []byte("stp_stale\n"), 0o600); err != nil {
		t.Fatalf("write stale temp: %v", err)
	}
	release, err := prepareSetupToken(context.Background(), root, authSvc, func(string, ...any) {})
	if err != nil {
		t.Fatalf("prepare setup token: %v", err)
	}
	defer func() {
		if err := release(); err != nil {
			t.Fatalf("release setup token lock: %v", err)
		}
	}()
	if _, err := os.Stat(tokenPath); !os.IsNotExist(err) {
		t.Fatalf("stale setup token remains: %v", err)
	}
	if _, err := os.Stat(tmpPath); !os.IsNotExist(err) {
		t.Fatalf("stale setup token temp remains: %v", err)
	}
	fi, err := os.Stat(dir)
	if err != nil {
		t.Fatalf("stat data dir: %v", err)
	}
	if fi.Mode().Perm() != 0o700 {
		t.Fatalf("data dir mode = %o, want 700", fi.Mode().Perm())
	}
}

func TestPrepareSetupTokenRejectsConcurrentStartupAndPreservesDeliveredToken(t *testing.T) {
	root := t.TempDir()
	st, err := store.Open(filepath.Join(root, "flotilla.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer func() {
		if err := st.Close(); err != nil {
			t.Fatalf("close store: %v", err)
		}
	}()
	authSvc := auth.New(st, auth.DefaultConfig())
	oldStdout := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("open pipe: %v", err)
	}
	os.Stdout = w
	release, err := prepareSetupToken(context.Background(), root, authSvc, func(string, ...any) {})
	os.Stdout = oldStdout
	if closeErr := w.Close(); closeErr != nil {
		t.Fatalf("close pipe writer: %v", closeErr)
	}
	if err := r.Close(); err != nil {
		t.Fatalf("close pipe reader: %v", err)
	}
	if err != nil {
		t.Fatalf("prepare setup token: %v", err)
	}
	defer func() {
		if err := release(); err != nil {
			t.Fatalf("release setup token lock: %v", err)
		}
	}()
	path := filepath.Join(root, "data", "setup-token")
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read delivered setup token: %v", err)
	}
	if _, err := prepareSetupToken(context.Background(), root, authSvc, func(string, ...any) {}); err == nil {
		t.Fatal("concurrent prepare setup token succeeded while lock held")
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read setup token after concurrent startup: %v", err)
	}
	if string(after) != string(before) {
		t.Fatalf("setup token file changed: before=%q after=%q", before, after)
	}
}

func TestRemoveSetupToken(t *testing.T) {
	root := t.TempDir()
	if err := removeSetupToken(root); err != nil {
		t.Fatalf("remove missing setup token: %v", err)
	}
	path := filepath.Join(root, "data", "setup-token")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatalf("create data dir: %v", err)
	}
	if err := os.WriteFile(path, []byte("stp_x\n"), 0o600); err != nil {
		t.Fatalf("write setup token: %v", err)
	}
	if err := removeSetupToken(root); err != nil {
		t.Fatalf("remove setup token: %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("setup token still exists: %v", err)
	}
}
