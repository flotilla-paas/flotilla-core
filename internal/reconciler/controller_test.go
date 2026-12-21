package reconciler

import (
	"context"
	"errors"
	"io"
	"path/filepath"
	"testing"
	"time"

	"github.com/flotilla-paas/flotilla-core/internal/backend"
	"github.com/flotilla-paas/flotilla-core/internal/crypto"
	"github.com/flotilla-paas/flotilla-core/internal/store"
)

type fakeBackend struct {
	reconcileCalls  int
	scaleCalls      int
	destroyCalls    int
	removedNetworks []string
	scaleIntent     backend.Intent
	reconcileIntent backend.Intent
	failReconcile   bool
	failScale       bool
	destroyErr      error
	onReconcile     func()
	onScale         func()
	onDestroy       func()
	metricsStats    backend.ResourceStats
	metricsCalls    int
	archiveData     []byte
	restoredData    []byte
	archiveCalls    int
	restoreCalls    int
	deleteVolumes   []string
	failArchive     error
	failRestore     error
	onDeleteVolume  func()
	deleteVolumeErr error
}

func (f *fakeBackend) Reconcile(_ context.Context, intent backend.Intent) (backend.ServiceState, error) {
	f.reconcileCalls++
	f.reconcileIntent = intent
	if f.onReconcile != nil {
		f.onReconcile()
	}
	if f.failReconcile {
		return backend.ServiceState{}, errors.New("reconcile failed")
	}
	return backend.ServiceState{
		ServiceID: intent.ServiceID,
		ReleaseID: intent.ReleaseID,
		Healthy:   true,
	}, nil
}

func (f *fakeBackend) Scale(_ context.Context, intent backend.Intent) error {
	f.scaleCalls++
	f.scaleIntent = intent
	if f.onScale != nil {
		f.onScale()
	}
	if f.failScale {
		return errors.New("scale failed")
	}
	return nil
}

func (f *fakeBackend) Logs(context.Context, store.ServiceID, bool) (io.ReadCloser, error) {
	return nil, nil
}

func (f *fakeBackend) Metrics(_ context.Context, sid store.ServiceID) (backend.ResourceStats, error) {
	f.metricsCalls++
	st := f.metricsStats
	if st.ServiceID == "" {
		st.ServiceID = sid
	}
	return st, nil
}

func (f *fakeBackend) Rollback(context.Context, store.ServiceID, store.ReleaseID) error { return nil }

func (f *fakeBackend) Destroy(_ context.Context, _ store.ServiceID) error {
	f.destroyCalls++
	if f.onDestroy != nil {
		f.onDestroy()
	}
	return f.destroyErr
}

func (f *fakeBackend) ArchiveVolume(_ context.Context, _ backend.VolumeSpec, dst io.Writer) error {
	f.archiveCalls++
	if f.failArchive != nil {
		return f.failArchive
	}
	_, err := dst.Write(f.archiveData)
	return err
}

func (f *fakeBackend) RestoreVolume(_ context.Context, _ backend.VolumeSpec, src io.Reader) error {
	f.restoreCalls++
	if f.failRestore != nil {
		return f.failRestore
	}
	data, err := io.ReadAll(src)
	if err != nil {
		return err
	}
	f.restoredData = data
	return nil
}

func (f *fakeBackend) DeleteVolume(_ context.Context, spec backend.VolumeSpec) error {
	f.deleteVolumes = append(f.deleteVolumes, spec.Name)
	if f.onDeleteVolume != nil {
		f.onDeleteVolume()
	}
	return f.deleteVolumeErr
}

func (f *fakeBackend) RemoveNetwork(_ context.Context, name string) error {
	f.removedNetworks = append(f.removedNetworks, name)
	return nil
}

func newTestController(t *testing.T) (*Controller, *fakeBackend) {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "flotilla.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Errorf("close store: %v", err)
		}
	})
	sealer, err := crypto.LoadOrCreateSealer(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatalf("load sealer: %v", err)
	}
	be := &fakeBackend{}
	ctrl := NewController(st, be, nil, sealer, nil, nil, func(string, ...any) {})
	return ctrl, be
}

func newTestService(t *testing.T, ctrl *Controller) *store.Service {
	t.Helper()
	ctx := context.Background()
	p, err := ctrl.CreateProject(ctx, "Demo")
	if err != nil {
		t.Fatalf("create project: %v", err)
	}
	envs, err := ctrl.Store().ListEnvironments(ctx, p.ID)
	if err != nil {
		t.Fatalf("list environments: %v", err)
	}
	sv, err := ctrl.CreateService(ctx, CreateServiceInput{
		ProjectID:     p.ID,
		EnvironmentID: envs[0].ID,
		Name:          "Web",
		Type:          store.TypeWeb,
		Source:        store.SourceImage,
		Image:         "busybox:latest",
	})
	if err != nil {
		t.Fatalf("create service: %v", err)
	}
	return sv
}

func TestFailedFirstDeployClearsDesiredRelease(t *testing.T) {
	ctx := context.Background()
	ctrl, be := newTestController(t)
	sv := newTestService(t, ctrl)
	be.failReconcile = true

	rel, err := ctrl.Deploy(ctx, sv.ID)
	if err == nil {
		t.Fatal("expected deploy error")
	}

	gotSvc, err := ctrl.Store().GetService(ctx, sv.ID)
	if err != nil {
		t.Fatalf("get service: %v", err)
	}
	if gotSvc.ActiveReleaseID != "" {
		t.Fatalf("active release = %q, want empty", gotSvc.ActiveReleaseID)
	}
	if gotSvc.DesiredReleaseID != "" {
		t.Fatalf("desired release = %q, want empty", gotSvc.DesiredReleaseID)
	}

	gotRel, err := ctrl.Store().GetRelease(ctx, rel.ID)
	if err != nil {
		t.Fatalf("get release: %v", err)
	}
	if gotRel.Status != store.ReleaseFailed {
		t.Fatalf("release status = %q, want %q", gotRel.Status, store.ReleaseFailed)
	}
}

func TestFailedDeployClearsDesiredWhenRequestCanceled(t *testing.T) {
	ctrl, be := newTestController(t)
	sv := newTestService(t, ctrl)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	be.failReconcile = true
	be.onReconcile = cancel

	rel, err := ctrl.Deploy(ctx, sv.ID)
	if err == nil {
		t.Fatal("expected deploy error")
	}

	gotSvc, err := ctrl.Store().GetService(context.Background(), sv.ID)
	if err != nil {
		t.Fatalf("get service: %v", err)
	}
	if gotSvc.ActiveReleaseID != "" {
		t.Fatalf("active release = %q, want empty", gotSvc.ActiveReleaseID)
	}
	if gotSvc.DesiredReleaseID != "" {
		t.Fatalf("desired release = %q, want empty", gotSvc.DesiredReleaseID)
	}

	gotRel, err := ctrl.Store().GetRelease(context.Background(), rel.ID)
	if err != nil {
		t.Fatalf("get release: %v", err)
	}
	if gotRel.Status != store.ReleaseFailed {
		t.Fatalf("release status = %q, want %q", gotRel.Status, store.ReleaseFailed)
	}
}

func TestReconcileLoopSkipsFailedRelease(t *testing.T) {
	ctx := context.Background()
	ctrl, be := newTestController(t)
	sv := newTestService(t, ctrl)
	be.failReconcile = true

	rel, err := ctrl.Deploy(ctx, sv.ID)
	if err == nil {
		t.Fatal("expected deploy error")
	}

	gotSvc, err := ctrl.Store().GetService(ctx, sv.ID)
	if err != nil {
		t.Fatalf("get service: %v", err)
	}
	gotSvc.DesiredReleaseID = rel.ID
	if err := ctrl.Store().UpdateService(ctx, gotSvc); err != nil {
		t.Fatalf("update service: %v", err)
	}

	calls := be.reconcileCalls
	NewLoop(ctrl, time.Hour).tick(ctx)
	if be.reconcileCalls != calls {
		t.Fatalf("reconcile calls = %d, want %d", be.reconcileCalls, calls)
	}

	gotSvc, err = ctrl.Store().GetService(ctx, sv.ID)
	if err != nil {
		t.Fatalf("get service after tick: %v", err)
	}
	if gotSvc.DesiredReleaseID != "" {
		t.Fatalf("desired release after tick = %q, want empty", gotSvc.DesiredReleaseID)
	}
}

func TestFailedDeployDoesNotOverwriteNewerDesiredRelease(t *testing.T) {
	ctx := context.Background()
	ctrl, be := newTestController(t)
	sv := newTestService(t, ctrl)

	newer := &store.Release{
		ID:        store.ReleaseID(NewID("rel")),
		ServiceID: sv.ID,
		Source:    store.SourceImage,
		Image:     "busybox:latest",
		Status:    store.ReleaseBuilt,
		CreatedAt: time.Now().UTC(),
	}
	if err := ctrl.Store().CreateRelease(ctx, newer); err != nil {
		t.Fatalf("create newer release: %v", err)
	}

	be.failReconcile = true
	be.onReconcile = func() {
		be.onReconcile = nil
		cur, err := ctrl.Store().GetService(ctx, sv.ID)
		if err != nil {
			t.Fatalf("get service during reconcile: %v", err)
		}
		cur.DesiredReleaseID = newer.ID
		if err := ctrl.Store().UpdateService(ctx, cur); err != nil {
			t.Fatalf("update service during reconcile: %v", err)
		}
	}

	failed, err := ctrl.Deploy(ctx, sv.ID)
	if err == nil {
		t.Fatal("expected deploy error")
	}

	gotSvc, err := ctrl.Store().GetService(ctx, sv.ID)
	if err != nil {
		t.Fatalf("get service: %v", err)
	}
	if gotSvc.DesiredReleaseID != newer.ID {
		t.Fatalf("desired release = %q, want %q", gotSvc.DesiredReleaseID, newer.ID)
	}
	if gotSvc.ActiveReleaseID != "" {
		t.Fatalf("active release = %q, want empty", gotSvc.ActiveReleaseID)
	}

	gotFailed, err := ctrl.Store().GetRelease(ctx, failed.ID)
	if err != nil {
		t.Fatalf("get failed release: %v", err)
	}
	if gotFailed.Status != store.ReleaseFailed {
		t.Fatalf("failed release status = %q, want %q", gotFailed.Status, store.ReleaseFailed)
	}
}

func TestFailedDeployKeepsOlderActiveRelease(t *testing.T) {
	ctx := context.Background()
	ctrl, be := newTestController(t)
	sv := newTestService(t, ctrl)

	first, err := ctrl.Deploy(ctx, sv.ID)
	if err != nil {
		t.Fatalf("first deploy: %v", err)
	}
	be.failReconcile = true

	second, err := ctrl.Deploy(ctx, sv.ID)
	if err == nil {
		t.Fatal("expected second deploy error")
	}

	gotSvc, err := ctrl.Store().GetService(ctx, sv.ID)
	if err != nil {
		t.Fatalf("get service: %v", err)
	}
	if gotSvc.ActiveReleaseID != first.ID {
		t.Fatalf("active release = %q, want %q", gotSvc.ActiveReleaseID, first.ID)
	}
	if gotSvc.DesiredReleaseID != first.ID {
		t.Fatalf("desired release = %q, want %q", gotSvc.DesiredReleaseID, first.ID)
	}

	gotFirst, err := ctrl.Store().GetRelease(ctx, first.ID)
	if err != nil {
		t.Fatalf("get first release: %v", err)
	}
	if gotFirst.Status != store.ReleaseActive {
		t.Fatalf("first release status = %q, want %q", gotFirst.Status, store.ReleaseActive)
	}

	gotSecond, err := ctrl.Store().GetRelease(ctx, second.ID)
	if err != nil {
		t.Fatalf("get second release: %v", err)
	}
	if gotSecond.Status != store.ReleaseFailed {
		t.Fatalf("second release status = %q, want %q", gotSecond.Status, store.ReleaseFailed)
	}
}

func TestDeployAfterFailedFirstDeploySucceeds(t *testing.T) {
	ctx := context.Background()
	ctrl, be := newTestController(t)
	sv := newTestService(t, ctrl)
	be.failReconcile = true

	failed, err := ctrl.Deploy(ctx, sv.ID)
	if err == nil {
		t.Fatal("expected deploy error")
	}

	be.failReconcile = false
	rel, err := ctrl.Deploy(ctx, sv.ID)
	if err != nil {
		t.Fatalf("second deploy: %v", err)
	}

	gotSvc, err := ctrl.Store().GetService(ctx, sv.ID)
	if err != nil {
		t.Fatalf("get service: %v", err)
	}
	if gotSvc.ActiveReleaseID != rel.ID {
		t.Fatalf("active release = %q, want %q", gotSvc.ActiveReleaseID, rel.ID)
	}
	if gotSvc.DesiredReleaseID != rel.ID {
		t.Fatalf("desired release = %q, want %q", gotSvc.DesiredReleaseID, rel.ID)
	}

	gotRel, err := ctrl.Store().GetRelease(ctx, rel.ID)
	if err != nil {
		t.Fatalf("get release: %v", err)
	}
	if gotRel.Status != store.ReleaseActive {
		t.Fatalf("release status = %q, want %q", gotRel.Status, store.ReleaseActive)
	}

	gotFailed, err := ctrl.Store().GetRelease(ctx, failed.ID)
	if err != nil {
		t.Fatalf("get failed release: %v", err)
	}
	if gotFailed.Status != store.ReleaseFailed {
		t.Fatalf("failed release status = %q, want %q", gotFailed.Status, store.ReleaseFailed)
	}
}

func TestFailedDeployDoesNotClearConcurrentlyPromotedRelease(t *testing.T) {
	ctx := context.Background()
	ctrl, be := newTestController(t)
	sv := newTestService(t, ctrl)
	be.failReconcile = true
	be.onReconcile = func() {
		be.onReconcile = nil
		cur, err := ctrl.Store().GetService(ctx, sv.ID)
		if err != nil {
			t.Errorf("get service during reconcile: %v", err)
			return
		}
		rel, err := ctrl.Store().GetRelease(ctx, cur.DesiredReleaseID)
		if err != nil {
			t.Errorf("get release during reconcile: %v", err)
			return
		}
		rel.Status = store.ReleaseActive
		if err := ctrl.Store().UpdateRelease(ctx, rel); err != nil {
			t.Errorf("mark release active: %v", err)
			return
		}
		cur.ActiveReleaseID = rel.ID
		cur.DesiredReleaseID = rel.ID
		if err := ctrl.Store().UpdateService(ctx, cur); err != nil {
			t.Errorf("update service during reconcile: %v", err)
		}
	}

	failed, err := ctrl.Deploy(ctx, sv.ID)
	if err == nil {
		t.Fatal("expected deploy error")
	}

	gotSvc, err := ctrl.Store().GetService(ctx, sv.ID)
	if err != nil {
		t.Fatalf("get service: %v", err)
	}
	if gotSvc.ActiveReleaseID != failed.ID {
		t.Fatalf("active release = %q, want %q", gotSvc.ActiveReleaseID, failed.ID)
	}
	if gotSvc.DesiredReleaseID != failed.ID {
		t.Fatalf("desired release = %q, want %q", gotSvc.DesiredReleaseID, failed.ID)
	}

	gotRel, err := ctrl.Store().GetRelease(ctx, failed.ID)
	if err != nil {
		t.Fatalf("get release: %v", err)
	}
	if gotRel.Status != store.ReleaseActive {
		t.Fatalf("release status = %q, want %q", gotRel.Status, store.ReleaseActive)
	}
}

func TestFailedDeployDoesNotRestoreFailedActiveReleaseAsDesired(t *testing.T) {
	ctx := context.Background()
	ctrl, be := newTestController(t)
	sv := newTestService(t, ctrl)

	first, err := ctrl.Deploy(ctx, sv.ID)
	if err != nil {
		t.Fatalf("first deploy: %v", err)
	}
	first.Status = store.ReleaseFailed
	if err := ctrl.Store().UpdateRelease(ctx, first); err != nil {
		t.Fatalf("mark first release failed: %v", err)
	}

	be.failReconcile = true
	second, err := ctrl.Deploy(ctx, sv.ID)
	if err == nil {
		t.Fatal("expected second deploy error")
	}

	gotSvc, err := ctrl.Store().GetService(ctx, sv.ID)
	if err != nil {
		t.Fatalf("get service: %v", err)
	}
	if gotSvc.DesiredReleaseID != "" {
		t.Fatalf("desired release = %q, want empty", gotSvc.DesiredReleaseID)
	}
	if gotSvc.ActiveReleaseID != first.ID {
		t.Fatalf("active release = %q, want %q", gotSvc.ActiveReleaseID, first.ID)
	}

	gotSecond, err := ctrl.Store().GetRelease(ctx, second.ID)
	if err != nil {
		t.Fatalf("get second release: %v", err)
	}
	if gotSecond.Status != store.ReleaseFailed {
		t.Fatalf("second release status = %q, want %q", gotSecond.Status, store.ReleaseFailed)
	}
}

func TestRollbackFailureLeavesConfigAndReleaseUntouched(t *testing.T) {
	ctx := context.Background()
	ctrl, be := newTestController(t)
	sv := newTestService(t, ctrl)
	if err := ctrl.SetEnv(ctx, sv.ID, "KEY", "one", true); err != nil {
		t.Fatalf("set env one: %v", err)
	}
	first, err := ctrl.Deploy(ctx, sv.ID)
	if err != nil {
		t.Fatalf("first deploy: %v", err)
	}
	if err := ctrl.SetEnv(ctx, sv.ID, "KEY", "two", true); err != nil {
		t.Fatalf("set env two: %v", err)
	}
	second, err := ctrl.Deploy(ctx, sv.ID)
	if err != nil {
		t.Fatalf("second deploy: %v", err)
	}
	be.failReconcile = true
	if err := ctrl.Rollback(ctx, sv.ID, first.ID); err == nil {
		t.Fatal("expected rollback error")
	}
	gotSvc, err := ctrl.Store().GetService(ctx, sv.ID)
	if err != nil {
		t.Fatalf("get service: %v", err)
	}
	if gotSvc.ActiveReleaseID != second.ID || gotSvc.DesiredReleaseID != second.ID {
		t.Fatalf("service pointers = active %q desired %q, want %q", gotSvc.ActiveReleaseID, gotSvc.DesiredReleaseID, second.ID)
	}
	env, err := ctrl.envMap(ctx, sv.ID)
	if err != nil {
		t.Fatalf("envMap: %v", err)
	}
	if env["KEY"] != "two" {
		t.Fatalf("KEY = %q, want two", env["KEY"])
	}
	gotFirst, err := ctrl.Store().GetRelease(ctx, first.ID)
	if err != nil {
		t.Fatalf("get first release: %v", err)
	}
	gotSecond, err := ctrl.Store().GetRelease(ctx, second.ID)
	if err != nil {
		t.Fatalf("get second release: %v", err)
	}
	if gotFirst.Status != store.ReleaseInactive {
		t.Fatalf("first status = %q, want inactive", gotFirst.Status)
	}
	if gotSecond.Status != store.ReleaseActive {
		t.Fatalf("second status = %q, want active", gotSecond.Status)
	}
}

func TestRollbackSuccessRestoresEnvAndActivatesTarget(t *testing.T) {
	ctx := context.Background()
	ctrl, _ := newTestController(t)
	sv := newTestService(t, ctrl)
	if err := ctrl.SetEnv(ctx, sv.ID, "KEY", "one", false); err != nil {
		t.Fatalf("set env one: %v", err)
	}
	first, err := ctrl.Deploy(ctx, sv.ID)
	if err != nil {
		t.Fatalf("first deploy: %v", err)
	}
	if err := ctrl.SetEnv(ctx, sv.ID, "KEY", "two", false); err != nil {
		t.Fatalf("set env two: %v", err)
	}
	second, err := ctrl.Deploy(ctx, sv.ID)
	if err != nil {
		t.Fatalf("second deploy: %v", err)
	}
	if err := ctrl.Rollback(ctx, sv.ID, first.ID); err != nil {
		t.Fatalf("rollback: %v", err)
	}
	rels, err := ctrl.Store().ListReleases(ctx, sv.ID)
	if err != nil {
		t.Fatalf("list releases: %v", err)
	}
	rollbackRelease := rels[0]
	if rollbackRelease.RollbackOf != first.ID {
		t.Fatalf("rollback_of = %q, want %q", rollbackRelease.RollbackOf, first.ID)
	}
	gotSvc, err := ctrl.Store().GetService(ctx, sv.ID)
	if err != nil {
		t.Fatalf("get service: %v", err)
	}
	if gotSvc.ActiveReleaseID != rollbackRelease.ID || gotSvc.DesiredReleaseID != rollbackRelease.ID {
		t.Fatalf("service pointers = active %q desired %q, want %q", gotSvc.ActiveReleaseID, gotSvc.DesiredReleaseID, rollbackRelease.ID)
	}
	env, err := ctrl.envMap(ctx, sv.ID)
	if err != nil {
		t.Fatalf("envMap: %v", err)
	}
	if env["KEY"] != "one" {
		t.Fatalf("KEY = %q, want one", env["KEY"])
	}
	gotFirst, err := ctrl.Store().GetRelease(ctx, first.ID)
	if err != nil {
		t.Fatalf("get first: %v", err)
	}
	gotSecond, err := ctrl.Store().GetRelease(ctx, second.ID)
	if err != nil {
		t.Fatalf("get second: %v", err)
	}
	if gotFirst.Status != store.ReleaseInactive {
		t.Fatalf("first status = %q, want inactive", gotFirst.Status)
	}
	if gotSecond.Status != store.ReleaseInactive {
		t.Fatalf("second status = %q, want inactive", gotSecond.Status)
	}
	if rollbackRelease.Status != store.ReleaseActive {
		t.Fatalf("rollback status = %q, want active", rollbackRelease.Status)
	}
}

func TestRollbackRejectsInvalidTargets(t *testing.T) {
	ctx := context.Background()
	ctrl, _ := newTestController(t)
	sv := newTestService(t, ctrl)
	rel, err := ctrl.Deploy(ctx, sv.ID)
	if err != nil {
		t.Fatalf("deploy: %v", err)
	}
	cases := []struct {
		name   string
		status store.ReleaseStatus
		snap   string
	}{
		{name: "failed", status: store.ReleaseFailed, snap: rel.EnvSnapshot},
		{name: "pending", status: store.ReleasePending, snap: rel.EnvSnapshot},
		{name: "building", status: store.ReleaseBuilding, snap: rel.EnvSnapshot},
		{name: "missing-snapshot", status: store.ReleaseBuilt, snap: ""},
	}
	for _, tc := range cases {
		target := &store.Release{
			ID:          store.ReleaseID(NewID("rel")),
			ServiceID:   sv.ID,
			Image:       "busybox:latest",
			Source:      store.SourceImage,
			Status:      tc.status,
			EnvSnapshot: tc.snap,
			CreatedAt:   time.Now().UTC(),
		}
		if err := ctrl.Store().CreateRelease(ctx, target); err != nil {
			t.Fatalf("create %s release: %v", tc.name, err)
		}
		if err := ctrl.Rollback(ctx, sv.ID, target.ID); !errors.Is(err, ErrValidation) {
			t.Fatalf("%s rollback error = %v, want validation", tc.name, err)
		}
	}
	gotSvc, err := ctrl.Store().GetService(ctx, sv.ID)
	if err != nil {
		t.Fatalf("get service: %v", err)
	}
	if gotSvc.ActiveReleaseID != rel.ID || gotSvc.DesiredReleaseID != rel.ID {
		t.Fatalf("service changed after rejected rollbacks")
	}
}

func TestDeleteEnvironmentDestroysServicesAndNetwork(t *testing.T) {
	ctx := context.Background()
	ctrl, be := newTestController(t)
	p, err := ctrl.CreateProject(ctx, "Demo")
	if err != nil {
		t.Fatalf("create project: %v", err)
	}
	env, err := ctrl.CreateEnvironment(ctx, p.ID, "Staging")
	if err != nil {
		t.Fatalf("create environment: %v", err)
	}
	sv, err := ctrl.CreateService(ctx, CreateServiceInput{
		ProjectID:     p.ID,
		EnvironmentID: env.ID,
		Name:          "Web",
		Type:          store.TypeWeb,
		Source:        store.SourceImage,
		Image:         "busybox:latest",
	})
	if err != nil {
		t.Fatalf("create service: %v", err)
	}
	if err := ctrl.DeleteEnvironment(ctx, env.ID); err != nil {
		t.Fatalf("delete environment: %v", err)
	}
	assertDestroyedServiceAndNetwork(t, ctrl, be, sv.ID, env.Network)
	if _, err := ctrl.Store().GetEnvironment(ctx, env.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("environment after delete = %v, want not found", err)
	}
}

func TestDeleteProjectDestroysServicesAndNetwork(t *testing.T) {
	ctx := context.Background()
	ctrl, be := newTestController(t)
	sv := newTestService(t, ctrl)
	p, err := ctrl.Store().GetProject(ctx, sv.ProjectID)
	if err != nil {
		t.Fatalf("get project: %v", err)
	}
	envs, err := ctrl.Store().ListEnvironments(ctx, p.ID)
	if err != nil {
		t.Fatalf("list environments: %v", err)
	}
	if err := ctrl.DeleteProject(ctx, p.ID); err != nil {
		t.Fatalf("delete project: %v", err)
	}
	assertDestroyedServiceAndNetwork(t, ctrl, be, sv.ID, envs[0].Network)
	if _, err := ctrl.Store().GetProject(ctx, p.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("project after delete = %v, want not found", err)
	}
}

func assertDestroyedServiceAndNetwork(t *testing.T, ctrl *Controller, be *fakeBackend, svID store.ServiceID, network string) {
	t.Helper()
	if be.destroyCalls != 1 {
		t.Fatalf("destroy calls = %d, want 1", be.destroyCalls)
	}
	if len(be.removedNetworks) != 1 || be.removedNetworks[0] != network {
		t.Fatalf("removed networks = %v, want %q", be.removedNetworks, network)
	}
	if _, err := ctrl.Store().GetService(context.Background(), svID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("service after delete = %v, want not found", err)
	}
}

func TestDestroyRetainsServiceWhenBackendFails(t *testing.T) {
	ctx := context.Background()
	ctrl, be := newTestController(t)
	sv := newTestService(t, ctrl)
	be.destroyErr = errors.New("backend down")
	if err := ctrl.Destroy(ctx, sv.ID); err == nil {
		t.Fatal("expected destroy error")
	}
	if be.destroyCalls != 1 {
		t.Fatalf("destroy calls = %d, want 1", be.destroyCalls)
	}
	if _, err := ctrl.Store().GetService(ctx, sv.ID); err != nil {
		t.Fatalf("service should remain after failed destroy: %v", err)
	}
	be.destroyErr = nil
	if err := ctrl.Destroy(ctx, sv.ID); err != nil {
		t.Fatalf("second destroy: %v", err)
	}
	if _, err := ctrl.Store().GetService(ctx, sv.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("service should be deleted after destroy, err = %v", err)
	}
}

func TestRecoverInterruptedReleasesMarksFailedAndClearsDesired(t *testing.T) {
	ctx := context.Background()
	ctrl, _ := newTestController(t)
	sv := newTestService(t, ctrl)
	rel := &store.Release{
		ID:        store.ReleaseID(NewID("rel")),
		ServiceID: sv.ID,
		Image:     "busybox:latest",
		Source:    store.SourceImage,
		Status:    store.ReleaseBuilding,
		CreatedAt: time.Now().UTC(),
	}
	if err := ctrl.Store().CreateRelease(ctx, rel); err != nil {
		t.Fatalf("create release: %v", err)
	}
	sv.DesiredReleaseID = rel.ID
	if err := ctrl.Store().UpdateService(ctx, sv); err != nil {
		t.Fatalf("update service: %v", err)
	}
	if err := ctrl.RecoverInterrupted(ctx); err != nil {
		t.Fatalf("recover: %v", err)
	}
	gotRel, err := ctrl.Store().GetRelease(ctx, rel.ID)
	if err != nil {
		t.Fatalf("get release: %v", err)
	}
	if gotRel.Status != store.ReleaseFailed {
		t.Fatalf("release status = %q, want failed", gotRel.Status)
	}
	gotSvc, err := ctrl.Store().GetService(ctx, sv.ID)
	if err != nil {
		t.Fatalf("get service: %v", err)
	}
	if gotSvc.DesiredReleaseID != "" {
		t.Fatalf("desired = %q, want empty", gotSvc.DesiredReleaseID)
	}
}

func TestScaleRejectsZeroAndUsesDesiredIntent(t *testing.T) {
	ctx := context.Background()
	ctrl, be := newTestController(t)
	sv := newTestService(t, ctrl)
	if _, err := ctrl.Deploy(ctx, sv.ID); err != nil {
		t.Fatalf("deploy: %v", err)
	}
	if err := ctrl.Scale(ctx, sv.ID, 0); !errors.Is(err, ErrValidation) {
		t.Fatalf("scale zero error = %v, want validation", err)
	}
	if err := ctrl.Scale(ctx, sv.ID, 3); err != nil {
		t.Fatalf("scale three: %v", err)
	}
	if be.scaleCalls != 1 {
		t.Fatalf("scale calls = %d, want 1", be.scaleCalls)
	}
	if be.scaleIntent.Replicas != 3 {
		t.Fatalf("scale intent replicas = %d, want 3", be.scaleIntent.Replicas)
	}
	gotSvc, err := ctrl.Store().GetService(ctx, sv.ID)
	if err != nil {
		t.Fatalf("get service: %v", err)
	}
	if gotSvc.Replicas != 3 {
		t.Fatalf("replicas = %d, want 3", gotSvc.Replicas)
	}
	rels, err := ctrl.Store().ListReleases(ctx, sv.ID)
	if err != nil || len(rels) != 2 {
		t.Fatalf("scale releases = %+v err=%v", rels, err)
	}
	if be.scaleIntent.ReleaseID != rels[0].ID || be.scaleIntent.Replicas != 3 || rels[0].Replicas != 3 {
		t.Fatalf("scale intent = release %q replicas %d target=%+v want %q 3", be.scaleIntent.ReleaseID, be.scaleIntent.Replicas, rels[0], rels[0].ID)
	}
	be.failScale = true
	if err := ctrl.Scale(ctx, sv.ID, 4); err == nil {
		t.Fatal("expected scale failure")
	}
	gotSvc, err = ctrl.Store().GetService(ctx, sv.ID)
	if err != nil {
		t.Fatalf("get service: %v", err)
	}
	if gotSvc.Replicas != 3 {
		t.Fatalf("replicas after failed scale = %d, want 3", gotSvc.Replicas)
	}
}

func TestLoopProcessesDatabaseServices(t *testing.T) {
	ctx := context.Background()
	ctrl, be := newTestController(t)
	p, err := ctrl.CreateProject(ctx, "Data")
	if err != nil {
		t.Fatalf("create project: %v", err)
	}
	envs, err := ctrl.Store().ListEnvironments(ctx, p.ID)
	if err != nil {
		t.Fatalf("list environments: %v", err)
	}
	sv, err := ctrl.CreateService(ctx, CreateServiceInput{
		ProjectID:     p.ID,
		EnvironmentID: envs[0].ID,
		Name:          "Cache",
		Type:          store.TypeDatabase,
		Source:        store.SourceImage,
		Image:         "redis:7-alpine",
		Engine:        "redis",
	})
	if err != nil {
		t.Fatalf("create service: %v", err)
	}
	if _, err := ctrl.Deploy(ctx, sv.ID); err != nil {
		t.Fatalf("deploy: %v", err)
	}
	calls := be.reconcileCalls
	NewLoop(ctrl, time.Hour).tick(ctx)
	if be.reconcileCalls <= calls {
		t.Fatalf("database service was not reconciled by loop")
	}
	domains, err := ctrl.Store().ListDomains(ctx, sv.ID)
	if err != nil {
		t.Fatalf("list domains: %v", err)
	}
	if len(domains) != 1 {
		t.Fatalf("database service got %d domains, want 1", len(domains))
	}
	if domains[0].Hostname != "cache.production.data.flotilla.local" || !domains[0].Managed || domains[0].Status != store.DomainActive {
		t.Fatalf("database service managed domain = %+v", domains[0])
	}
}

func TestEnvironmentScopedDeployUsesIsolatedNetwork(t *testing.T) {
	ctx := context.Background()
	ctrl, be := newTestController(t)
	p, err := ctrl.CreateProject(ctx, "Env Demo")
	if err != nil {
		t.Fatalf("create project: %v", err)
	}
	envs, err := ctrl.Store().ListEnvironments(ctx, p.ID)
	if err != nil {
		t.Fatalf("list environments: %v", err)
	}
	prod := envs[0]
	staging, err := ctrl.CreateEnvironment(ctx, p.ID, "Staging")
	if err != nil {
		t.Fatalf("create staging: %v", err)
	}
	if prod.Network == staging.Network {
		t.Fatalf("environments share network %q", prod.Network)
	}
	prodSvc, err := ctrl.CreateService(ctx, CreateServiceInput{
		ProjectID:     p.ID,
		EnvironmentID: prod.ID,
		Name:          "Web",
		Type:          store.TypeWeb,
		Source:        store.SourceImage,
		Image:         "busybox:latest",
	})
	if err != nil {
		t.Fatalf("create production service: %v", err)
	}
	stagingSvc, err := ctrl.CreateService(ctx, CreateServiceInput{
		ProjectID:     p.ID,
		EnvironmentID: staging.ID,
		Name:          "Web",
		Type:          store.TypeWeb,
		Source:        store.SourceImage,
		Image:         "busybox:latest",
	})
	if err != nil {
		t.Fatalf("create staging service: %v", err)
	}
	if prodSvc.Slug != stagingSvc.Slug {
		t.Fatalf("service slugs = %q/%q, want same slug in different environments", prodSvc.Slug, stagingSvc.Slug)
	}
	if _, err := ctrl.Deploy(ctx, prodSvc.ID); err != nil {
		t.Fatalf("deploy production: %v", err)
	}
	prodIntent := be.reconcileIntent
	if prodIntent.EnvironmentID != prod.ID || prodIntent.Network != prod.Network {
		t.Fatalf("production intent = %+v", prodIntent)
	}
	if _, err := ctrl.Deploy(ctx, stagingSvc.ID); err != nil {
		t.Fatalf("deploy staging: %v", err)
	}
	stagingIntent := be.reconcileIntent
	if stagingIntent.EnvironmentID != staging.ID || stagingIntent.Network != staging.Network {
		t.Fatalf("staging intent = %+v", stagingIntent)
	}
	if stagingIntent.Network == prodIntent.Network {
		t.Fatalf("deploys share network %q", stagingIntent.Network)
	}
}

func TestAttachRejectsCrossEnvironmentProvider(t *testing.T) {
	ctx := context.Background()
	ctrl, _ := newTestController(t)
	p, err := ctrl.CreateProject(ctx, "Attach Demo")
	if err != nil {
		t.Fatalf("create project: %v", err)
	}
	envs, err := ctrl.Store().ListEnvironments(ctx, p.ID)
	if err != nil {
		t.Fatalf("list environments: %v", err)
	}
	staging, err := ctrl.CreateEnvironment(ctx, p.ID, "Staging")
	if err != nil {
		t.Fatalf("create staging: %v", err)
	}
	web, err := ctrl.CreateService(ctx, CreateServiceInput{ProjectID: p.ID, EnvironmentID: envs[0].ID, Name: "Web", Type: store.TypeWeb, Source: store.SourceImage, Image: "busybox"})
	if err != nil {
		t.Fatalf("create web: %v", err)
	}
	db, err := ctrl.CreateService(ctx, CreateServiceInput{ProjectID: p.ID, EnvironmentID: staging.ID, Name: "DB", Type: store.TypeDatabase, Engine: store.EngineRedis, Source: store.SourceImage, Image: "redis"})
	if err != nil {
		t.Fatalf("create database: %v", err)
	}
	if err := ctrl.Attach(ctx, web.ID, db.ID, "REDIS_URL"); !errors.Is(err, ErrValidation) {
		t.Fatalf("cross environment attach error = %v, want validation", err)
	}
	atts, err := ctrl.ListAttachments(ctx, web.ID)
	if err != nil || len(atts) != 0 {
		t.Fatalf("attachments = %+v err=%v", atts, err)
	}
}

func TestValidationRejectsBadServiceInput(t *testing.T) {
	ctx := context.Background()
	ctrl, _ := newTestController(t)
	p, err := ctrl.CreateProject(ctx, "Validate")
	if err != nil {
		t.Fatalf("create project: %v", err)
	}
	envs, err := ctrl.Store().ListEnvironments(ctx, p.ID)
	if err != nil {
		t.Fatalf("list environments: %v", err)
	}
	cases := []CreateServiceInput{
		{ProjectID: p.ID, Name: "", Source: store.SourceImage, Image: "x"},
		{ProjectID: p.ID, Name: "bad type", Type: "worker", Source: store.SourceImage, Image: "x"},
		{ProjectID: p.ID, Name: "bad source", Type: store.TypeWeb, Source: "hg", Image: "x"},
		{ProjectID: p.ID, Name: "missing image", Type: store.TypeWeb, Source: store.SourceImage},
		{ProjectID: p.ID, Name: "missing repo", Type: store.TypeWeb, Source: store.SourceGit},
		{ProjectID: p.ID, Name: "bad port", Type: store.TypeWeb, Source: store.SourceImage, Image: "x", ContainerPort: 70000},
		{ProjectID: p.ID, Name: "bad health", Type: store.TypeWeb, Source: store.SourceImage, Image: "x", HealthPath: "health"},
		{ProjectID: p.ID, Name: "bad replicas", Type: store.TypeWeb, Source: store.SourceImage, Image: "x", Replicas: -1},
	}
	for i := range cases {
		cases[i].EnvironmentID = envs[0].ID
	}
	for _, in := range cases {
		if _, err := ctrl.CreateService(ctx, in); !errors.Is(err, ErrValidation) {
			t.Fatalf("input %+v error = %v, want validation", in, err)
		}
	}
}

func TestServicePlacementAutomaticAndExplicit(t *testing.T) {
	ctx := context.Background()
	ctrl, _ := newTestController(t)
	local, err := ctrl.Store().GetNode(ctx, store.LocalNodeID)
	if err != nil {
		t.Fatalf("local node: %v", err)
	}
	if !local.IsLocal {
		t.Fatal("local node missing is_local")
	}
	p, err := ctrl.CreateProject(ctx, "Placement")
	if err != nil {
		t.Fatalf("create project: %v", err)
	}
	envs, err := ctrl.Store().ListEnvironments(ctx, p.ID)
	if err != nil {
		t.Fatalf("envs: %v", err)
	}
	now := time.Now().UTC()
	worker := &store.Node{ID: "nod_worker", Name: "worker", Status: store.NodeStatusOnline, Address: "10.0.0.5", ProxyPort: 18080, CreatedAt: now, UpdatedAt: now}
	if err := ctrl.Store().CreateNode(ctx, worker); err != nil {
		t.Fatalf("create worker: %v", err)
	}
	auto, err := ctrl.CreateService(ctx, CreateServiceInput{
		ProjectID: p.ID, EnvironmentID: envs[0].ID, Name: "auto", Type: store.TypeWeb, Source: store.SourceImage, Image: "nginx:latest",
	})
	if err != nil {
		t.Fatalf("create auto service: %v", err)
	}
	if auto.NodeID != worker.ID {
		t.Fatalf("auto placement node = %q, want %q", auto.NodeID, worker.ID)
	}
	explicit, err := ctrl.CreateService(ctx, CreateServiceInput{
		ProjectID: p.ID, EnvironmentID: envs[0].ID, Name: "explicit", Type: store.TypeWeb, Source: store.SourceImage, Image: "nginx:latest", NodeID: store.LocalNodeID,
	})
	if err != nil {
		t.Fatalf("create explicit service: %v", err)
	}
	if explicit.NodeID != store.LocalNodeID {
		t.Fatalf("explicit node = %q, want local", explicit.NodeID)
	}
	dbSvc, err := ctrl.CreateService(ctx, CreateServiceInput{
		ProjectID: p.ID, EnvironmentID: envs[0].ID, Name: "db", Type: store.TypeDatabase, Source: store.SourceImage, Image: "postgres:16", Engine: store.EnginePostgres, NodeID: store.LocalNodeID,
	})
	if err != nil {
		t.Fatalf("create db: %v", err)
	}
	if _, err := ctrl.Store().GetService(ctx, explicit.ID); err != nil {
		t.Fatalf("get explicit: %v", err)
	}
	if err := ctrl.Attach(ctx, explicit.ID, dbSvc.ID, "DATABASE_URL"); err != nil {
		t.Fatalf("same-node attach failed: %v", err)
	}
	if err := ctrl.Attach(ctx, auto.ID, dbSvc.ID, "DATABASE_URL"); !errors.Is(err, ErrValidation) {
		t.Fatalf("cross-node attach err = %v", err)
	}
	draining := true
	if _, err := ctrl.UpdateNode(ctx, worker.ID, NodeUpdateInput{Draining: &draining}); err != nil {
		t.Fatalf("drain worker: %v", err)
	}
	if _, err := ctrl.CreateService(ctx, CreateServiceInput{
		ProjectID: p.ID, EnvironmentID: envs[0].ID, Name: "drained", Type: store.TypeWeb, Source: store.SourceImage, Image: "nginx:latest", NodeID: worker.ID,
	}); !errors.Is(err, ErrValidation) {
		t.Fatalf("draining placement err = %v", err)
	}
	if err := ctrl.DeleteNode(ctx, store.LocalNodeID); !errors.Is(err, ErrValidation) {
		t.Fatalf("remove local node err = %v", err)
	}
	if err := ctrl.DeleteNode(ctx, worker.ID); !errors.Is(err, ErrConflict) {
		t.Fatalf("remove node with services err = %v", err)
	}
	hint := "root@10.0.0.5"
	if _, err := ctrl.UpdateNode(ctx, worker.ID, NodeUpdateInput{ConnectionHint: &hint}); err != nil {
		t.Fatalf("set hint: %v", err)
	}
	badHint := "not a hint"
	if _, err := ctrl.UpdateNode(ctx, worker.ID, NodeUpdateInput{ConnectionHint: &badHint}); !errors.Is(err, ErrValidation) {
		t.Fatalf("bad hint err = %v", err)
	}
	injectionHint := "-oProxyCommand=touch@host"
	if _, err := ctrl.UpdateNode(ctx, worker.ID, NodeUpdateInput{ConnectionHint: &injectionHint}); !errors.Is(err, ErrValidation) {
		t.Fatalf("injection hint err = %v", err)
	}
	portHint := "root@10.0.0.5:2222"
	if _, err := ctrl.UpdateNode(ctx, worker.ID, NodeUpdateInput{ConnectionHint: &portHint}); err != nil {
		t.Fatalf("port hint err = %v", err)
	}
}

func TestUpdateServicePlacementRules(t *testing.T) {
	ctx := context.Background()
	ctrl, _ := newTestController(t)
	sv := newTestService(t, ctrl)
	now := time.Now().UTC()
	worker := &store.Node{ID: "nod_worker", Name: "worker", Status: store.NodeStatusOnline, CreatedAt: now, UpdatedAt: now}
	if err := ctrl.Store().CreateNode(ctx, worker); err != nil {
		t.Fatalf("create worker: %v", err)
	}
	target := worker.ID
	updated, err := ctrl.UpdateServiceSpec(ctx, sv.ID, UpdateSpecInput{NodeID: &target})
	if err != nil {
		t.Fatalf("update placement: %v", err)
	}
	if updated.NodeID != target {
		t.Fatalf("node = %q, want %q", updated.NodeID, target)
	}
	updated.ActiveReleaseID = "rel_active"
	if err := ctrl.Store().UpdateService(ctx, updated); err != nil {
		t.Fatalf("set active: %v", err)
	}
	local := store.LocalNodeID
	if _, err := ctrl.UpdateServiceSpec(ctx, sv.ID, UpdateSpecInput{NodeID: &local}); !errors.Is(err, ErrValidation) {
		t.Fatalf("move active service err = %v", err)
	}
}

func TestGitServicesRestrictedToControlPlaneAndAttachmentMoveValidation(t *testing.T) {
	ctx := context.Background()
	ctrl, _ := newTestController(t)
	p, err := ctrl.CreateProject(ctx, "Placement Extra")
	if err != nil {
		t.Fatalf("create project: %v", err)
	}
	envs, err := ctrl.Store().ListEnvironments(ctx, p.ID)
	if err != nil {
		t.Fatalf("envs: %v", err)
	}
	now := time.Now().UTC()
	worker := &store.Node{ID: "nod_worker2", Name: "worker2", Status: store.NodeStatusOnline, CreatedAt: now, UpdatedAt: now}
	if err := ctrl.Store().CreateNode(ctx, worker); err != nil {
		t.Fatalf("create worker: %v", err)
	}
	gitSvc, err := ctrl.CreateService(ctx, CreateServiceInput{
		ProjectID: p.ID, EnvironmentID: envs[0].ID, Name: "gitapp", Type: store.TypeWeb, Source: store.SourceGit, RepoURL: "https://example.com/app.git",
	})
	if err != nil {
		t.Fatalf("create git service: %v", err)
	}
	if gitSvc.NodeID != store.LocalNodeID {
		t.Fatalf("git service node = %q, want local", gitSvc.NodeID)
	}
	if _, err := ctrl.CreateService(ctx, CreateServiceInput{
		ProjectID: p.ID, EnvironmentID: envs[0].ID, Name: "gitremote", Type: store.TypeWeb, Source: store.SourceGit, RepoURL: "https://example.com/app.git", NodeID: worker.ID,
	}); !errors.Is(err, ErrValidation) {
		t.Fatalf("explicit remote git err = %v", err)
	}
	dbSvc, err := ctrl.CreateService(ctx, CreateServiceInput{
		ProjectID: p.ID, EnvironmentID: envs[0].ID, Name: "db", Type: store.TypeDatabase, Source: store.SourceImage, Image: "postgres:16", Engine: store.EnginePostgres,
	})
	if err != nil {
		t.Fatalf("create db: %v", err)
	}
	appSvc, err := ctrl.CreateService(ctx, CreateServiceInput{
		ProjectID: p.ID, EnvironmentID: envs[0].ID, Name: "app", Type: store.TypeWeb, Source: store.SourceImage, Image: "nginx:latest", NodeID: dbSvc.NodeID,
	})
	if err != nil {
		t.Fatalf("create app: %v", err)
	}
	if err := ctrl.Attach(ctx, appSvc.ID, dbSvc.ID, "DATABASE_URL"); err != nil {
		t.Fatalf("attach: %v", err)
	}
	target := store.LocalNodeID
	if dbSvc.NodeID == target {
		target = worker.ID
	}
	if _, err := ctrl.UpdateServiceSpec(ctx, dbSvc.ID, UpdateSpecInput{NodeID: &target}); !errors.Is(err, ErrValidation) {
		t.Fatalf("move attached provider err = %v", err)
	}
}
