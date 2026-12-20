package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

type SQLiteStore struct {
	db *sql.DB
}

func Open(path string) (*SQLiteStore, error) {
	db, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if err := migrate(db); err != nil {
		if closeErr := db.Close(); closeErr != nil {
			return nil, fmt.Errorf("migrate: %w (close: %v)", err, closeErr)
		}
		return nil, fmt.Errorf("migrate: %w", err)
	}
	return &SQLiteStore{db: db}, nil
}

func (s *SQLiteStore) Close() error { return s.db.Close() }

func closeRows(rows *sql.Rows) {
	if err := rows.Close(); err != nil {
		return
	}
}

func (s *SQLiteStore) withTx(ctx context.Context, fn func(*sql.Tx) error) (err error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() {
		if err == nil {
			return
		}
		if rbErr := tx.Rollback(); rbErr != nil && !errors.Is(rbErr, sql.ErrTxDone) {
			err = fmt.Errorf("%w (rollback: %v)", err, rbErr)
		}
	}()
	if err = fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

func wrapConflict(err error, message string) error {
	if err == nil {
		return nil
	}
	if strings.Contains(err.Error(), "UNIQUE constraint failed") {
		return fmt.Errorf("%w: %s", ErrConflict, message)
	}
	return err
}

func (s *SQLiteStore) CreateProject(ctx context.Context, p *Project) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO projects (id,name,slug,network,created_at) VALUES (?,?,?,?,?)`,
		p.ID, p.Name, p.Slug, p.Network, p.CreatedAt)
	return wrapConflict(err, "project slug already exists")
}

func (s *SQLiteStore) UpdateProject(ctx context.Context, p *Project) error {
	res, err := s.db.ExecContext(ctx, `UPDATE projects SET name=?,slug=? WHERE id=?`, p.Name, p.Slug, p.ID)
	if err != nil {
		return wrapConflict(err, "project slug already exists")
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *SQLiteStore) GetProject(ctx context.Context, id ProjectID) (*Project, error) {
	return s.scanProject(s.db.QueryRowContext(ctx,
		`SELECT id,name,slug,network,created_at FROM projects WHERE id=?`, id))
}

func (s *SQLiteStore) GetProjectBySlug(ctx context.Context, slug string) (*Project, error) {
	return s.scanProject(s.db.QueryRowContext(ctx,
		`SELECT id,name,slug,network,created_at FROM projects WHERE slug=?`, slug))
}

func (s *SQLiteStore) scanProject(row *sql.Row) (*Project, error) {
	var p Project
	err := row.Scan(&p.ID, &p.Name, &p.Slug, &p.Network, &p.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &p, nil
}

func (s *SQLiteStore) ListProjects(ctx context.Context) ([]*Project, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id,name,slug,network,created_at FROM projects ORDER BY created_at,id`)
	if err != nil {
		return nil, err
	}
	defer closeRows(rows)
	var out []*Project
	for rows.Next() {
		var p Project
		if err := rows.Scan(&p.ID, &p.Name, &p.Slug, &p.Network, &p.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, &p)
	}
	return out, rows.Err()
}

func (s *SQLiteStore) DeleteProject(ctx context.Context, id ProjectID) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM projects WHERE id=?`, id)
	return err
}

func (s *SQLiteStore) CreateEnvironment(ctx context.Context, e *Environment) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO environments (id,project_id,name,slug,network,created_at) VALUES (?,?,?,?,?,?)`,
		e.ID, e.ProjectID, e.Name, e.Slug, e.Network, e.CreatedAt)
	return wrapConflict(err, "environment slug already exists in project")
}

func (s *SQLiteStore) GetEnvironment(ctx context.Context, id EnvironmentID) (*Environment, error) {
	return s.scanEnvironment(s.db.QueryRowContext(ctx,
		`SELECT id,project_id,name,slug,network,created_at FROM environments WHERE id=?`, id))
}

func (s *SQLiteStore) GetEnvironmentBySlug(ctx context.Context, projectID ProjectID, slug string) (*Environment, error) {
	return s.scanEnvironment(s.db.QueryRowContext(ctx,
		`SELECT id,project_id,name,slug,network,created_at FROM environments WHERE project_id=? AND slug=?`, projectID, slug))
}

func (s *SQLiteStore) scanEnvironment(row *sql.Row) (*Environment, error) {
	var e Environment
	err := row.Scan(&e.ID, &e.ProjectID, &e.Name, &e.Slug, &e.Network, &e.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &e, nil
}

func (s *SQLiteStore) ListEnvironments(ctx context.Context, projectID ProjectID) ([]*Environment, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id,project_id,name,slug,network,created_at FROM environments WHERE project_id=? ORDER BY created_at,id`, projectID)
	if err != nil {
		return nil, err
	}
	defer closeRows(rows)
	var out []*Environment
	for rows.Next() {
		var e Environment
		if err := rows.Scan(&e.ID, &e.ProjectID, &e.Name, &e.Slug, &e.Network, &e.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, &e)
	}
	return out, rows.Err()
}

func (s *SQLiteStore) UpdateEnvironment(ctx context.Context, e *Environment) error {
	res, err := s.db.ExecContext(ctx, `UPDATE environments SET name=?,slug=? WHERE id=?`, e.Name, e.Slug, e.ID)
	if err != nil {
		return wrapConflict(err, "environment slug already exists in project")
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *SQLiteStore) DeleteEnvironment(ctx context.Context, id EnvironmentID) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM environments WHERE id=?`, id)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *SQLiteStore) CreateService(ctx context.Context, sv *Service) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO services (id,project_id,environment_id,name,slug,type,source,image,repo_url,git_ref,build_path,start_cmd,container_port,health_path,replicas,desired_release_id,active_release_id,engine,data_path,node_id,created_at,updated_at)
		 VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		sv.ID, sv.ProjectID, sv.EnvironmentID, sv.Name, sv.Slug, sv.Type, sv.Source, sv.Image, sv.RepoURL, sv.GitRef, sv.BuildPath, sv.StartCmd,
		sv.ContainerPort, sv.HealthPath, sv.Replicas, sv.DesiredReleaseID, sv.ActiveReleaseID, sv.Engine, sv.DataPath, sv.NodeID, sv.CreatedAt, sv.UpdatedAt)
	return wrapConflict(err, "service slug already exists in environment")
}

func (s *SQLiteStore) scanService(sc interface{ Scan(...any) error }) (*Service, error) {
	var sv Service
	var image, repo, ref, bpath, scmd, drel, arel, engine, dataPath, nodeID sql.NullString
	err := sc.Scan(&sv.ID, &sv.ProjectID, &sv.EnvironmentID, &sv.Name, &sv.Slug, &sv.Type, &sv.Source,
		&image, &repo, &ref, &bpath, &scmd, &sv.ContainerPort, &sv.HealthPath, &sv.Replicas,
		&drel, &arel, &engine, &dataPath, &nodeID, &sv.CreatedAt, &sv.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	sv.Image, sv.RepoURL, sv.GitRef, sv.BuildPath, sv.StartCmd = image.String, repo.String, ref.String, bpath.String, scmd.String
	sv.DesiredReleaseID, sv.ActiveReleaseID, sv.Engine, sv.DataPath = ReleaseID(drel.String), ReleaseID(arel.String), EngineType(engine.String), dataPath.String
	sv.NodeID = NodeID(nodeID.String)
	return &sv, nil
}

const svcCols = `id,project_id,environment_id,name,slug,type,source,image,repo_url,git_ref,build_path,start_cmd,container_port,health_path,replicas,desired_release_id,active_release_id,engine,data_path,node_id,created_at,updated_at`

func (s *SQLiteStore) GetService(ctx context.Context, id ServiceID) (*Service, error) {
	return s.scanService(s.db.QueryRowContext(ctx, `SELECT `+svcCols+` FROM services WHERE id=?`, id))
}

func (s *SQLiteStore) ListServices(ctx context.Context, projectID ProjectID) ([]*Service, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+svcCols+` FROM services WHERE project_id=? ORDER BY created_at,id`, projectID)
	if err != nil {
		return nil, err
	}
	defer closeRows(rows)
	return s.collectServices(rows)
}

func (s *SQLiteStore) ListServicesByEnvironment(ctx context.Context, environmentID EnvironmentID) ([]*Service, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+svcCols+` FROM services WHERE environment_id=? ORDER BY created_at,id`, environmentID)
	if err != nil {
		return nil, err
	}
	defer closeRows(rows)
	return s.collectServices(rows)
}

func (s *SQLiteStore) ListAllServices(ctx context.Context) ([]*Service, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+svcCols+` FROM services ORDER BY created_at,id`)
	if err != nil {
		return nil, err
	}
	defer closeRows(rows)
	return s.collectServices(rows)
}

func (s *SQLiteStore) collectServices(rows *sql.Rows) ([]*Service, error) {
	var out []*Service
	for rows.Next() {
		sv, err := s.scanService(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, sv)
	}
	return out, rows.Err()
}

func (s *SQLiteStore) UpdateService(ctx context.Context, sv *Service) error {
	sv.UpdatedAt = time.Now().UTC()
	_, err := s.db.ExecContext(ctx,
		`UPDATE services SET name=?,slug=?,type=?,source=?,image=?,repo_url=?,git_ref=?,build_path=?,start_cmd=?,container_port=?,health_path=?,replicas=?,desired_release_id=?,active_release_id=?,engine=?,data_path=?,node_id=?,updated_at=? WHERE id=?`,
		sv.Name, sv.Slug, sv.Type, sv.Source, sv.Image, sv.RepoURL, sv.GitRef, sv.BuildPath, sv.StartCmd,
		sv.ContainerPort, sv.HealthPath, sv.Replicas, sv.DesiredReleaseID, sv.ActiveReleaseID, sv.Engine, sv.DataPath, sv.NodeID, sv.UpdatedAt, sv.ID)
	return err
}

func (s *SQLiteStore) UpdateServiceWithWebhookRef(ctx context.Context, sv *Service, ref string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() {
		if err := tx.Rollback(); err != nil && !errors.Is(err, sql.ErrTxDone) {
			return
		}
	}()
	sv.UpdatedAt = time.Now().UTC()
	if _, err := tx.ExecContext(ctx,
		`UPDATE services SET name=?,slug=?,type=?,source=?,image=?,repo_url=?,git_ref=?,build_path=?,start_cmd=?,container_port=?,health_path=?,replicas=?,desired_release_id=?,active_release_id=?,engine=?,data_path=?,node_id=?,updated_at=? WHERE id=?`,
		sv.Name, sv.Slug, sv.Type, sv.Source, sv.Image, sv.RepoURL, sv.GitRef, sv.BuildPath, sv.StartCmd,
		sv.ContainerPort, sv.HealthPath, sv.Replicas, sv.DesiredReleaseID, sv.ActiveReleaseID, sv.Engine, sv.DataPath, sv.NodeID, sv.UpdatedAt, sv.ID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE webhook_configs SET ref=?,updated_at=? WHERE service_id=?`,
		ref, sv.UpdatedAt, sv.ID); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *SQLiteStore) MarkReleaseFailed(ctx context.Context, r *Release) (bool, error) {
	res, err := s.db.ExecContext(ctx,
		`UPDATE releases SET status=?,message=? WHERE id=? AND status<>?`,
		ReleaseFailed, r.Message, r.ID, ReleaseActive)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

func (s *SQLiteStore) SetDesiredRelease(ctx context.Context, sv *Service, rel *Release) error {
	res, err := s.db.ExecContext(ctx,
		`UPDATE services SET desired_release_id=?,updated_at=? WHERE id=?`,
		rel.ID, time.Now().UTC(), sv.ID)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *SQLiteStore) ClearFailedRelease(ctx context.Context, sv *Service, rel *Release) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE services SET desired_release_id=CASE WHEN active_release_id<>'' AND EXISTS (SELECT 1 FROM releases WHERE id=services.active_release_id AND status=?) THEN active_release_id ELSE '' END,updated_at=? WHERE id=? AND desired_release_id=?`,
		ReleaseActive, time.Now().UTC(), sv.ID, rel.ID)
	return err
}

func (s *SQLiteStore) DeleteService(ctx context.Context, id ServiceID) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM services WHERE id=?`, id)
	return err
}

func (s *SQLiteStore) CreateRelease(ctx context.Context, r *Release) error {
	attachments, err := jsonAttachments(r.Attachments)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx,
		`INSERT INTO releases (id,service_id,image,image_digest,source,git_commit,status,message,repo_url,git_ref,build_path,start_cmd,container_port,health_path,replicas,engine,data_path,attachments,env_snapshot,attachments_snapshot,rollback_of,created_at)
		 VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		r.ID, r.ServiceID, r.Image, r.ImageDigest, r.Source, r.GitCommit, r.Status, r.Message,
		r.RepoURL, r.GitRef, r.BuildPath, r.StartCmd, r.ContainerPort, r.HealthPath, r.Replicas,
		r.Engine, r.DataPath, attachments, r.EnvSnapshot, r.AttachmentsSnapshot, r.RollbackOf, r.CreatedAt)
	return err
}

const releaseCols = `id,service_id,image,image_digest,source,git_commit,status,message,repo_url,git_ref,build_path,start_cmd,container_port,health_path,replicas,engine,data_path,attachments,env_snapshot,attachments_snapshot,rollback_of,created_at`

func scanRelease(sc interface{ Scan(...any) error }) (*Release, error) {
	var r Release
	var digest, commit, msg, repo, ref, bpath, scmd, engine, dataPath, attachments, env, attSnap, rollback sql.NullString
	err := sc.Scan(&r.ID, &r.ServiceID, &r.Image, &digest, &r.Source, &commit, &r.Status, &msg,
		&repo, &ref, &bpath, &scmd, &r.ContainerPort, &r.HealthPath, &r.Replicas, &engine, &dataPath,
		&attachments, &env, &attSnap, &rollback, &r.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	r.ImageDigest, r.GitCommit, r.Message = digest.String, commit.String, msg.String
	r.RepoURL, r.GitRef, r.BuildPath, r.StartCmd = repo.String, ref.String, bpath.String, scmd.String
	r.Engine = EngineType(engine.String)
	r.DataPath = dataPath.String
	r.EnvSnapshot, r.AttachmentsSnapshot = env.String, attSnap.String
	r.RollbackOf = ReleaseID(rollback.String)
	if attachments.String != "" {
		if err := json.Unmarshal([]byte(attachments.String), &r.Attachments); err != nil {
			return nil, err
		}
	}
	return &r, nil
}

func jsonAttachments(atts []ReleaseAttachment) (string, error) {
	if atts == nil {
		return "", nil
	}
	raw, err := json.Marshal(atts)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

func (s *SQLiteStore) GetRelease(ctx context.Context, id ReleaseID) (*Release, error) {
	return scanRelease(s.db.QueryRowContext(ctx, `SELECT `+releaseCols+` FROM releases WHERE id=?`, id))
}

func (s *SQLiteStore) ListReleases(ctx context.Context, serviceID ServiceID) ([]*Release, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+releaseCols+` FROM releases WHERE service_id=? ORDER BY created_at DESC,id DESC`, serviceID)
	if err != nil {
		return nil, err
	}
	defer closeRows(rows)
	var out []*Release
	for rows.Next() {
		r, err := scanRelease(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *SQLiteStore) UpdateRelease(ctx context.Context, r *Release) error {
	attachments, err := jsonAttachments(r.Attachments)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx,
		`UPDATE releases SET image=?,image_digest=?,source=?,status=?,message=?,git_commit=?,repo_url=?,git_ref=?,build_path=?,start_cmd=?,container_port=?,health_path=?,replicas=?,engine=?,data_path=?,attachments=?,env_snapshot=?,attachments_snapshot=?,rollback_of=? WHERE id=?`,
		r.Image, r.ImageDigest, r.Source, r.Status, r.Message, r.GitCommit, r.RepoURL, r.GitRef, r.BuildPath, r.StartCmd,
		r.ContainerPort, r.HealthPath, r.Replicas, r.Engine, r.DataPath, attachments, r.EnvSnapshot, r.AttachmentsSnapshot, r.RollbackOf, r.ID)
	return err
}

func (s *SQLiteStore) CommitRollback(ctx context.Context, sv *Service, rel *Release, vars []*EnvVar) error {
	return s.commitRollback(ctx, sv, rel, vars, nil, false)
}

func (s *SQLiteStore) CommitRollbackSnapshot(ctx context.Context, sv *Service, rel *Release, vars []*EnvVar, atts []*Attachment) error {
	return s.commitRollback(ctx, sv, rel, vars, atts, true)
}

func (s *SQLiteStore) commitRollback(ctx context.Context, sv *Service, rel *Release, vars []*EnvVar, atts []*Attachment, replaceAttachments bool) error {
	return s.withTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM env_vars WHERE service_id=?`, sv.ID); err != nil {
			return err
		}
		for _, v := range vars {
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO env_vars (id,service_id,key,sealed,secret,updated_at) VALUES (?,?,?,?,?,?)`,
				v.ID, v.ServiceID, v.Key, v.Sealed, boolToInt(v.Secret), v.UpdatedAt); err != nil {
				return err
			}
		}
		if replaceAttachments {
			if _, err := tx.ExecContext(ctx, `DELETE FROM attachments WHERE service_id=?`, sv.ID); err != nil {
				return err
			}
			for _, a := range atts {
				if _, err := tx.ExecContext(ctx,
					`INSERT INTO attachments (id,service_id,provider_id,env_key,created_at) VALUES (?,?,?,?,?)`,
					a.ID, a.ServiceID, a.ProviderID, a.EnvKey, a.CreatedAt); err != nil {
					return err
				}
			}
		}
		replicas := sv.Replicas
		if rel.Replicas > 0 {
			replicas = rel.Replicas
		}
		port := sv.ContainerPort
		if rel.ContainerPort > 0 {
			port = rel.ContainerPort
		}
		health := sv.HealthPath
		if rel.HealthPath != "" {
			health = rel.HealthPath
		}
		source := sv.Source
		if rel.Source != "" {
			source = rel.Source
		}
		engine := sv.Engine
		if rel.Engine != "" {
			engine = rel.Engine
		}
		dataPath := sv.DataPath
		if rel.DataPath != "" {
			dataPath = rel.DataPath
		}
		repoURL, gitRef, buildPath, startCmd := sv.RepoURL, sv.GitRef, sv.BuildPath, sv.StartCmd
		if rel.RepoURL != "" || rel.Source == SourceGit {
			repoURL = rel.RepoURL
		}
		if rel.GitRef != "" || rel.Source == SourceGit {
			gitRef = rel.GitRef
		}
		if rel.BuildPath != "" || rel.Source == SourceGit {
			buildPath = rel.BuildPath
		}
		if rel.StartCmd != "" || rel.ContainerPort > 0 {
			startCmd = rel.StartCmd
		}
		res, err := tx.ExecContext(ctx,
			`UPDATE services SET source=?,image=?,repo_url=?,git_ref=?,build_path=?,start_cmd=?,container_port=?,health_path=?,replicas=?,engine=?,data_path=?,desired_release_id=?,active_release_id=?,updated_at=? WHERE id=?`,
			source, rel.Image, repoURL, gitRef, buildPath, startCmd, port, health, replicas, engine, dataPath,
			rel.ID, rel.ID, time.Now().UTC(), sv.ID)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n == 0 {
			return ErrNotFound
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE releases SET status=? WHERE service_id=? AND id<>? AND status=?`,
			ReleaseInactive, sv.ID, rel.ID, ReleaseActive); err != nil {
			return err
		}
		relRes, err := tx.ExecContext(ctx,
			`UPDATE releases SET status=?,message=? WHERE id=? AND service_id=?`,
			ReleaseActive, "", rel.ID, sv.ID)
		if err != nil {
			return err
		}
		relN, err := relRes.RowsAffected()
		if err != nil {
			return err
		}
		if relN == 0 {
			return ErrNotFound
		}
		return nil
	})
}

func (s *SQLiteStore) UpsertEnvVar(ctx context.Context, e *EnvVar) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO env_vars (id,service_id,key,sealed,secret,updated_at) VALUES (?,?,?,?,?,?)
		 ON CONFLICT(service_id,key) DO UPDATE SET sealed=excluded.sealed, secret=excluded.secret, updated_at=excluded.updated_at`,
		e.ID, e.ServiceID, e.Key, e.Sealed, boolToInt(e.Secret), e.UpdatedAt)
	return err
}

func (s *SQLiteStore) GetEnvVar(ctx context.Context, serviceID ServiceID, key string) (*EnvVar, error) {
	var e EnvVar
	var secret int
	err := s.db.QueryRowContext(ctx,
		`SELECT id,service_id,key,sealed,secret,updated_at FROM env_vars WHERE service_id=? AND key=?`, serviceID, key).
		Scan(&e.ID, &e.ServiceID, &e.Key, &e.Sealed, &secret, &e.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	e.Secret = secret != 0
	return &e, nil
}

func (s *SQLiteStore) ListEnvVars(ctx context.Context, serviceID ServiceID) ([]*EnvVar, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id,service_id,key,sealed,secret,updated_at FROM env_vars WHERE service_id=? ORDER BY key`, serviceID)
	if err != nil {
		return nil, err
	}
	defer closeRows(rows)
	var out []*EnvVar
	for rows.Next() {
		var e EnvVar
		var secret int
		if err := rows.Scan(&e.ID, &e.ServiceID, &e.Key, &e.Sealed, &secret, &e.UpdatedAt); err != nil {
			return nil, err
		}
		e.Secret = secret != 0
		out = append(out, &e)
	}
	return out, rows.Err()
}

func (s *SQLiteStore) DeleteEnvVar(ctx context.Context, serviceID ServiceID, key string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM env_vars WHERE service_id=? AND key=?`, serviceID, key)
	return err
}

const domainCols = `id,service_id,hostname,managed,domain_type,domain_status,dns_target,dns_instructions,certificate_status,certificate_expires_at,certificate_error,certificate_attempts,certificate_next_attempt_at,created_at,updated_at`

func normalizeDomainFields(d *Domain) {
	d.Hostname = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(d.Hostname), "."))
	if d.Type == "" {
		if d.Managed {
			d.Type = DomainManaged
		} else {
			d.Type = DomainCustom
		}
	}
	if d.Status == "" {
		if d.Managed {
			d.Status = DomainActive
		} else {
			d.Status = DomainPending
		}
	}
	if d.CertificateStatus == "" {
		d.CertificateStatus = CertificateNone
	}
	if d.CreatedAt.IsZero() {
		d.CreatedAt = time.Now().UTC()
	}
	if d.UpdatedAt.IsZero() {
		d.UpdatedAt = d.CreatedAt
	}
}

func (s *SQLiteStore) CreateDomain(ctx context.Context, d *Domain) error {
	normalizeDomainFields(d)
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO domains (id,service_id,hostname,managed,domain_type,domain_status,dns_target,dns_instructions,certificate_status,certificate_expires_at,certificate_error,certificate_attempts,certificate_next_attempt_at,created_at,updated_at)
		 VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		d.ID, d.ServiceID, d.Hostname, boolToInt(d.Managed), d.Type, d.Status, d.DNSVerificationTarget, d.DNSInstructions,
		d.CertificateStatus, d.CertificateExpiresAt, d.CertificateError, d.CertificateAttempts, d.CertificateNextAttempt, d.CreatedAt, d.UpdatedAt)
	if err != nil {
		return wrapConflict(err, "domain hostname already exists")
	}
	return nil
}

func scanDomain(sc interface{ Scan(...any) error }) (*Domain, error) {
	var d Domain
	var managed int
	var domainType, domainStatus, dnsTarget, dnsInstructions, certStatus, certError sql.NullString
	var certExpires, nextAttempt, updatedAt sql.NullTime
	err := sc.Scan(&d.ID, &d.ServiceID, &d.Hostname, &managed, &domainType, &domainStatus, &dnsTarget, &dnsInstructions,
		&certStatus, &certExpires, &certError, &d.CertificateAttempts, &nextAttempt, &d.CreatedAt, &updatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	d.Managed = managed != 0
	d.Type = DomainType(domainType.String)
	d.Status = DomainStatus(domainStatus.String)
	d.DNSVerificationTarget = dnsTarget.String
	d.DNSInstructions = dnsInstructions.String
	d.CertificateStatus = CertificateStatus(certStatus.String)
	d.CertificateError = certError.String
	if certExpires.Valid {
		v := certExpires.Time
		d.CertificateExpiresAt = &v
	}
	if nextAttempt.Valid {
		v := nextAttempt.Time
		d.CertificateNextAttempt = &v
	}
	if updatedAt.Valid {
		d.UpdatedAt = updatedAt.Time
	} else {
		d.UpdatedAt = d.CreatedAt
	}
	normalizeDomainFields(&d)
	return &d, nil
}

func (s *SQLiteStore) GetDomain(ctx context.Context, id DomainID) (*Domain, error) {
	return scanDomain(s.db.QueryRowContext(ctx, `SELECT `+domainCols+` FROM domains WHERE id=?`, id))
}

func (s *SQLiteStore) GetDomainByHostname(ctx context.Context, hostname string) (*Domain, error) {
	return scanDomain(s.db.QueryRowContext(ctx, `SELECT `+domainCols+` FROM domains WHERE hostname=?`, hostname))
}

func (s *SQLiteStore) UpdateDomain(ctx context.Context, d *Domain) error {
	normalizeDomainFields(d)
	res, err := s.db.ExecContext(ctx,
		`UPDATE domains SET hostname=?,managed=?,domain_type=?,domain_status=?,dns_target=?,dns_instructions=?,certificate_status=?,certificate_expires_at=?,certificate_error=?,certificate_attempts=?,certificate_next_attempt_at=?,updated_at=? WHERE id=?`,
		d.Hostname, boolToInt(d.Managed), d.Type, d.Status, d.DNSVerificationTarget, d.DNSInstructions,
		d.CertificateStatus, d.CertificateExpiresAt, d.CertificateError, d.CertificateAttempts, d.CertificateNextAttempt, d.UpdatedAt, d.ID)
	if err != nil {
		return wrapConflict(err, "domain hostname already exists")
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *SQLiteStore) ListDomains(ctx context.Context, serviceID ServiceID) ([]*Domain, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+domainCols+` FROM domains WHERE service_id=? ORDER BY created_at,id`, serviceID)
	if err != nil {
		return nil, err
	}
	defer closeRows(rows)
	return collectDomains(rows)
}

func (s *SQLiteStore) ListAllDomains(ctx context.Context) ([]*Domain, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+domainCols+` FROM domains ORDER BY created_at,id`)
	if err != nil {
		return nil, err
	}
	defer closeRows(rows)
	return collectDomains(rows)
}

func collectDomains(rows *sql.Rows) ([]*Domain, error) {
	var out []*Domain
	for rows.Next() {
		d, err := scanDomain(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func (s *SQLiteStore) DeleteDomain(ctx context.Context, id DomainID) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM domains WHERE id=?`, id)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *SQLiteStore) CreateAttachment(ctx context.Context, a *Attachment) error {
	var serviceEnv, providerEnv EnvironmentID
	if err := s.db.QueryRowContext(ctx, `SELECT environment_id FROM services WHERE id=?`, a.ServiceID).Scan(&serviceEnv); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	if err := s.db.QueryRowContext(ctx, `SELECT environment_id FROM services WHERE id=?`, a.ProviderID).Scan(&providerEnv); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	if serviceEnv != providerEnv {
		return ErrEnvironmentMismatch
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO attachments (id,service_id,provider_id,env_key,created_at) VALUES (?,?,?,?,?)`,
		a.ID, a.ServiceID, a.ProviderID, a.EnvKey, a.CreatedAt)
	return err
}

func (s *SQLiteStore) ListAttachments(ctx context.Context, serviceID ServiceID) ([]*Attachment, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id,service_id,provider_id,env_key,created_at FROM attachments WHERE service_id=? ORDER BY created_at,id`, serviceID)
	if err != nil {
		return nil, err
	}
	defer closeRows(rows)
	var out []*Attachment
	for rows.Next() {
		var a Attachment
		if err := rows.Scan(&a.ID, &a.ServiceID, &a.ProviderID, &a.EnvKey, &a.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, &a)
	}
	return out, rows.Err()
}

func (s *SQLiteStore) DeleteAttachment(ctx context.Context, id AttachmentID) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM attachments WHERE id=?`, id)
	return err
}

func (s *SQLiteStore) CreateEvent(ctx context.Context, e *DeployEvent) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO deploy_events (id,service_id,release_id,kind,status,message,created_at) VALUES (?,?,?,?,?,?,?)`,
		e.ID, e.ServiceID, e.ReleaseID, e.Kind, e.Status, e.Message, e.CreatedAt)
	return err
}

func (s *SQLiteStore) ListEvents(ctx context.Context, serviceID ServiceID, limit int) ([]*DeployEvent, error) {
	query := `SELECT id,service_id,release_id,kind,status,message,created_at FROM deploy_events WHERE service_id=? ORDER BY created_at DESC,id DESC`
	args := []any{serviceID}
	if limit > 0 {
		query += ` LIMIT ?`
		args = append(args, limit)
	}
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer closeRows(rows)
	var out []*DeployEvent
	for rows.Next() {
		var e DeployEvent
		var rel, msg sql.NullString
		if err := rows.Scan(&e.ID, &e.ServiceID, &rel, &e.Kind, &e.Status, &msg, &e.CreatedAt); err != nil {
			return nil, err
		}
		e.ReleaseID, e.Message = ReleaseID(rel.String), msg.String
		out = append(out, &e)
	}
	return out, rows.Err()
}

func (s *SQLiteStore) ListEventsPage(ctx context.Context, serviceID ServiceID, before time.Time, beforeID EventID, limit int) ([]*DeployEvent, error) {
	query := `SELECT id,service_id,release_id,kind,status,message,created_at FROM deploy_events WHERE service_id=?`
	args := []any{serviceID}
	if beforeID != "" {
		query += ` AND (created_at < ? OR (created_at = ? AND id < ?))`
		args = append(args, before, before, beforeID)
	}
	query += ` ORDER BY created_at DESC,id DESC LIMIT ?`
	args = append(args, limit)
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer closeRows(rows)
	var out []*DeployEvent
	for rows.Next() {
		var e DeployEvent
		var rel, msg sql.NullString
		if err := rows.Scan(&e.ID, &e.ServiceID, &rel, &e.Kind, &e.Status, &msg, &e.CreatedAt); err != nil {
			return nil, err
		}
		e.ReleaseID, e.Message = ReleaseID(rel.String), msg.String
		out = append(out, &e)
	}
	return out, rows.Err()
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
