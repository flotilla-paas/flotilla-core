package store

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func newTestStore(t *testing.T) *SQLiteStore {
	t.Helper()
	st, err := Open(filepath.Join(t.TempDir(), "flotilla.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Errorf("close store: %v", err)
		}
	})
	return st
}

func seedService(t *testing.T, st *SQLiteStore) (*Project, *Service) {
	t.Helper()
	ctx := context.Background()
	now := time.Now().UTC()
	p := &Project{ID: "prj_1", Name: "Demo", Slug: "demo", Network: "flotilla-demo", CreatedAt: now}
	if err := st.CreateProject(ctx, p); err != nil {
		t.Fatalf("create project: %v", err)
	}
	env := &Environment{ID: "env_1", ProjectID: p.ID, Name: "Production", Slug: "production", Network: p.Network, CreatedAt: now}
	if err := st.CreateEnvironment(ctx, env); err != nil {
		t.Fatalf("create environment: %v", err)
	}
	sv := &Service{
		ID: "svc_1", ProjectID: p.ID, EnvironmentID: env.ID, Name: "Web", Slug: "web", Type: TypeWeb, Source: SourceImage,
		Image: "busybox:latest", ContainerPort: 80, HealthPath: "/", Replicas: 1, CreatedAt: now, UpdatedAt: now,
	}
	if err := st.CreateService(ctx, sv); err != nil {
		t.Fatalf("create service: %v", err)
	}
	return p, sv
}

func TestStoreCRUDAndEvents(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)
	p, sv := seedService(t, st)
	if got, err := st.GetProjectBySlug(ctx, p.Slug); err != nil || got.ID != p.ID {
		t.Fatalf("get project by slug: %v %v", got, err)
	}
	rel := &Release{ID: "rel_1", ServiceID: sv.ID, Image: "busybox:1", Source: SourceImage, Status: ReleaseBuilt, CreatedAt: time.Now().UTC()}
	if err := st.CreateRelease(ctx, rel); err != nil {
		t.Fatalf("create release: %v", err)
	}
	if err := st.SetDesiredRelease(ctx, sv, rel); err != nil {
		t.Fatalf("set desired: %v", err)
	}
	sv.DesiredReleaseID = rel.ID
	if ok, err := st.MarkReleaseFailed(ctx, rel); err != nil || !ok {
		t.Fatalf("mark failed: %v %v", ok, err)
	}
	if err := st.ClearFailedRelease(ctx, sv, rel); err != nil {
		t.Fatalf("clear failed: %v", err)
	}
	gotSvc, err := st.GetService(ctx, sv.ID)
	if err != nil {
		t.Fatalf("get service: %v", err)
	}
	if gotSvc.DesiredReleaseID != "" {
		t.Fatalf("desired = %q, want empty", gotSvc.DesiredReleaseID)
	}
	env := &EnvVar{ID: "env_1", ServiceID: sv.ID, Key: "A", Sealed: "x", Secret: true, UpdatedAt: time.Now().UTC()}
	if err := st.UpsertEnvVar(ctx, env); err != nil {
		t.Fatalf("upsert env: %v", err)
	}
	gotEnv, err := st.GetEnvVar(ctx, sv.ID, "A")
	if err != nil || !gotEnv.Secret {
		t.Fatalf("get env: %+v %v", gotEnv, err)
	}
	if err := st.CreateEvent(ctx, &DeployEvent{ID: "evt_1", ServiceID: sv.ID, ReleaseID: rel.ID, Kind: "deploy", Status: "started", CreatedAt: time.Now().UTC()}); err != nil {
		t.Fatalf("create event: %v", err)
	}
	evs, err := st.ListEvents(ctx, sv.ID, 10)
	if err != nil || len(evs) != 1 {
		t.Fatalf("list events: %d %v", len(evs), err)
	}
}

func TestCommitRollbackReplacesEnvAndStatuses(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)
	_, sv := seedService(t, st)
	now := time.Now().UTC()
	first := &Release{ID: "rel_1", ServiceID: sv.ID, Image: "busybox:1", Source: SourceImage, Status: ReleaseActive, CreatedAt: now}
	second := &Release{ID: "rel_2", ServiceID: sv.ID, Image: "busybox:2", Source: SourceImage, Status: ReleaseBuilt, CreatedAt: now}
	for _, r := range []*Release{first, second} {
		if err := st.CreateRelease(ctx, r); err != nil {
			t.Fatalf("create release: %v", err)
		}
	}
	if err := st.UpdateService(ctx, &Service{
		ID: sv.ID, ProjectID: sv.ProjectID, Name: sv.Name, Slug: sv.Slug, Type: sv.Type, Source: sv.Source,
		Image: sv.Image, ContainerPort: 80, HealthPath: "/", Replicas: 1, DesiredReleaseID: first.ID,
		ActiveReleaseID: first.ID, CreatedAt: sv.CreatedAt, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("seed active service: %v", err)
	}
	if err := st.UpsertEnvVar(ctx, &EnvVar{ID: "env_old", ServiceID: sv.ID, Key: "OLD", Sealed: "old", UpdatedAt: now}); err != nil {
		t.Fatalf("seed old env: %v", err)
	}
	vars := []*EnvVar{{ID: "env_new", ServiceID: sv.ID, Key: "NEW", Sealed: "new", Secret: true, UpdatedAt: now}}
	if err := st.CommitRollback(ctx, sv, second, vars); err != nil {
		t.Fatalf("commit rollback: %v", err)
	}
	gotSvc, err := st.GetService(ctx, sv.ID)
	if err != nil {
		t.Fatalf("get service: %v", err)
	}
	if gotSvc.ActiveReleaseID != second.ID || gotSvc.DesiredReleaseID != second.ID {
		t.Fatalf("service pointers = %q/%q, want %q", gotSvc.ActiveReleaseID, gotSvc.DesiredReleaseID, second.ID)
	}
	envs, err := st.ListEnvVars(ctx, sv.ID)
	if err != nil {
		t.Fatalf("list env: %v", err)
	}
	if len(envs) != 1 || envs[0].Key != "NEW" || !envs[0].Secret {
		t.Fatalf("envs = %+v", envs)
	}
	gotFirst, err := st.GetRelease(ctx, first.ID)
	if err != nil {
		t.Fatalf("get first: %v", err)
	}
	gotSecond, err := st.GetRelease(ctx, second.ID)
	if err != nil {
		t.Fatalf("get second: %v", err)
	}
	if gotFirst.Status != ReleaseInactive || gotSecond.Status != ReleaseActive {
		t.Fatalf("statuses = %q/%q, want inactive/active", gotFirst.Status, gotSecond.Status)
	}
	missing := &Release{ID: "rel_missing", ServiceID: sv.ID, Image: "x", Source: SourceImage, Status: ReleaseBuilt, CreatedAt: now}
	if err := st.CommitRollback(ctx, sv, missing, vars); !errors.Is(err, ErrNotFound) {
		t.Fatalf("rollback missing release error = %v, want ErrNotFound", err)
	}
	envs, err = st.ListEnvVars(ctx, sv.ID)
	if err != nil {
		t.Fatalf("list env after failed rollback: %v", err)
	}
	if len(envs) != 1 || envs[0].Key != "NEW" {
		t.Fatalf("env changed after failed rollback: %+v", envs)
	}
}

func TestLegacyV0MigrationCreatesProductionEnvironment(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "legacy.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("open legacy: %v", err)
	}
	if _, err := db.Exec(v0Schema); err != nil {
		t.Fatalf("legacy schema: %v", err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	stmts := []struct {
		query string
		args  []any
	}{
		{`INSERT INTO projects (id,name,slug,network,created_at) VALUES (?,?,?,?,?)`, []any{"prj_old", "Old", "old", "flotilla-old", now}},
		{`INSERT INTO services (id,project_id,name,slug,type,source,image,repo_url,git_ref,start_cmd,container_port,health_path,replicas,created_at,updated_at) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, []any{"svc_old", "prj_old", "Web", "web", "web", "image", "busybox:latest", "https://example.com/web.git", "main", "--port=8080", 8080, "/ready", 2, now, now}},
		{`INSERT INTO services (id,project_id,name,slug,type,source,image,container_port,health_path,replicas,engine,created_at,updated_at) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?)`, []any{"svc_db", "prj_old", "DB", "db", "database", "image", "postgres:16", 5432, "/", 1, "postgres", now, now}},
		{`INSERT INTO releases (id,service_id,image,source,status,env_snapshot,created_at) VALUES (?,?,?,?,?,?,?)`, []any{"rel_old", "svc_old", "busybox:latest", "image", "active", "sealed-snapshot-value", now}},
		{`UPDATE services SET desired_release_id=?, active_release_id=? WHERE id=?`, []any{"rel_old", "rel_old", "svc_old"}},
		{`INSERT INTO env_vars (id,service_id,key,sealed,secret,updated_at) VALUES (?,?,?,?,?,?)`, []any{"env_old", "svc_old", "KEY", "sealed", 1, now}},
		{`INSERT INTO domains (id,service_id,hostname,managed,created_at) VALUES (?,?,?,?,?)`, []any{"dom_old", "svc_old", "web.example.com", 1, now}},
		{`INSERT INTO attachments (id,service_id,provider_id,env_key,created_at) VALUES (?,?,?,?,?)`, []any{"att_old", "svc_old", "svc_db", "DATABASE_URL", now}},
		{`INSERT INTO deploy_events (id,service_id,release_id,kind,status,created_at) VALUES (?,?,?,?,?,?)`, []any{"evt_old", "svc_old", "rel_old", "deploy", "succeeded", now}},
	}
	for _, stmt := range stmts {
		if _, err := db.Exec(stmt.query, stmt.args...); err != nil {
			t.Fatalf("seed legacy %q: %v", stmt.query, err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close legacy: %v", err)
	}

	st, err := Open(path)
	if err != nil {
		t.Fatalf("open migrated: %v", err)
	}
	envs, err := st.ListEnvironments(ctx, "prj_old")
	if err != nil {
		t.Fatalf("list environments: %v", err)
	}
	if len(envs) != 1 || envs[0].Slug != "production" || envs[0].Network != "flotilla-old" {
		t.Fatalf("migrated environments = %+v", envs)
	}
	sv, err := st.GetService(ctx, "svc_old")
	if err != nil {
		t.Fatalf("get migrated service: %v", err)
	}
	if sv.EnvironmentID != envs[0].ID || sv.ProjectID != "prj_old" {
		t.Fatalf("migrated service = %+v", sv)
	}
	if sv.ContainerPort != 8080 || sv.HealthPath != "/ready" || sv.Replicas != 2 || sv.StartCmd != "--port=8080" || sv.ActiveReleaseID != "rel_old" || sv.DesiredReleaseID != "rel_old" {
		t.Fatalf("migrated service runtime continuity = %+v", sv)
	}
	rel, err := st.GetRelease(ctx, "rel_old")
	if err != nil {
		t.Fatalf("get migrated release: %v", err)
	}
	if rel.ServiceID != "svc_old" || rel.EnvSnapshot != "sealed-snapshot-value" || rel.ContainerPort != 8080 || rel.HealthPath != "/ready" || rel.Replicas != 2 || rel.StartCmd != "--port=8080" || rel.RepoURL != "https://example.com/web.git" || rel.GitRef != "main" {
		t.Fatalf("migrated release snapshot = %+v", rel)
	}
	if vars, err := st.ListEnvVars(ctx, "svc_old"); err != nil || len(vars) != 1 || vars[0].Key != "KEY" {
		t.Fatalf("migrated env vars = %+v err=%v", vars, err)
	}
	if domains, err := st.ListDomains(ctx, "svc_old"); err != nil || len(domains) != 1 || domains[0].Hostname != "web.example.com" {
		t.Fatalf("migrated domains = %+v err=%v", domains, err)
	}
	atts, err := st.ListAttachments(ctx, "svc_old")
	if err != nil || len(atts) != 1 || atts[0].ID != "att_old" || atts[0].ProviderID != "svc_db" || atts[0].EnvKey != "DATABASE_URL" {
		t.Fatalf("migrated attachments = %+v err=%v", atts, err)
	}
	if events, err := st.ListEvents(ctx, "svc_old", 10); err != nil || len(events) != 1 || events[0].ID != "evt_old" {
		t.Fatalf("migrated events = %+v err=%v", events, err)
	}
	if err := st.Close(); err != nil {
		t.Fatalf("close migrated: %v", err)
	}

	again, err := Open(path)
	if err != nil {
		t.Fatalf("reopen migrated: %v", err)
	}
	defer func() {
		if err := again.Close(); err != nil {
			t.Errorf("close reopened: %v", err)
		}
	}()
	if got, err := again.GetService(ctx, "svc_old"); err != nil || got.EnvironmentID != envs[0].ID {
		t.Fatalf("reopened service = %+v err=%v", got, err)
	}
	if got, err := again.ListEnvironments(ctx, "prj_old"); err != nil || len(got) != 1 {
		t.Fatalf("reopened environments = %+v err=%v", got, err)
	}
}

func TestEnvironmentScopedUniqueness(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)
	now := time.Now().UTC()
	p := &Project{ID: "prj_a", Name: "A", Slug: "a", Network: "flotilla-a", CreatedAt: now}
	if err := st.CreateProject(ctx, p); err != nil {
		t.Fatalf("create project: %v", err)
	}
	if err := st.CreateProject(ctx, &Project{ID: "prj_dup", Name: "A2", Slug: "a", Network: "flotilla-a2", CreatedAt: now}); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate project slug error = %v", err)
	}
	prod := &Environment{ID: "env_prod", ProjectID: p.ID, Name: "Production", Slug: "production", Network: "flotilla-a-prod", CreatedAt: now}
	stage := &Environment{ID: "env_stage", ProjectID: p.ID, Name: "Staging", Slug: "staging", Network: "flotilla-a-stage", CreatedAt: now}
	for _, env := range []*Environment{prod, stage} {
		if err := st.CreateEnvironment(ctx, env); err != nil {
			t.Fatalf("create environment %s: %v", env.Slug, err)
		}
	}
	if err := st.CreateEnvironment(ctx, &Environment{ID: "env_dup", ProjectID: p.ID, Name: "Staging", Slug: "staging", Network: "flotilla-a-dup", CreatedAt: now}); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate environment slug error = %v", err)
	}
	p2 := &Project{ID: "prj_b", Name: "B", Slug: "b", Network: "flotilla-b", CreatedAt: now}
	if err := st.CreateProject(ctx, p2); err != nil {
		t.Fatalf("create second project: %v", err)
	}
	if err := st.CreateEnvironment(ctx, &Environment{ID: "env_b", ProjectID: p2.ID, Name: "Staging", Slug: "staging", Network: "flotilla-b-stage", CreatedAt: now}); err != nil {
		t.Fatalf("same environment slug in another project: %v", err)
	}
	svc := func(ref string, env *Environment) *Service {
		return &Service{ID: ServiceID(ref), ProjectID: p.ID, EnvironmentID: env.ID, Name: "Web", Slug: "web", Type: TypeWeb, Source: SourceImage, Image: "busybox", ContainerPort: 80, HealthPath: "/", Replicas: 1, CreatedAt: now, UpdatedAt: now}
	}
	if err := st.CreateService(ctx, svc("svc_prod", prod)); err != nil {
		t.Fatalf("create production service: %v", err)
	}
	if err := st.CreateService(ctx, svc("svc_stage", stage)); err != nil {
		t.Fatalf("same service slug in another environment: %v", err)
	}
	if err := st.CreateService(ctx, svc("svc_dup", stage)); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate service slug error = %v", err)
	}
	prodSvcs, err := st.ListServicesByEnvironment(ctx, prod.ID)
	if err != nil || len(prodSvcs) != 1 || prodSvcs[0].ID != "svc_prod" {
		t.Fatalf("production services = %+v err=%v", prodSvcs, err)
	}
	stageSvcs, err := st.ListServicesByEnvironment(ctx, stage.ID)
	if err != nil || len(stageSvcs) != 1 || stageSvcs[0].ID != "svc_stage" {
		t.Fatalf("staging services = %+v err=%v", stageSvcs, err)
	}
}

func TestAttachmentEnvironmentIsolation(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)
	now := time.Now().UTC()
	p := &Project{ID: "prj_iso", Name: "Iso", Slug: "iso", Network: "flotilla-iso", CreatedAt: now}
	if err := st.CreateProject(ctx, p); err != nil {
		t.Fatalf("create project: %v", err)
	}
	prod := &Environment{ID: "env_iso_prod", ProjectID: p.ID, Name: "Production", Slug: "production", Network: "flotilla-iso-prod", CreatedAt: now}
	stage := &Environment{ID: "env_iso_stage", ProjectID: p.ID, Name: "Staging", Slug: "staging", Network: "flotilla-iso-stage", CreatedAt: now}
	for _, env := range []*Environment{prod, stage} {
		if err := st.CreateEnvironment(ctx, env); err != nil {
			t.Fatalf("create environment: %v", err)
		}
	}
	web := &Service{ID: "svc_iso_web", ProjectID: p.ID, EnvironmentID: prod.ID, Name: "Web", Slug: "web", Type: TypeWeb, Source: SourceImage, Image: "busybox", ContainerPort: 80, HealthPath: "/", Replicas: 1, CreatedAt: now, UpdatedAt: now}
	db := &Service{ID: "svc_iso_db", ProjectID: p.ID, EnvironmentID: stage.ID, Name: "DB", Slug: "db", Type: TypeDatabase, Engine: EngineRedis, Source: SourceImage, Image: "redis", ContainerPort: 6379, HealthPath: "/", Replicas: 1, CreatedAt: now, UpdatedAt: now}
	for _, svc := range []*Service{web, db} {
		if err := st.CreateService(ctx, svc); err != nil {
			t.Fatalf("create service: %v", err)
		}
	}
	if err := st.CreateAttachment(ctx, &Attachment{ID: "att_cross", ServiceID: web.ID, ProviderID: db.ID, EnvKey: "REDIS_URL", CreatedAt: now}); !errors.Is(err, ErrEnvironmentMismatch) {
		t.Fatalf("cross environment attachment error = %v", err)
	}
	peer := &Service{ID: "svc_iso_peer", ProjectID: p.ID, EnvironmentID: prod.ID, Name: "Cache", Slug: "cache", Type: TypeDatabase, Engine: EngineRedis, Source: SourceImage, Image: "redis", ContainerPort: 6379, HealthPath: "/", Replicas: 1, CreatedAt: now, UpdatedAt: now}
	if err := st.CreateService(ctx, peer); err != nil {
		t.Fatalf("create peer service: %v", err)
	}
	if err := st.CreateAttachment(ctx, &Attachment{ID: "att_same", ServiceID: web.ID, ProviderID: peer.ID, EnvKey: "REDIS_URL", CreatedAt: now}); err != nil {
		t.Fatalf("same environment attachment: %v", err)
	}
}
