package store

import (
	"context"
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
	sv := &Service{
		ID: "svc_1", ProjectID: p.ID, Name: "Web", Slug: "web", Type: TypeWeb, Source: SourceImage,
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
