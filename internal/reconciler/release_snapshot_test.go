package reconciler

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/flotilla-paas/flotilla-core/internal/lifecycle"
	"github.com/flotilla-paas/flotilla-core/internal/store"
)

func createSnapshotService(t *testing.T, ctrl *Controller, name string, kind store.ServiceType, engine store.EngineType, image string, port int) *store.Service {
	t.Helper()
	ctx := context.Background()
	svcs, err := ctrl.Store().ListAllServices(ctx)
	if err != nil {
		t.Fatalf("list services: %v", err)
	}
	var projectID store.ProjectID
	var envID store.EnvironmentID
	if len(svcs) > 0 {
		projectID = svcs[0].ProjectID
		envID = svcs[0].EnvironmentID
	} else {
		p, perr := ctrl.CreateProject(ctx, "Snapshot Demo")
		if perr != nil {
			t.Fatalf("create project: %v", perr)
		}
		envs, eerr := ctrl.Store().ListEnvironments(ctx, p.ID)
		if eerr != nil || len(envs) == 0 {
			t.Fatalf("list environments: %v", eerr)
		}
		projectID = p.ID
		envID = envs[0].ID
	}
	sv, err := ctrl.CreateService(ctx, CreateServiceInput{
		ProjectID:     projectID,
		EnvironmentID: envID,
		Name:          name,
		Type:          kind,
		Source:        store.SourceImage,
		Image:         image,
		ContainerPort: port,
		Engine:        engine,
	})
	if err != nil {
		t.Fatalf("create service %s: %v", name, err)
	}
	return sv
}

func releasesForService(t *testing.T, ctrl *Controller, sid store.ServiceID) []*store.Release {
	t.Helper()
	rels, err := ctrl.Store().ListReleases(context.Background(), sid)
	if err != nil {
		t.Fatalf("list releases: %v", err)
	}
	return rels
}

func operationsForService(t *testing.T, ctrl *Controller, sid store.ServiceID) []*store.Operation {
	t.Helper()
	ops, err := ctrl.Store().ListOperations(context.Background(), store.OperationFilter{ServiceID: sid})
	if err != nil {
		t.Fatalf("list operations: %v", err)
	}
	return ops
}

func TestConfigChangeCreatesReleaseAndRestartOperation(t *testing.T) {
	ctx := context.Background()
	ctrl, be := newTestController(t)
	sv := newTestService(t, ctrl)
	first, err := ctrl.Deploy(ctx, sv.ID)
	if err != nil {
		t.Fatalf("deploy: %v", err)
	}
	if err := ctrl.SetEnv(ctx, sv.ID, "KEY", "secret-one", true); err != nil {
		t.Fatalf("set env: %v", err)
	}
	rels := releasesForService(t, ctrl, sv.ID)
	if len(rels) != 2 {
		t.Fatalf("releases = %d, want 2", len(rels))
	}
	target := rels[0]
	if target.ID == first.ID || target.Status != store.ReleaseActive {
		t.Fatalf("target release = %+v", target)
	}
	if target.Image != "busybox:latest" || target.ContainerPort != 80 || target.HealthPath != "/" || target.Replicas != 1 {
		t.Fatalf("snapshot metadata = %+v", target)
	}
	if target.EnvSnapshot == "" || strings.Contains(target.EnvSnapshot, "secret-one") {
		t.Fatalf("env snapshot leaked or empty: %q", target.EnvSnapshot)
	}
	env, err := ctrl.envFromSnapshot(target.EnvSnapshot)
	if err != nil || env["KEY"] != "secret-one" {
		t.Fatalf("snapshot env = %v err=%v", env, err)
	}
	ops := operationsForService(t, ctrl, sv.ID)
	if len(ops) != 2 {
		t.Fatalf("operations = %d, want 2", len(ops))
	}
	if ops[0].Kind != lifecycle.OperationRestart || ops[0].Status != lifecycle.OperationSucceeded {
		t.Fatalf("config operation = %+v", ops[0])
	}
	if ops[0].TargetReleaseID != target.ID || ops[0].PreviousReleaseID != first.ID {
		t.Fatalf("config operation releases = %+v", ops[0])
	}
	if be.reconcileIntent.Env["KEY"] != "secret-one" {
		t.Fatalf("runtime env = %v", be.reconcileIntent.Env)
	}
	gotFirst, err := ctrl.Store().GetRelease(ctx, first.ID)
	if err != nil || gotFirst.Status != store.ReleaseInactive {
		t.Fatalf("first release = %+v err=%v", gotFirst, err)
	}
}

func TestFailedConfigRestartKeepsPreviousActiveAndRetries(t *testing.T) {
	ctx := context.Background()
	ctrl, be := newTestController(t)
	sv := newTestService(t, ctrl)
	first, err := ctrl.Deploy(ctx, sv.ID)
	if err != nil {
		t.Fatalf("deploy: %v", err)
	}
	be.failReconcile = true
	if err := ctrl.SetEnv(ctx, sv.ID, "KEY", "pending-two", true); err == nil {
		t.Fatal("expected config restart failure")
	}
	gotSvc, err := ctrl.Store().GetService(ctx, sv.ID)
	if err != nil {
		t.Fatalf("get service: %v", err)
	}
	if gotSvc.ActiveReleaseID != first.ID || gotSvc.DesiredReleaseID != first.ID {
		t.Fatalf("service pointers = active %q desired %q, want %q", gotSvc.ActiveReleaseID, gotSvc.DesiredReleaseID, first.ID)
	}
	rels := releasesForService(t, ctrl, sv.ID)
	if len(rels) != 2 {
		t.Fatalf("releases = %d, want 2", len(rels))
	}
	failedTarget := rels[0]
	if failedTarget.Status != store.ReleaseInactive {
		t.Fatalf("failed target status = %q, want inactive", failedTarget.Status)
	}
	ops := operationsForService(t, ctrl, sv.ID)
	if len(ops) != 2 || ops[0].Kind != lifecycle.OperationRestart || ops[0].Status != lifecycle.OperationFailed {
		t.Fatalf("failed operation = %+v", ops[0])
	}
	env, err := ctrl.envMap(ctx, sv.ID)
	if err != nil || env["KEY"] != "pending-two" {
		t.Fatalf("persisted env = %v err=%v", env, err)
	}
	be.failReconcile = false
	retried, err := ctrl.RetryOperation(ctx, ops[0].ID)
	if err != nil {
		t.Fatalf("retry: %v", err)
	}
	final, err := ctrl.WaitOperation(context.Background(), retried.ID)
	if err != nil || final.Status != lifecycle.OperationSucceeded {
		t.Fatalf("retry final = %+v err=%v", final, err)
	}
	gotSvc, err = ctrl.Store().GetService(ctx, sv.ID)
	if err != nil {
		t.Fatalf("get service after retry: %v", err)
	}
	if gotSvc.ActiveReleaseID != failedTarget.ID || gotSvc.DesiredReleaseID != failedTarget.ID {
		t.Fatalf("service pointers after retry = active %q desired %q, want %q", gotSvc.ActiveReleaseID, gotSvc.DesiredReleaseID, failedTarget.ID)
	}
	if be.reconcileIntent.Env["KEY"] != "pending-two" {
		t.Fatalf("retried runtime env = %v", be.reconcileIntent.Env)
	}
}

func TestEncryptedAttachmentSnapshotAndRuntimeInjection(t *testing.T) {
	ctx := context.Background()
	ctrl, be := newTestController(t)
	provider := createSnapshotService(t, ctrl, "db", store.TypeDatabase, store.EnginePostgres, "postgres:16", 5432)
	if err := ctrl.SetEnv(ctx, provider.ID, "POSTGRES_PASSWORD", "supersecret", true); err != nil {
		t.Fatalf("set provider env: %v", err)
	}
	if _, err := ctrl.Deploy(ctx, provider.ID); err != nil {
		t.Fatalf("deploy provider: %v", err)
	}
	web := createSnapshotService(t, ctrl, "web", store.TypeWeb, "", "busybox:latest", 80)
	if err := ctrl.Attach(ctx, web.ID, provider.ID, "DATABASE_URL"); err != nil {
		t.Fatalf("attach: %v", err)
	}
	rel, err := ctrl.Deploy(ctx, web.ID)
	if err != nil {
		t.Fatalf("deploy web: %v", err)
	}
	target, err := ctrl.Store().GetRelease(ctx, rel.ID)
	if err != nil {
		t.Fatalf("get release: %v", err)
	}
	if len(target.Attachments) != 1 || target.Attachments[0].EnvKey != "DATABASE_URL" || target.Attachments[0].ProviderID != provider.ID {
		t.Fatalf("attachment metadata = %+v", target.Attachments)
	}
	if target.AttachmentsSnapshot == "" || strings.Contains(target.AttachmentsSnapshot, "supersecret") || strings.Contains(target.AttachmentsSnapshot, "postgres://") {
		t.Fatalf("attachment snapshot leaked or empty: %q", target.AttachmentsSnapshot)
	}
	conn := be.reconcileIntent.Env["DATABASE_URL"]
	if !strings.Contains(conn, "supersecret") || !strings.Contains(conn, provider.Slug) {
		t.Fatalf("runtime attachment env = %q", conn)
	}
	snaps, err := ctrl.attachmentSnapshotList(target)
	if err != nil || len(snaps) != 1 || snaps[0].Value != conn {
		t.Fatalf("encrypted attachment snapshot = %+v err=%v", snaps, err)
	}
}

func TestScaleSnapshotAndRuntimeIntent(t *testing.T) {
	ctx := context.Background()
	ctrl, be := newTestController(t)
	sv := newTestService(t, ctrl)
	if err := ctrl.SetEnv(ctx, sv.ID, "KEY", "kept", false); err != nil {
		t.Fatalf("set env: %v", err)
	}
	first, err := ctrl.Deploy(ctx, sv.ID)
	if err != nil {
		t.Fatalf("deploy: %v", err)
	}
	if err := ctrl.Scale(ctx, sv.ID, 3); err != nil {
		t.Fatalf("scale: %v", err)
	}
	rels := releasesForService(t, ctrl, sv.ID)
	if len(rels) != 2 {
		t.Fatalf("releases = %d, want 2", len(rels))
	}
	target := rels[0]
	if target.Replicas != 3 || target.Status != store.ReleaseActive {
		t.Fatalf("scale release = %+v", target)
	}
	if target.EnvSnapshot != first.EnvSnapshot {
		t.Fatalf("scale release did not preserve env snapshot")
	}
	gotSvc, err := ctrl.Store().GetService(ctx, sv.ID)
	if err != nil {
		t.Fatalf("get service: %v", err)
	}
	if gotSvc.Replicas != 3 || gotSvc.ActiveReleaseID != target.ID || gotSvc.DesiredReleaseID != target.ID {
		t.Fatalf("service after scale = %+v", gotSvc)
	}
	if be.scaleIntent.ReleaseID != target.ID || be.scaleIntent.Replicas != 3 || be.scaleIntent.Env["KEY"] != "kept" {
		t.Fatalf("scale intent = %+v", be.scaleIntent)
	}
}

func TestExactRollbackRestoresSnapshotAndKeepsDomains(t *testing.T) {
	ctx := context.Background()
	ctrl, be := newTestController(t)
	provider := createSnapshotService(t, ctrl, "cache", store.TypeDatabase, store.EngineRedis, "redis:7", 6379)
	if _, err := ctrl.Deploy(ctx, provider.ID); err != nil {
		t.Fatalf("deploy provider: %v", err)
	}
	web := createSnapshotService(t, ctrl, "web", store.TypeWeb, "", "busybox:1", 80)
	if err := ctrl.SetEnv(ctx, web.ID, "KEY", "one", true); err != nil {
		t.Fatalf("set env one: %v", err)
	}
	if err := ctrl.Attach(ctx, web.ID, provider.ID, "REDIS_URL"); err != nil {
		t.Fatalf("attach: %v", err)
	}
	first, err := ctrl.Deploy(ctx, web.ID)
	if err != nil {
		t.Fatalf("deploy web: %v", err)
	}
	if err := ctrl.SetEnv(ctx, web.ID, "KEY", "two", true); err != nil {
		t.Fatalf("set env two: %v", err)
	}
	if err := ctrl.Scale(ctx, web.ID, 3); err != nil {
		t.Fatalf("scale: %v", err)
	}
	atts, err := ctrl.ListAttachments(ctx, web.ID)
	if err != nil || len(atts) != 1 {
		t.Fatalf("attachments = %+v err=%v", atts, err)
	}
	if err := ctrl.Detach(ctx, web.ID, atts[0].ID); err != nil {
		t.Fatalf("detach: %v", err)
	}
	custom := &store.Domain{
		ID:        store.DomainID(NewID("dom")),
		ServiceID: web.ID,
		Hostname:  "custom.example.test",
		Managed:   false,
	}
	if err := ctrl.Store().CreateDomain(ctx, custom); err != nil {
		t.Fatalf("create custom domain: %v", err)
	}
	domainsBefore, err := ctrl.Store().ListDomains(ctx, web.ID)
	if err != nil {
		t.Fatalf("list domains before: %v", err)
	}
	firstBefore, err := ctrl.Store().GetRelease(ctx, first.ID)
	if err != nil {
		t.Fatalf("get first before: %v", err)
	}
	if err := ctrl.Rollback(ctx, web.ID, first.ID); err != nil {
		t.Fatalf("rollback: %v", err)
	}
	rels := releasesForService(t, ctrl, web.ID)
	if len(rels) == 0 || rels[0].RollbackOf != first.ID || rels[0].Status != store.ReleaseActive {
		t.Fatalf("rollback release = %+v", rels[0])
	}
	rollbackRelease := rels[0]
	if rollbackRelease.Replicas != 1 || rollbackRelease.Image != first.Image {
		t.Fatalf("rollback snapshot = %+v", rollbackRelease)
	}
	gotSvc, err := ctrl.Store().GetService(ctx, web.ID)
	if err != nil {
		t.Fatalf("get service: %v", err)
	}
	if gotSvc.ActiveReleaseID != rollbackRelease.ID || gotSvc.DesiredReleaseID != rollbackRelease.ID || gotSvc.Replicas != 1 {
		t.Fatalf("service after rollback = %+v", gotSvc)
	}
	env, err := ctrl.envMap(ctx, web.ID)
	if err != nil || env["KEY"] != "one" {
		t.Fatalf("env after rollback = %v err=%v", env, err)
	}
	restoredAtts, err := ctrl.ListAttachments(ctx, web.ID)
	if err != nil || len(restoredAtts) != 1 || restoredAtts[0].ProviderID != provider.ID || restoredAtts[0].EnvKey != "REDIS_URL" {
		t.Fatalf("attachments after rollback = %+v err=%v", restoredAtts, err)
	}
	domainsAfter, err := ctrl.Store().ListDomains(ctx, web.ID)
	if err != nil {
		t.Fatalf("list domains after: %v", err)
	}
	if len(domainsAfter) != len(domainsBefore) {
		t.Fatalf("domains changed: before=%+v after=%+v", domainsBefore, domainsAfter)
	}
	for i := range domainsBefore {
		if domainsBefore[i].Hostname != domainsAfter[i].Hostname {
			t.Fatalf("domains changed: before=%+v after=%+v", domainsBefore, domainsAfter)
		}
	}
	if be.reconcileIntent.Env["KEY"] != "one" || !strings.Contains(be.reconcileIntent.Env["REDIS_URL"], provider.Slug) {
		t.Fatalf("rollback runtime env = %v", be.reconcileIntent.Env)
	}
	firstAfter, err := ctrl.Store().GetRelease(ctx, first.ID)
	if err != nil {
		t.Fatalf("get first after: %v", err)
	}
	if firstAfter.Status != store.ReleaseInactive || firstAfter.EnvSnapshot != firstBefore.EnvSnapshot || firstAfter.RollbackOf != "" {
		t.Fatalf("historical release rewritten: before=%+v after=%+v", firstBefore, firstAfter)
	}
	ops := operationsForService(t, ctrl, web.ID)
	if ops[0].Kind != lifecycle.OperationRollback || ops[0].RollbackOf != first.ID || ops[0].TargetReleaseID != rollbackRelease.ID || ops[0].Status != lifecycle.OperationSucceeded {
		t.Fatalf("rollback operation = %+v", ops[0])
	}
}

func TestDeleteEnvAfterLiveCreatesSnapshotOperation(t *testing.T) {
	ctx := context.Background()
	ctrl, _ := newTestController(t)
	sv := newTestService(t, ctrl)
	if err := ctrl.SetEnv(ctx, sv.ID, "A", "draft", false); err != nil {
		t.Fatalf("draft env: %v", err)
	}
	first, err := ctrl.Deploy(ctx, sv.ID)
	if err != nil {
		t.Fatalf("deploy: %v", err)
	}
	if rels := releasesForService(t, ctrl, sv.ID); len(rels) != 1 {
		t.Fatalf("pre-live env edit created release: %+v", rels)
	}
	if err := ctrl.DeleteEnv(ctx, sv.ID, "A", false); err != nil {
		t.Fatalf("delete env: %v", err)
	}
	rels := releasesForService(t, ctrl, sv.ID)
	if len(rels) != 2 || rels[0].ID == first.ID || rels[0].Status != store.ReleaseActive {
		t.Fatalf("delete env releases = %+v", rels)
	}
	env, err := ctrl.envFromSnapshot(rels[0].EnvSnapshot)
	if err != nil {
		t.Fatalf("open env snapshot: %v", err)
	}
	if _, ok := env["A"]; ok {
		t.Fatalf("deleted key remains in snapshot: %v", env)
	}
	ops := operationsForService(t, ctrl, sv.ID)
	if ops[0].Kind != lifecycle.OperationRestart || ops[0].Status != lifecycle.OperationSucceeded {
		t.Fatalf("delete env operation = %+v", ops[0])
	}
	if !errors.Is(ctrl.Attach(ctx, sv.ID, sv.ID, "SELF"), ErrValidation) {
		t.Fatalf("self attach should fail validation")
	}
}
