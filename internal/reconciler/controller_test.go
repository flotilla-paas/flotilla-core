package reconciler

import (
	"context"
	"errors"
	"io"
	"path/filepath"
	"testing"
	"time"

	"github.com/flotilla/flotilla/internal/backend"
	"github.com/flotilla/flotilla/internal/crypto"
	"github.com/flotilla/flotilla/internal/store"
)

type fakeBackend struct {
	reconcileCalls int
	destroyCalls   int
	failReconcile  bool
	onReconcile    func()
}

func (f *fakeBackend) Reconcile(_ context.Context, intent backend.Intent) (backend.ServiceState, error) {
	f.reconcileCalls++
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

func (f *fakeBackend) Scale(context.Context, string, int) error { return nil }

func (f *fakeBackend) Logs(context.Context, string, bool) (io.ReadCloser, error) { return nil, nil }

func (f *fakeBackend) Metrics(context.Context, string) (backend.ResourceStats, error) {
	return backend.ResourceStats{}, nil
}

func (f *fakeBackend) Rollback(context.Context, string, string) error { return nil }

func (f *fakeBackend) Destroy(context.Context, string) error {
	f.destroyCalls++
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
	sv, err := ctrl.CreateService(ctx, CreateServiceInput{
		ProjectID: p.ID,
		Name:      "Web",
		Type:      store.TypeWeb,
		Source:    store.SourceImage,
		Image:     "busybox:latest",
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
		ID:        NewID("rel"),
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

func TestReconcileLoopDestroysFailedActiveRelease(t *testing.T) {
	ctx := context.Background()
	ctrl, be := newTestController(t)
	sv := newTestService(t, ctrl)

	rel, err := ctrl.Deploy(ctx, sv.ID)
	if err != nil {
		t.Fatalf("deploy: %v", err)
	}
	rel.Status = store.ReleaseFailed
	if err := ctrl.Store().UpdateRelease(ctx, rel); err != nil {
		t.Fatalf("mark release failed: %v", err)
	}

	calls := be.reconcileCalls
	NewLoop(ctrl, time.Hour).tick(ctx)
	if be.reconcileCalls != calls {
		t.Fatalf("reconcile calls = %d, want %d", be.reconcileCalls, calls)
	}
	if be.destroyCalls != 1 {
		t.Fatalf("destroy calls = %d, want 1", be.destroyCalls)
	}

	gotSvc, err := ctrl.Store().GetService(ctx, sv.ID)
	if err != nil {
		t.Fatalf("get service after tick: %v", err)
	}
	if gotSvc.ActiveReleaseID != "" {
		t.Fatalf("active release after tick = %q, want empty", gotSvc.ActiveReleaseID)
	}
	if gotSvc.DesiredReleaseID != "" {
		t.Fatalf("desired release after tick = %q, want empty", gotSvc.DesiredReleaseID)
	}
}

func TestReconcileLoopDestroysFailedActiveReleaseWithEmptyDesired(t *testing.T) {
	ctx := context.Background()
	ctrl, be := newTestController(t)
	sv := newTestService(t, ctrl)

	rel, err := ctrl.Deploy(ctx, sv.ID)
	if err != nil {
		t.Fatalf("deploy: %v", err)
	}
	rel.Status = store.ReleaseFailed
	if err := ctrl.Store().UpdateRelease(ctx, rel); err != nil {
		t.Fatalf("mark release failed: %v", err)
	}
	sv, err = ctrl.Store().GetService(ctx, sv.ID)
	if err != nil {
		t.Fatalf("get service: %v", err)
	}
	sv.DesiredReleaseID = ""
	if err := ctrl.Store().UpdateService(ctx, sv); err != nil {
		t.Fatalf("clear desired: %v", err)
	}

	NewLoop(ctrl, time.Hour).tick(ctx)
	if be.destroyCalls != 1 {
		t.Fatalf("destroy calls = %d, want 1", be.destroyCalls)
	}
	gotSvc, err := ctrl.Store().GetService(ctx, sv.ID)
	if err != nil {
		t.Fatalf("get service after tick: %v", err)
	}
	if gotSvc.ActiveReleaseID != "" {
		t.Fatalf("active release after tick = %q, want empty", gotSvc.ActiveReleaseID)
	}
}
