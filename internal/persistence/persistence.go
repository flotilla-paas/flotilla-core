package persistence

import (
	"fmt"
	"path"
	"path/filepath"
	"strings"

	"github.com/flotilla-paas/flotilla-core/internal/store"
)

const (
	PostgresDataPath = "/var/lib/postgresql/data"
	MySQLDataPath    = "/var/lib/mysql"
	RedisDataPath    = "/data"
)

func ValidEngine(engine store.EngineType) bool {
	switch engine {
	case "", store.EnginePostgres, store.EnginePostgresql, store.EngineMySQL, store.EngineMariaDB, store.EngineRedis:
		return true
	default:
		return false
	}
}

func PresetPath(engine store.EngineType) (string, bool) {
	switch engine {
	case store.EnginePostgres, store.EnginePostgresql:
		return PostgresDataPath, true
	case store.EngineMySQL, store.EngineMariaDB:
		return MySQLDataPath, true
	case store.EngineRedis:
		return RedisDataPath, true
	default:
		return "", false
	}
}

func EngineFromImage(image string) store.EngineType {
	ref := strings.TrimSpace(strings.ToLower(image))
	if ref == "" {
		return ""
	}
	if i := strings.Index(ref, "@"); i >= 0 {
		ref = ref[:i]
	}
	if i := strings.LastIndex(ref, "/"); i >= 0 {
		ref = ref[i+1:]
	}
	if i := strings.Index(ref, ":"); i >= 0 {
		ref = ref[:i]
	}
	switch {
	case ref == "postgres" || ref == "postgresql" || strings.HasPrefix(ref, "postgres-") || strings.HasPrefix(ref, "postgresql-"):
		return store.EnginePostgres
	case ref == "mysql" || strings.HasPrefix(ref, "mysql-"):
		return store.EngineMySQL
	case ref == "mariadb" || strings.HasPrefix(ref, "mariadb-"):
		return store.EngineMariaDB
	case ref == "redis" || strings.HasPrefix(ref, "redis-"):
		return store.EngineRedis
	default:
		return ""
	}
}

func NormalizeDataPath(raw string) (string, error) {
	if raw == "" {
		return "", nil
	}
	if !strings.HasPrefix(raw, "/") {
		return "", fmt.Errorf("data_path must be an absolute path")
	}
	if strings.ContainsAny(raw, "\x00\r\n") {
		return "", fmt.Errorf("data_path contains invalid characters")
	}
	for _, segment := range strings.Split(raw, "/") {
		if segment == ".." {
			return "", fmt.Errorf("data_path must not contain parent traversal")
		}
	}
	clean := path.Clean(raw)
	if clean == "/" {
		return "", fmt.Errorf("data_path must not be the filesystem root")
	}
	return clean, nil
}

func ResolveDataPath(kind store.ServiceType, engine store.EngineType, image, override string) (string, error) {
	if !ValidEngine(engine) {
		return "", fmt.Errorf("unsupported engine %q", engine)
	}
	if override != "" {
		return NormalizeDataPath(override)
	}
	if kind != store.TypeDatabase {
		return "", nil
	}
	if preset, ok := PresetPath(engine); ok {
		return preset, nil
	}
	if detected := EngineFromImage(image); detected != "" {
		if preset, ok := PresetPath(detected); ok {
			return preset, nil
		}
	}
	return "", nil
}

func VolumeName(serviceID store.ServiceID) string {
	var b strings.Builder
	b.WriteString("flotilla-data-")
	for _, r := range strings.ToLower(string(serviceID)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' || r == '-' || r == '.' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	return b.String()
}

func BackupFilename(backupID store.BackupID) (string, error) {
	raw := string(backupID)
	if !strings.HasPrefix(raw, "bkp_") || len(raw) == len("bkp_") {
		return "", fmt.Errorf("invalid backup id")
	}
	for _, r := range raw[len("bkp_"):] {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			continue
		}
		return "", fmt.Errorf("invalid backup id")
	}
	return raw + ".tar", nil
}

func BackupPath(dir string, backupID store.BackupID) (string, error) {
	filename, err := BackupFilename(backupID)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(dir) == "" {
		return "", fmt.Errorf("backup directory is not configured")
	}
	return filepath.Join(dir, filename), nil
}
