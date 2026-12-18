package persistence

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/flotilla-paas/flotilla-core/internal/store"
)

func TestResolveDataPathPresetsAndOverrides(t *testing.T) {
	cases := []struct {
		kind     store.ServiceType
		engine   store.EngineType
		image    string
		override string
		want     string
		wantErr  bool
	}{
		{store.TypeDatabase, store.EnginePostgres, "postgres:16", "", PostgresDataPath, false},
		{store.TypeDatabase, store.EnginePostgresql, "postgres:16", "", PostgresDataPath, false},
		{store.TypeDatabase, store.EngineMySQL, "mysql:8", "", MySQLDataPath, false},
		{store.TypeDatabase, store.EngineMariaDB, "mariadb:11", "", MySQLDataPath, false},
		{store.TypeDatabase, store.EngineRedis, "redis:7", "", RedisDataPath, false},
		{store.TypeDatabase, "", "postgres:16-alpine", "", PostgresDataPath, false},
		{store.TypeDatabase, "", "bitnami/mysql:8", "", MySQLDataPath, false},
		{store.TypeDatabase, "", "mariadb:11", "", MySQLDataPath, false},
		{store.TypeDatabase, "", "redis:7-alpine", "", RedisDataPath, false},
		{store.TypeDatabase, "", "mongo:7", "", "", false},
		{store.TypeDatabase, store.EnginePostgres, "postgres:16", "/srv/custom/data", "/srv/custom/data", false},
		{store.TypeWeb, "", "busybox:latest", "", "", false},
		{store.TypeWeb, store.EngineRedis, "busybox:latest", "", "", false},
		{store.TypeWeb, store.EnginePostgres, "busybox:latest", "", "", false},
		{store.TypeWeb, "", "busybox:latest", "/var/www/data", "/var/www/data", false},
		{store.TypeWeb, "", "busybox:latest", "relative/path", "", true},
		{store.TypeDatabase, "", "postgres:16", "/var/../etc", "", true},
		{store.TypeDatabase, "", "postgres:16", "/", "", true},
		{store.TypeDatabase, "oracle", "oracle:23", "", "", true},
	}
	for _, tc := range cases {
		got, err := ResolveDataPath(tc.kind, tc.engine, tc.image, tc.override)
		if tc.wantErr {
			if err == nil {
				t.Fatalf("ResolveDataPath(%+v) error nil, want error", tc)
			}
			continue
		}
		if err != nil {
			t.Fatalf("ResolveDataPath(%+v) error = %v", tc, err)
		}
		if got != tc.want {
			t.Fatalf("ResolveDataPath(%+v) = %q, want %q", tc, got, tc.want)
		}
	}
}

func TestNormalizeDataPathValidation(t *testing.T) {
	for _, raw := range []string{"relative", "/data/../etc", "/", "/bad\x00path", "/bad\npath"} {
		if _, err := NormalizeDataPath(raw); err == nil {
			t.Fatalf("NormalizeDataPath(%q) error nil, want error", raw)
		}
	}
	got, err := NormalizeDataPath("/var/lib/postgresql/data/")
	if err != nil || got != "/var/lib/postgresql/data" {
		t.Fatalf("NormalizeDataPath trailing slash = %q err=%v", got, err)
	}
}

func TestVolumeNameDeterministic(t *testing.T) {
	a := VolumeName("svc_AbC-123")
	b := VolumeName("svc_AbC-123")
	if a != b || a != "flotilla-data-svc_abc-123" {
		t.Fatalf("VolumeName = %q/%q", a, b)
	}
	if VolumeName("svc_a") == VolumeName("svc_b") {
		t.Fatal("distinct services share a volume name")
	}
}

func TestBackupPathSafety(t *testing.T) {
	dir := t.TempDir()
	for _, bad := range []store.BackupID{"", "bkp_", "backup_123", "bkp_../escape", "bkp_a/b", "bkp_a\\b", "bkp_a.tar"} {
		if _, err := BackupFilename(bad); err == nil {
			t.Fatalf("BackupFilename(%q) error nil, want error", bad)
		}
		if _, err := BackupPath(dir, bad); err == nil {
			t.Fatalf("BackupPath(%q) error nil, want error", bad)
		}
	}
	id := store.BackupID("bkp_0123456789abcdef")
	name, err := BackupFilename(id)
	if err != nil || name != "bkp_0123456789abcdef.tar" {
		t.Fatalf("BackupFilename = %q err=%v", name, err)
	}
	p, err := BackupPath(dir, id)
	if err != nil {
		t.Fatalf("BackupPath: %v", err)
	}
	if filepath.Dir(p) != dir || strings.Contains(filepath.Base(p), string(filepath.Separator)) {
		t.Fatalf("unsafe backup path %q", p)
	}
	if _, err := BackupPath("", id); err == nil {
		t.Fatal("empty backup directory accepted")
	}
}
