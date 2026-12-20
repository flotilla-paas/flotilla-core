package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"time"
)

const v0Schema = `
CREATE TABLE IF NOT EXISTS projects (
  id TEXT PRIMARY KEY,
  name TEXT NOT NULL,
  slug TEXT NOT NULL UNIQUE,
  network TEXT NOT NULL,
  created_at TIMESTAMP NOT NULL
);
CREATE TABLE IF NOT EXISTS services (
  id TEXT PRIMARY KEY,
  project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  name TEXT NOT NULL,
  slug TEXT NOT NULL,
  type TEXT NOT NULL,
  source TEXT NOT NULL,
  image TEXT,
  repo_url TEXT,
  git_ref TEXT,
  build_path TEXT,
  start_cmd TEXT,
  container_port INTEGER NOT NULL DEFAULT 80,
  health_path TEXT NOT NULL DEFAULT '/',
  replicas INTEGER NOT NULL DEFAULT 1,
  desired_release_id TEXT,
  active_release_id TEXT,
  engine TEXT,
  created_at TIMESTAMP NOT NULL,
  updated_at TIMESTAMP NOT NULL,
  UNIQUE(project_id, slug)
);
CREATE TABLE IF NOT EXISTS releases (
  id TEXT PRIMARY KEY,
  service_id TEXT NOT NULL REFERENCES services(id) ON DELETE CASCADE,
  image TEXT NOT NULL,
  source TEXT NOT NULL,
  git_commit TEXT,
  status TEXT NOT NULL,
  message TEXT,
  env_snapshot TEXT,
  created_at TIMESTAMP NOT NULL
);
CREATE TABLE IF NOT EXISTS env_vars (
  id TEXT PRIMARY KEY,
  service_id TEXT NOT NULL REFERENCES services(id) ON DELETE CASCADE,
  key TEXT NOT NULL,
  sealed TEXT NOT NULL,
  secret INTEGER NOT NULL DEFAULT 0,
  updated_at TIMESTAMP NOT NULL,
  UNIQUE(service_id, key)
);
CREATE TABLE IF NOT EXISTS domains (
  id TEXT PRIMARY KEY,
  service_id TEXT NOT NULL REFERENCES services(id) ON DELETE CASCADE,
  hostname TEXT NOT NULL UNIQUE,
  managed INTEGER NOT NULL DEFAULT 1,
  created_at TIMESTAMP NOT NULL
);
CREATE TABLE IF NOT EXISTS attachments (
  id TEXT PRIMARY KEY,
  service_id TEXT NOT NULL REFERENCES services(id) ON DELETE CASCADE,
  provider_id TEXT NOT NULL REFERENCES services(id) ON DELETE CASCADE,
  env_key TEXT NOT NULL,
  created_at TIMESTAMP NOT NULL
);
CREATE TABLE IF NOT EXISTS deploy_events (
  id TEXT PRIMARY KEY,
  service_id TEXT NOT NULL REFERENCES services(id) ON DELETE CASCADE,
  release_id TEXT,
  kind TEXT NOT NULL,
  status TEXT NOT NULL,
  message TEXT,
  created_at TIMESTAMP NOT NULL
);
`

const v1ServicesSchema = `
CREATE TABLE services_v1 (
  id TEXT PRIMARY KEY,
  project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  environment_id TEXT NOT NULL REFERENCES environments(id) ON DELETE CASCADE,
  name TEXT NOT NULL,
  slug TEXT NOT NULL,
  type TEXT NOT NULL,
  source TEXT NOT NULL,
  image TEXT,
  repo_url TEXT,
  git_ref TEXT,
  build_path TEXT,
  start_cmd TEXT,
  container_port INTEGER NOT NULL DEFAULT 80,
  health_path TEXT NOT NULL DEFAULT '/',
  replicas INTEGER NOT NULL DEFAULT 1,
  desired_release_id TEXT,
  active_release_id TEXT,
  engine TEXT,
  created_at TIMESTAMP NOT NULL,
  updated_at TIMESTAMP NOT NULL,
  UNIQUE(environment_id, slug)
);
`

type migration struct {
	version int
	up      func(context.Context, *sql.Tx) error
}

var migrations = []migration{
	{version: 1, up: migrateInitial},
	{version: 2, up: migrateEnvironments},
	{version: 3, up: migrateAuth},
	{version: 4, up: migrateAuthSingleton},
	{version: 5, up: migrateOperations},
	{version: 6, up: migrateReleaseSnapshots},
	{version: 7, up: migrateWebhooks},
	{version: 8, up: migratePendingWebhookDeploys},
	{version: 9, up: migrateConsoleSessions},
	{version: 10, up: migrateDomains},
	{version: 11, up: migratePersistenceBackups},
	{version: 12, up: migrateBackupRetention},
	{version: 13, up: migrateMetricsSamples},
	{version: 14, up: migrateNodes},
}

func migrate(db *sql.DB) error {
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS schema_migrations (
		version INTEGER PRIMARY KEY,
		applied_at TIMESTAMP NOT NULL
	)`); err != nil {
		return fmt.Errorf("migration table: %w", err)
	}
	var applied int
	if err := db.QueryRow(`SELECT COUNT(*) FROM schema_migrations`).Scan(&applied); err != nil {
		return fmt.Errorf("migration count: %w", err)
	}
	if applied == 0 {
		legacy, err := tableExists(db, "projects")
		if err != nil {
			return err
		}
		if legacy {
			if _, err := db.Exec(`INSERT INTO schema_migrations (version,applied_at) VALUES (?,?)`, 1, time.Now().UTC()); err != nil {
				return fmt.Errorf("mark legacy migration: %w", err)
			}
		}
	}
	if _, err := db.Exec(`PRAGMA foreign_keys=OFF`); err != nil {
		return fmt.Errorf("disable foreign keys: %w", err)
	}
	for _, m := range migrations {
		var exists int
		if err := db.QueryRow(`SELECT COUNT(*) FROM schema_migrations WHERE version=?`, m.version).Scan(&exists); err != nil {
			return fmt.Errorf("migration %d state: %w", m.version, err)
		}
		if exists > 0 {
			continue
		}
		if err := applyMigration(db, m); err != nil {
			return err
		}
	}
	if _, err := db.Exec(`PRAGMA foreign_keys=ON`); err != nil {
		return fmt.Errorf("enable foreign keys: %w", err)
	}
	if err := foreignKeyCheck(db); err != nil {
		return err
	}
	return nil
}

func applyMigration(db *sql.DB, m migration) error {
	tx, err := db.Begin()
	if err != nil {
		return fmt.Errorf("migration %d begin: %w", m.version, err)
	}
	ctx := context.Background()
	if err := m.up(ctx, tx); err != nil {
		if rbErr := tx.Rollback(); rbErr != nil && rbErr != sql.ErrTxDone {
			return fmt.Errorf("migration %d: %w (rollback: %v)", m.version, err, rbErr)
		}
		return fmt.Errorf("migration %d: %w", m.version, err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO schema_migrations (version,applied_at) VALUES (?,?)`, m.version, time.Now().UTC()); err != nil {
		if rbErr := tx.Rollback(); rbErr != nil && rbErr != sql.ErrTxDone {
			return fmt.Errorf("migration %d record: %w (rollback: %v)", m.version, err, rbErr)
		}
		return fmt.Errorf("migration %d record: %w", m.version, err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("migration %d commit: %w", m.version, err)
	}
	return nil
}

func migrateInitial(ctx context.Context, tx *sql.Tx) error {
	_, err := tx.ExecContext(ctx, v0Schema)
	return err
}

func migrateEnvironments(ctx context.Context, tx *sql.Tx) error {
	if _, err := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS environments (
		id TEXT PRIMARY KEY,
		project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
		name TEXT NOT NULL,
		slug TEXT NOT NULL,
		network TEXT NOT NULL,
		created_at TIMESTAMP NOT NULL,
		UNIQUE(project_id, slug)
	)`); err != nil {
		return err
	}
	type projectRow struct {
		ID        ProjectID
		Network   string
		CreatedAt time.Time
	}
	rows, err := tx.QueryContext(ctx, `SELECT id,network,created_at FROM projects ORDER BY created_at`)
	if err != nil {
		return err
	}
	var projects []projectRow
	for rows.Next() {
		var p projectRow
		if err := rows.Scan(&p.ID, &p.Network, &p.CreatedAt); err != nil {
			if closeErr := rows.Close(); closeErr != nil {
				return fmt.Errorf("%w (close: %v)", err, closeErr)
			}
			return err
		}
		projects = append(projects, p)
	}
	if err := rows.Err(); err != nil {
		if closeErr := rows.Close(); closeErr != nil {
			return fmt.Errorf("%w (close: %v)", err, closeErr)
		}
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	for _, p := range projects {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO environments (id,project_id,name,slug,network,created_at) VALUES (?,?,?,?,?,?)`,
			migrationEnvironmentID(p.ID), p.ID, "Production", "production", p.Network, p.CreatedAt); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, v1ServicesSchema); err != nil {
		return err
	}
	var orphaned int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM services s LEFT JOIN environments e ON e.project_id=s.project_id AND e.slug='production' WHERE e.id IS NULL`).Scan(&orphaned); err != nil {
		return err
	}
	if orphaned > 0 {
		return fmt.Errorf("cannot migrate %d service(s) without a valid project", orphaned)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO services_v1
		(id,project_id,environment_id,name,slug,type,source,image,repo_url,git_ref,build_path,start_cmd,container_port,health_path,replicas,desired_release_id,active_release_id,engine,created_at,updated_at)
		SELECT s.id,s.project_id,e.id,s.name,s.slug,s.type,s.source,s.image,s.repo_url,s.git_ref,s.build_path,s.start_cmd,s.container_port,s.health_path,s.replicas,s.desired_release_id,s.active_release_id,s.engine,s.created_at,s.updated_at
		FROM services s JOIN environments e ON e.project_id=s.project_id AND e.slug='production'`); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DROP TABLE services`); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `ALTER TABLE services_v1 RENAME TO services`); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `CREATE INDEX IF NOT EXISTS idx_services_environment ON services(environment_id)`)
	return err
}

func migrateAuth(ctx context.Context, tx *sql.Tx) error {
	_, err := tx.ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS admins (
  id TEXT PRIMARY KEY,
  username TEXT NOT NULL UNIQUE,
  password_hash TEXT NOT NULL,
  created_at TIMESTAMP NOT NULL,
  updated_at TIMESTAMP NOT NULL
);
CREATE TABLE IF NOT EXISTS sessions (
  id TEXT PRIMARY KEY,
  admin_id TEXT NOT NULL REFERENCES admins(id) ON DELETE CASCADE,
  token_hash TEXT NOT NULL UNIQUE,
  csrf_token TEXT NOT NULL,
  created_at TIMESTAMP NOT NULL,
  last_seen_at TIMESTAMP NOT NULL,
  idle_expires_at TIMESTAMP NOT NULL,
  absolute_expires_at TIMESTAMP NOT NULL,
  revoked_at TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_sessions_admin ON sessions(admin_id);
CREATE TABLE IF NOT EXISTS api_tokens (
  id TEXT PRIMARY KEY,
  name TEXT NOT NULL,
  scope TEXT NOT NULL,
  token_hash TEXT NOT NULL UNIQUE,
  prefix TEXT NOT NULL,
  created_at TIMESTAMP NOT NULL,
  expires_at TIMESTAMP,
  last_used_at TIMESTAMP,
  revoked_at TIMESTAMP
);
CREATE TABLE IF NOT EXISTS one_time_tokens (
  id TEXT PRIMARY KEY,
  purpose TEXT NOT NULL,
  token_hash TEXT NOT NULL UNIQUE,
  created_at TIMESTAMP NOT NULL,
  expires_at TIMESTAMP NOT NULL,
  used_at TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_one_time_tokens_hash ON one_time_tokens(token_hash);
`)
	return err
}

func migrateAuthSingleton(ctx context.Context, tx *sql.Tx) error {
	_, err := tx.ExecContext(ctx, `CREATE UNIQUE INDEX IF NOT EXISTS idx_admins_singleton ON admins((1))`)
	return err
}

func migrateOperations(ctx context.Context, tx *sql.Tx) error {
	_, err := tx.ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS operations (
  id TEXT PRIMARY KEY,
  service_id TEXT NOT NULL,
  project_id TEXT NOT NULL,
  environment_id TEXT NOT NULL,
  kind TEXT NOT NULL,
  status TEXT NOT NULL,
  stage TEXT NOT NULL,
  progress_stage TEXT NOT NULL,
  progress_current INTEGER NOT NULL DEFAULT 0,
  progress_total INTEGER NOT NULL DEFAULT 0,
  target_release_id TEXT,
  previous_release_id TEXT,
  previous_healthy INTEGER NOT NULL DEFAULT 0,
  target_replicas INTEGER NOT NULL DEFAULT 0,
  purge_data INTEGER NOT NULL DEFAULT 0,
  failure_reason TEXT,
  error_code TEXT,
  message TEXT,
  request_metadata TEXT,
  created_at TIMESTAMP NOT NULL,
  updated_at TIMESTAMP NOT NULL,
  started_at TIMESTAMP,
  finished_at TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_operations_service ON operations(service_id, created_at DESC, id DESC);
CREATE INDEX IF NOT EXISTS idx_operations_environment ON operations(environment_id, created_at DESC, id DESC);
CREATE INDEX IF NOT EXISTS idx_operations_project ON operations(project_id, created_at DESC, id DESC);
CREATE INDEX IF NOT EXISTS idx_operations_status ON operations(status);
CREATE TABLE IF NOT EXISTS operation_events (
  seq INTEGER PRIMARY KEY AUTOINCREMENT,
  operation_id TEXT NOT NULL,
  kind TEXT NOT NULL,
  stage TEXT NOT NULL,
  status TEXT,
  progress_stage TEXT NOT NULL,
  progress_current INTEGER NOT NULL DEFAULT 0,
  progress_total INTEGER NOT NULL DEFAULT 0,
  release_id TEXT,
  replicas INTEGER NOT NULL DEFAULT 0,
  purge_data INTEGER NOT NULL DEFAULT 0,
  failure_reason TEXT,
  message TEXT,
  created_at TIMESTAMP NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_operation_events_operation ON operation_events(operation_id, seq);
CREATE TABLE IF NOT EXISTS idempotency_keys (
  key TEXT PRIMARY KEY,
  fingerprint TEXT NOT NULL,
  operation_id TEXT NOT NULL,
  created_at TIMESTAMP NOT NULL,
  expires_at TIMESTAMP NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_idempotency_expires ON idempotency_keys(expires_at);
`)
	return err
}

func migrateReleaseSnapshots(ctx context.Context, tx *sql.Tx) error {
	releaseColumns := []string{
		`image_digest TEXT`,
		`repo_url TEXT`,
		`git_ref TEXT`,
		`build_path TEXT`,
		`start_cmd TEXT`,
		`container_port INTEGER NOT NULL DEFAULT 80`,
		`health_path TEXT NOT NULL DEFAULT '/'`,
		`replicas INTEGER NOT NULL DEFAULT 1`,
		`engine TEXT`,
		`attachments TEXT`,
		`attachments_snapshot TEXT`,
		`rollback_of TEXT`,
	}
	for _, col := range releaseColumns {
		if _, err := tx.ExecContext(ctx, `ALTER TABLE releases ADD COLUMN `+col); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `ALTER TABLE operations ADD COLUMN rollback_of TEXT`); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `
UPDATE releases SET
  repo_url = COALESCE((SELECT repo_url FROM services WHERE services.id = releases.service_id), repo_url),
  git_ref = COALESCE((SELECT git_ref FROM services WHERE services.id = releases.service_id), git_ref),
  build_path = COALESCE((SELECT build_path FROM services WHERE services.id = releases.service_id), build_path),
  start_cmd = COALESCE((SELECT start_cmd FROM services WHERE services.id = releases.service_id), start_cmd),
  container_port = COALESCE((SELECT CASE WHEN container_port > 0 THEN container_port ELSE 80 END FROM services WHERE services.id = releases.service_id), container_port),
  health_path = COALESCE(NULLIF((SELECT health_path FROM services WHERE services.id = releases.service_id), ''), health_path),
  replicas = COALESCE((SELECT CASE WHEN replicas > 0 THEN replicas ELSE 1 END FROM services WHERE services.id = releases.service_id), replicas),
  engine = COALESCE((SELECT engine FROM services WHERE services.id = releases.service_id), engine)
WHERE EXISTS (SELECT 1 FROM services WHERE services.id = releases.service_id)
`)
	return err
}

func migrateWebhooks(ctx context.Context, tx *sql.Tx) error {
	_, err := tx.ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS webhook_configs (
  service_id TEXT PRIMARY KEY REFERENCES services(id) ON DELETE CASCADE,
  ref TEXT NOT NULL,
  secret_sealed TEXT NOT NULL,
  created_at TIMESTAMP NOT NULL,
  updated_at TIMESTAMP NOT NULL,
  rotated_at TIMESTAMP
);
CREATE TABLE IF NOT EXISTS webhook_deliveries (
  service_id TEXT NOT NULL REFERENCES services(id) ON DELETE CASCADE,
  dedupe_key TEXT NOT NULL,
  operation_id TEXT NOT NULL,
  created_at TIMESTAMP NOT NULL,
  PRIMARY KEY(service_id, dedupe_key)
);
CREATE INDEX IF NOT EXISTS idx_webhook_deliveries_operation ON webhook_deliveries(operation_id);
`)
	return err
}

func migratePendingWebhookDeploys(ctx context.Context, tx *sql.Tx) error {
	_, err := tx.ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS webhook_pending_deploys (
  operation_id TEXT PRIMARY KEY,
  service_id TEXT NOT NULL REFERENCES services(id) ON DELETE CASCADE,
  metadata TEXT NOT NULL,
  request_metadata TEXT NOT NULL,
  created_at TIMESTAMP NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_webhook_pending_deploys_service ON webhook_pending_deploys(service_id, created_at, operation_id);
`)
	return err
}

func migrateBackupRetention(ctx context.Context, tx *sql.Tx) error {
	for _, stmt := range []string{
		`ALTER TABLE backups RENAME TO backups_legacy_retention`,
		`CREATE TABLE backups (
  id TEXT PRIMARY KEY,
  service_id TEXT NOT NULL,
  filename TEXT NOT NULL,
  size_bytes INTEGER NOT NULL,
  created_at TIMESTAMP NOT NULL
)`,
		`INSERT INTO backups (id,service_id,filename,size_bytes,created_at) SELECT id,service_id,filename,size_bytes,created_at FROM backups_legacy_retention`,
		`DROP TABLE backups_legacy_retention`,
		`CREATE INDEX IF NOT EXISTS idx_backups_service ON backups(service_id, created_at DESC, id DESC)`,
	} {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	return nil
}

func migrateNodes(ctx context.Context, tx *sql.Tx) error {
	if _, err := tx.ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS nodes (
  id TEXT PRIMARY KEY,
  name TEXT NOT NULL,
  status TEXT NOT NULL,
  draining INTEGER NOT NULL DEFAULT 0,
  is_local INTEGER NOT NULL DEFAULT 0,
  address TEXT NOT NULL DEFAULT '',
  proxy_port INTEGER NOT NULL DEFAULT 0,
  agent_version TEXT NOT NULL DEFAULT '',
  os TEXT NOT NULL DEFAULT '',
  arch TEXT NOT NULL DEFAULT '',
  connection_hint TEXT NOT NULL DEFAULT '',
  last_seen_at TIMESTAMP,
  created_at TIMESTAMP NOT NULL,
  updated_at TIMESTAMP NOT NULL
);
CREATE TABLE IF NOT EXISTS node_enrollment_keys (
  id TEXT PRIMARY KEY,
  token_hash TEXT NOT NULL UNIQUE,
  prefix TEXT NOT NULL,
  created_at TIMESTAMP NOT NULL,
  expires_at TIMESTAMP NOT NULL,
  used_at TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_node_enrollment_keys_hash ON node_enrollment_keys(token_hash);
ALTER TABLE services ADD COLUMN node_id TEXT NOT NULL DEFAULT 'node_local';
`); err != nil {
		return err
	}
	now := time.Now().UTC()
	if _, err := tx.ExecContext(ctx,
		`INSERT OR IGNORE INTO nodes (id,name,status,draining,is_local,address,proxy_port,agent_version,os,arch,connection_hint,last_seen_at,created_at,updated_at) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		LocalNodeID, "control-plane", NodeStatusOnline, 0, 1, "", 0, "", "", "", "", now, now, now); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `UPDATE services SET node_id=? WHERE node_id IS NULL OR node_id=''`, LocalNodeID)
	return err
}

func migrationEnvironmentID(pid ProjectID) EnvironmentID {
	sum := sha256.Sum256([]byte(pid))
	return EnvironmentID("env_" + hex.EncodeToString(sum[:8]))
}

func tableExists(db *sql.DB, name string) (bool, error) {
	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name=?`, name).Scan(&count); err != nil {
		return false, fmt.Errorf("table check %s: %w", name, err)
	}
	return count > 0, nil
}

func foreignKeyCheck(db *sql.DB) error {
	rows, err := db.Query(`PRAGMA foreign_key_check`)
	if err != nil {
		return fmt.Errorf("foreign key check: %w", err)
	}
	defer closeRows(rows)
	if rows.Next() {
		return fmt.Errorf("foreign key check failed")
	}
	return rows.Err()
}

func migrateConsoleSessions(ctx context.Context, tx *sql.Tx) error {
	_, err := tx.ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS console_handoffs (
  id TEXT PRIMARY KEY,
  session_id TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
  token_hash TEXT NOT NULL UNIQUE,
  created_at TIMESTAMP NOT NULL,
  expires_at TIMESTAMP NOT NULL,
  used_at TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_console_handoffs_token ON console_handoffs(token_hash);
CREATE TABLE IF NOT EXISTS console_sessions (
  id TEXT PRIMARY KEY,
  session_id TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
  token_hash TEXT NOT NULL UNIQUE,
  created_at TIMESTAMP NOT NULL,
  revoked_at TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_console_sessions_session ON console_sessions(session_id);
`)
	return err
}

func migrateMetricsSamples(ctx context.Context, tx *sql.Tx) error {
	_, err := tx.ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS metric_samples (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  service_id TEXT NOT NULL REFERENCES services(id) ON DELETE CASCADE,
  sampled_at TIMESTAMP NOT NULL,
  cpu_percent REAL NOT NULL,
  mem_used_bytes INTEGER NOT NULL,
  mem_limit_bytes INTEGER NOT NULL,
  network_rx_bytes INTEGER NOT NULL,
  network_tx_bytes INTEGER NOT NULL,
  restart_count INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_metric_samples_service_time ON metric_samples(service_id, sampled_at);
CREATE INDEX IF NOT EXISTS idx_metric_samples_time ON metric_samples(sampled_at);
`)
	return err
}

func migratePersistenceBackups(ctx context.Context, tx *sql.Tx) error {
	for _, stmt := range []string{
		`ALTER TABLE services ADD COLUMN data_path TEXT`,
		`ALTER TABLE releases ADD COLUMN data_path TEXT`,
		`ALTER TABLE operations ADD COLUMN backup_id TEXT`,
	} {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	_, err := tx.ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS backups (
  id TEXT PRIMARY KEY,
  service_id TEXT NOT NULL,
  filename TEXT NOT NULL,
  size_bytes INTEGER NOT NULL,
  created_at TIMESTAMP NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_backups_service ON backups(service_id, created_at DESC, id DESC);
`)
	return err
}

func migrateDomains(ctx context.Context, tx *sql.Tx) error {
	columns := []string{
		`domain_type TEXT NOT NULL DEFAULT 'custom'`,
		`domain_status TEXT NOT NULL DEFAULT 'pending'`,
		`dns_target TEXT NOT NULL DEFAULT ''`,
		`dns_instructions TEXT NOT NULL DEFAULT ''`,
		`certificate_status TEXT NOT NULL DEFAULT 'none'`,
		`certificate_expires_at TIMESTAMP`,
		`certificate_error TEXT NOT NULL DEFAULT ''`,
		`certificate_attempts INTEGER NOT NULL DEFAULT 0`,
		`certificate_next_attempt_at TIMESTAMP`,
		`updated_at TIMESTAMP`,
	}
	for _, col := range columns {
		if _, err := tx.ExecContext(ctx, `ALTER TABLE domains ADD COLUMN `+col); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE domains SET domain_type=CASE WHEN managed=1 THEN 'managed' ELSE 'custom' END`); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE domains SET domain_status=CASE WHEN managed=1 THEN 'active' ELSE 'verified' END`); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE domains SET updated_at=created_at WHERE updated_at IS NULL`); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `CREATE UNIQUE INDEX IF NOT EXISTS idx_domains_hostname ON domains(hostname)`); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `CREATE UNIQUE INDEX IF NOT EXISTS idx_domains_hostname_lower ON domains(lower(hostname))`)
	return err
}
