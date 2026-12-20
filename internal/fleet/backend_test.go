package fleet

import (
	"bytes"
	"context"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/flotilla-paas/flotilla-core/internal/backend"
	"github.com/flotilla-paas/flotilla-core/internal/store"
)

type countingLocalBackend struct {
	reconcile int
	scale     int
	destroy   int
	network   []string
	restored  []byte
	volumeDel int
}

func (b *countingLocalBackend) Reconcile(_ context.Context, in backend.Intent) (backend.ServiceState, error) {
	b.reconcile++
	return backend.ServiceState{ServiceID: in.ServiceID, ReleaseID: in.ReleaseID, Healthy: true}, nil
}
func (b *countingLocalBackend) Scale(context.Context, backend.Intent) error {
	b.scale++
	return nil
}
func (b *countingLocalBackend) Logs(context.Context, store.ServiceID, bool) (io.ReadCloser, error) {
	return io.NopCloser(strings.NewReader("local-log")), nil
}
func (b *countingLocalBackend) Metrics(_ context.Context, sid store.ServiceID) (backend.ResourceStats, error) {
	return backend.ResourceStats{ServiceID: sid, CPUPercent: 9}, nil
}
func (b *countingLocalBackend) Rollback(context.Context, store.ServiceID, store.ReleaseID) error {
	return nil
}
func (b *countingLocalBackend) Destroy(context.Context, store.ServiceID) error {
	b.destroy++
	return nil
}
func (b *countingLocalBackend) RemoveNetwork(_ context.Context, name string) error {
	b.network = append(b.network, name)
	return nil
}
func (b *countingLocalBackend) ArchiveVolume(_ context.Context, _ backend.VolumeSpec, dst io.Writer) error {
	_, err := dst.Write([]byte("local-archive"))
	return err
}
func (b *countingLocalBackend) RestoreVolume(_ context.Context, _ backend.VolumeSpec, src io.Reader) error {
	data, err := io.ReadAll(src)
	if err != nil {
		return err
	}
	b.restored = data
	return nil
}
func (b *countingLocalBackend) DeleteVolume(context.Context, backend.VolumeSpec) error {
	b.volumeDel++
	return nil
}

type recordingRouter struct {
	updated map[store.ServiceID][]string
	removed []store.ServiceID
}

func (r *recordingRouter) UpdateService(sid store.ServiceID, _ []string, upstreams []string) error {
	if r.updated == nil {
		r.updated = map[store.ServiceID][]string{}
	}
	r.updated[sid] = append([]string{}, upstreams...)
	return nil
}
func (r *recordingRouter) RemoveService(sid store.ServiceID) error {
	r.removed = append(r.removed, sid)
	return nil
}

func TestFleetBackendDispatchesByPlacement(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	st := openTestStore(t)
	cp, err := NewControlPlane(st, ControlPlaneConfig{Listen: "127.0.0.1:0", Advertise: "127.0.0.1", DataDir: t.TempDir(), Logf: t.Logf})
	if err != nil {
		t.Fatalf("control plane: %v", err)
	}
	defer cp.Close()
	go cp.Start(ctx)
	key, _, err := cp.NewEnrollmentKey(ctx, time.Hour)
	if err != nil {
		t.Fatalf("key: %v", err)
	}
	cfg, err := EnrollAgent(ctx, key, EnrollOptions{Name: "worker", Address: "127.0.0.1", ProxyListen: "127.0.0.1:18082"})
	if err != nil {
		t.Fatalf("enroll: %v", err)
	}
	remoteExec := &fakeExecutor{}
	agentCtx, stopAgent := context.WithCancel(ctx)
	defer stopAgent()
	go RunAgent(agentCtx, cfg, remoteExec, t.Logf)
	deadline := time.Now().Add(5 * time.Second)
	for !cp.Hub().Online(cfg.NodeID) {
		if time.Now().After(deadline) {
			t.Fatal("agent offline")
		}
		time.Sleep(20 * time.Millisecond)
	}

	now := time.Now().UTC()
	project := &store.Project{ID: "prj_1", Name: "Demo", Slug: "demo", Network: "flotilla-demo", CreatedAt: now}
	if err := st.CreateProject(ctx, project); err != nil {
		t.Fatalf("project: %v", err)
	}
	env := &store.Environment{ID: "env_1", ProjectID: project.ID, Name: "Production", Slug: "production", Network: project.Network, CreatedAt: now}
	if err := st.CreateEnvironment(ctx, env); err != nil {
		t.Fatalf("env: %v", err)
	}
	svcRemote := &store.Service{ID: "svc_remote", ProjectID: project.ID, EnvironmentID: env.ID, Name: "Remote", Slug: "remote", Type: store.TypeWeb, Source: store.SourceImage, Image: "nginx", ContainerPort: 80, HealthPath: "/", Replicas: 1, NodeID: cfg.NodeID, CreatedAt: now, UpdatedAt: now}
	if err := st.CreateService(ctx, svcRemote); err != nil {
		t.Fatalf("remote service: %v", err)
	}
	svcLocal := &store.Service{ID: "svc_local", ProjectID: project.ID, EnvironmentID: env.ID, Name: "Local", Slug: "local", Type: store.TypeWeb, Source: store.SourceImage, Image: "nginx", ContainerPort: 80, HealthPath: "/", Replicas: 1, NodeID: store.LocalNodeID, CreatedAt: now, UpdatedAt: now}
	if err := st.CreateService(ctx, svcLocal); err != nil {
		t.Fatalf("local service: %v", err)
	}
	local := &countingLocalBackend{}
	router := &recordingRouter{}
	fb := NewFleetBackend(local, st, cp.Hub(), router, store.LocalNodeID, t.Logf)

	remoteIntent := backend.Intent{ServiceID: svcRemote.ID, ReleaseID: "rel_1", NodeID: cfg.NodeID, Hostnames: []string{"app.test"}}
	state, err := fb.Reconcile(ctx, remoteIntent)
	if err != nil {
		t.Fatalf("remote reconcile: %v", err)
	}
	if !state.Healthy || local.reconcile != 0 {
		t.Fatalf("state=%+v local=%d", state, local.reconcile)
	}
	if got := router.updated[svcRemote.ID]; len(got) != 1 || got[0] != "127.0.0.1:18082" {
		t.Fatalf("router upstreams = %v", got)
	}
	if _, err := fb.Reconcile(ctx, backend.Intent{ServiceID: svcLocal.ID, ReleaseID: "rel_2", NodeID: store.LocalNodeID}); err != nil {
		t.Fatalf("local reconcile: %v", err)
	}
	if local.reconcile != 1 {
		t.Fatalf("local reconcile = %d", local.reconcile)
	}
	if err := fb.Scale(ctx, backend.Intent{ServiceID: svcRemote.ID, NodeID: cfg.NodeID, Replicas: 2}); err != nil {
		t.Fatalf("remote scale: %v", err)
	}
	remoteExec.mu.Lock()
	scaleReplicas := remoteExec.scaleIntent.Replicas
	remoteExec.mu.Unlock()
	if scaleReplicas != 2 {
		t.Fatalf("remote scale replicas = %d", scaleReplicas)
	}
	stats, err := fb.Metrics(ctx, svcRemote.ID)
	if err != nil || stats.ServiceID != svcRemote.ID {
		t.Fatalf("remote metrics: %+v err=%v", stats, err)
	}
	stats, err = fb.Metrics(ctx, svcLocal.ID)
	if err != nil || stats.CPUPercent != 9 {
		t.Fatalf("local metrics: %+v err=%v", stats, err)
	}
	rc, err := fb.LogsOptions(ctx, svcRemote.ID, backend.LogOptions{Tail: 5})
	if err != nil {
		t.Fatalf("remote logs: %v", err)
	}
	logData, err := io.ReadAll(rc)
	if err != nil {
		t.Fatalf("read logs: %v", err)
	}
	ignoreErr(rc.Close())
	if string(logData) != "line1\nline2\n" {
		t.Fatalf("remote logs = %q", string(logData))
	}
	var archive bytes.Buffer
	if err := fb.ArchiveVolume(ctx, backend.VolumeSpec{ServiceID: svcRemote.ID, Name: "vol"}, &archive); err != nil {
		t.Fatalf("archive: %v", err)
	}
	if archive.String() != "archive-bytes" {
		t.Fatalf("archive = %q", archive.String())
	}
	if err := fb.RestoreVolume(ctx, backend.VolumeSpec{ServiceID: svcRemote.ID, Name: "vol"}, strings.NewReader("new-data")); err != nil {
		t.Fatalf("restore: %v", err)
	}
	remoteExec.mu.Lock()
	restored := string(remoteExec.restored)
	remoteExec.mu.Unlock()
	if restored != "new-data" {
		t.Fatalf("restored = %q", restored)
	}
	if err := fb.Destroy(ctx, svcRemote.ID); err != nil {
		t.Fatalf("remote destroy: %v", err)
	}
	if len(router.removed) != 1 || router.removed[0] != svcRemote.ID {
		t.Fatalf("router removed = %v", router.removed)
	}
	if err := fb.RemoveNetwork(ctx, "flotilla-demo"); err != nil {
		t.Fatalf("remove network: %v", err)
	}
	if len(local.network) != 1 || len(remoteExec.removedNets) != 1 {
		t.Fatalf("local=%v remote=%v", local.network, remoteExec.removedNets)
	}
	if err := fb.DeleteVolume(ctx, backend.VolumeSpec{ServiceID: svcRemote.ID}); err != nil {
		t.Fatalf("delete volume: %v", err)
	}
}
