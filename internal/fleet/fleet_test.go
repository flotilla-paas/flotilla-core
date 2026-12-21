package fleet

import (
	"bytes"
	"context"
	"errors"
	"io"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/flotilla-paas/flotilla-core/internal/backend"
	"github.com/flotilla-paas/flotilla-core/internal/store"
)

type fakeExecutor struct {
	mu          sync.Mutex
	intent      backend.Intent
	scaleIntent backend.Intent
	destroyed   []store.ServiceID
	removedNets []string
	archived    []byte
	restored    []byte
	metrics     backend.ResourceStats
	logs        string
}

func (f *fakeExecutor) Reconcile(_ context.Context, in backend.Intent) (backend.ServiceState, error) {
	f.mu.Lock()
	f.intent = in
	f.mu.Unlock()
	return backend.ServiceState{ServiceID: in.ServiceID, ReleaseID: in.ReleaseID, Healthy: true, Upstreams: []string{"127.0.0.1:9000"}}, nil
}
func (f *fakeExecutor) Scale(_ context.Context, in backend.Intent) error {
	f.mu.Lock()
	f.scaleIntent = in
	f.mu.Unlock()
	return nil
}
func (f *fakeExecutor) Logs(ctx context.Context, sid store.ServiceID, follow bool) (io.ReadCloser, error) {
	return f.LogsOptions(ctx, sid, backend.LogOptions{Follow: follow})
}
func (f *fakeExecutor) LogsOptions(_ context.Context, _ store.ServiceID, _ backend.LogOptions) (io.ReadCloser, error) {
	f.mu.Lock()
	text := f.logs
	f.mu.Unlock()
	if text == "" {
		text = "line1\nline2\n"
	}
	return io.NopCloser(strings.NewReader(text)), nil
}
func (f *fakeExecutor) Metrics(_ context.Context, sid store.ServiceID) (backend.ResourceStats, error) {
	st := f.metrics
	st.ServiceID = sid
	return st, nil
}
func (f *fakeExecutor) Rollback(context.Context, store.ServiceID, store.ReleaseID) error { return nil }
func (f *fakeExecutor) Destroy(_ context.Context, sid store.ServiceID) error {
	f.mu.Lock()
	f.destroyed = append(f.destroyed, sid)
	f.mu.Unlock()
	return nil
}
func (f *fakeExecutor) RemoveNetwork(_ context.Context, name string) error {
	f.mu.Lock()
	f.removedNets = append(f.removedNets, name)
	f.mu.Unlock()
	return nil
}
func (f *fakeExecutor) ArchiveVolume(_ context.Context, _ backend.VolumeSpec, dst io.Writer) error {
	f.mu.Lock()
	data := f.archived
	f.mu.Unlock()
	if data == nil {
		data = []byte("archive-bytes")
	}
	_, err := dst.Write(data)
	return err
}
func (f *fakeExecutor) RestoreVolume(_ context.Context, _ backend.VolumeSpec, src io.Reader) error {
	data, err := io.ReadAll(src)
	if err != nil {
		return err
	}
	f.mu.Lock()
	f.restored = data
	f.mu.Unlock()
	return nil
}
func (f *fakeExecutor) DeleteVolume(context.Context, backend.VolumeSpec) error { return nil }

func openTestStore(t *testing.T) *store.SQLiteStore {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "flotilla.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { ignoreErr(st.Close()) })
	return st
}

func TestAgentEnrollmentAndRPC(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	st := openTestStore(t)
	cp, err := NewControlPlane(st, ControlPlaneConfig{Listen: "127.0.0.1:0", Advertise: "127.0.0.1", DataDir: t.TempDir(), Logf: t.Logf})
	if err != nil {
		t.Fatalf("new control plane: %v", err)
	}
	defer cp.Close()
	go cp.Start(ctx)

	key, rec, err := cp.NewEnrollmentKey(ctx, time.Hour)
	if err != nil {
		t.Fatalf("enrollment key: %v", err)
	}
	if rec.ID == "" || key == "" {
		t.Fatalf("empty enrollment key")
	}
	cfg, err := EnrollAgent(ctx, key, EnrollOptions{Name: "worker-1", Address: "127.0.0.1", ProxyListen: "127.0.0.1:18081"})
	if err != nil {
		t.Fatalf("enroll agent: %v", err)
	}
	if cfg.NodeID == "" {
		t.Fatal("missing node id")
	}
	if _, err := EnrollAgent(ctx, key, EnrollOptions{Name: "again"}); err == nil {
		t.Fatal("reused enrollment key succeeded")
	}
	node, err := st.GetNode(ctx, cfg.NodeID)
	if err != nil {
		t.Fatalf("get node: %v", err)
	}
	if node.Name != "worker-1" || node.IsLocal {
		t.Fatalf("unexpected node: %+v", node)
	}

	exec := &fakeExecutor{}
	agentCtx, stopAgent := context.WithCancel(ctx)
	go RunAgent(agentCtx, cfg, exec, t.Logf)
	deadline := time.Now().Add(5 * time.Second)
	for !cp.Hub().Online(cfg.NodeID) {
		if time.Now().After(deadline) {
			t.Fatal("agent did not connect")
		}
		time.Sleep(25 * time.Millisecond)
	}
	node, err = st.GetNode(ctx, cfg.NodeID)
	if err != nil {
		t.Fatalf("get node online: %v", err)
	}
	if node.Status != store.NodeStatusOnline || node.Address != "127.0.0.1" || node.ProxyPort != 18081 {
		t.Fatalf("node online state = %+v", node)
	}

	intent := backend.Intent{ServiceID: "svc_1", ReleaseID: "rel_1", NodeID: cfg.NodeID, ProjectID: "prj_1", EnvironmentID: "env_1", Network: "net", ServiceSlug: "web", ContainerPort: 80, Env: map[string]string{"A": "B"}}
	var state backend.ServiceState
	if err := cp.Hub().Call(ctx, cfg.NodeID, MethodReconcile, intent, &state); err != nil {
		t.Fatalf("reconcile call: %v", err)
	}
	if !state.Healthy || state.ServiceID != "svc_1" {
		t.Fatalf("state = %+v", state)
	}
	exec.mu.Lock()
	gotIntent := exec.intent
	exec.mu.Unlock()
	if gotIntent.Env["A"] != "B" || gotIntent.NodeID != cfg.NodeID {
		t.Fatalf("intent = %+v", gotIntent)
	}
	if err := cp.Hub().Call(ctx, cfg.NodeID, MethodScale, intent, nil); err != nil {
		t.Fatalf("scale call: %v", err)
	}
	var metrics backend.ResourceStats
	exec.metrics = backend.ResourceStats{CPUPercent: 1.5, Replicas: []backend.ReplicaStats{{Name: "r1"}}}
	if err := cp.Hub().Call(ctx, cfg.NodeID, MethodMetrics, ServiceRequest{ServiceID: "svc_1"}, &metrics); err != nil {
		t.Fatalf("metrics call: %v", err)
	}
	if metrics.CPUPercent != 1.5 {
		t.Fatalf("metrics = %+v", metrics)
	}

	rc, err := cp.Hub().CallStream(ctx, cfg.NodeID, MethodLogs, LogRequest{ServiceID: "svc_1", Follow: false, Tail: 10})
	if err != nil {
		t.Fatalf("logs stream: %v", err)
	}
	logBytes, err := io.ReadAll(rc)
	if err != nil {
		t.Fatalf("read logs: %v", err)
	}
	ignoreErr(rc.Close())
	if string(logBytes) != "line1\nline2\n" {
		t.Fatalf("logs = %q", string(logBytes))
	}

	archiveRC, err := cp.Hub().CallStream(ctx, cfg.NodeID, MethodArchiveVolume, backend.VolumeSpec{ServiceID: "svc_1", Name: "vol"})
	if err != nil {
		t.Fatalf("archive stream: %v", err)
	}
	archiveBytes, err := io.ReadAll(archiveRC)
	if err != nil {
		t.Fatalf("read archive: %v", err)
	}
	ignoreErr(archiveRC.Close())
	if string(archiveBytes) != "archive-bytes" {
		t.Fatalf("archive = %q", string(archiveBytes))
	}

	if err := cp.Hub().Upload(ctx, cfg.NodeID, MethodRestoreVolume, backend.VolumeSpec{ServiceID: "svc_1", Name: "vol"}, bytes.NewReader([]byte("restore-payload"))); err != nil {
		t.Fatalf("restore upload: %v", err)
	}
	exec.mu.Lock()
	restored := append([]byte{}, exec.restored...)
	exec.mu.Unlock()
	if string(restored) != "restore-payload" {
		t.Fatalf("restored = %q", string(restored))
	}

	if err := cp.Hub().Call(ctx, cfg.NodeID, MethodDestroy, ServiceRequest{ServiceID: "svc_1"}, nil); err != nil {
		t.Fatalf("destroy call: %v", err)
	}
	if err := cp.Hub().Call(ctx, cfg.NodeID, MethodRemoveNetwork, NetworkRequest{Name: "net"}, nil); err != nil {
		t.Fatalf("remove network call: %v", err)
	}
	exec.mu.Lock()
	destroyed := len(exec.destroyed)
	removed := len(exec.removedNets)
	exec.mu.Unlock()
	if destroyed != 1 || removed != 1 {
		t.Fatalf("destroyed=%d removed=%d", destroyed, removed)
	}

	stopAgent()
	deadline = time.Now().Add(5 * time.Second)
	for cp.Hub().Online(cfg.NodeID) {
		if time.Now().After(deadline) {
			t.Fatal("agent did not disconnect")
		}
		time.Sleep(25 * time.Millisecond)
	}
	deadline = time.Now().Add(2 * time.Second)
	for {
		n, gerr := st.GetNode(ctx, cfg.NodeID)
		if gerr == nil && n.Status == store.NodeStatusOffline {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("node status not offline: %+v err=%v", n, gerr)
		}
		time.Sleep(25 * time.Millisecond)
	}
	if err := cp.Hub().Call(ctx, cfg.NodeID, MethodMetrics, ServiceRequest{ServiceID: "svc_1"}, nil); !errors.Is(err, ErrNodeOffline) {
		t.Fatalf("offline call err = %v", err)
	}
}

func TestParseAdvertise(t *testing.T) {
	host, port, err := parseAdvertise("192.168.1.20:9555", "0.0.0.0", 9443)
	if err != nil || host != "192.168.1.20" || port != 9555 {
		t.Fatalf("host=%s port=%d err=%v", host, port, err)
	}
	host, port, err = parseAdvertise("", "0.0.0.0", 9443)
	if err != nil || host == "" || port != 9443 {
		t.Fatalf("detected host=%s port=%d err=%v", host, port, err)
	}
}

type failingRestoreExecutor struct {
	fakeExecutor
}

func (f *failingRestoreExecutor) RestoreVolume(_ context.Context, _ backend.VolumeSpec, src io.Reader) error {
	buf := make([]byte, 1)
	if _, err := src.Read(buf); err != nil {
		return err
	}
	return errors.New("restore rejected")
}

func TestAgentUploadFailureAndAbandonedStreamDoNotWedgeSession(t *testing.T) {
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
	cfg, err := EnrollAgent(ctx, key, EnrollOptions{Name: "worker", Address: "127.0.0.1", ProxyListen: "127.0.0.1:18083"})
	if err != nil {
		t.Fatalf("enroll: %v", err)
	}
	exec := &failingRestoreExecutor{fakeExecutor: fakeExecutor{logs: strings.Repeat("log line\n", 200000)}}
	agentCtx, stopAgent := context.WithCancel(ctx)
	defer stopAgent()
	go RunAgent(agentCtx, cfg, exec, t.Logf)
	deadline := time.Now().Add(5 * time.Second)
	for !cp.Hub().Online(cfg.NodeID) {
		if time.Now().After(deadline) {
			t.Fatal("agent offline")
		}
		time.Sleep(20 * time.Millisecond)
	}
	uploadCtx, uploadCancel := context.WithTimeout(ctx, 5*time.Second)
	defer uploadCancel()
	err = cp.Hub().Upload(uploadCtx, cfg.NodeID, MethodRestoreVolume, backend.VolumeSpec{ServiceID: "svc_1", Name: "vol"}, bytes.NewReader(bytes.Repeat([]byte("x"), 2*1024*1024)))
	if err == nil || !strings.Contains(err.Error(), "restore rejected") {
		t.Fatalf("upload err = %v", err)
	}
	rc, err := cp.Hub().CallStream(ctx, cfg.NodeID, MethodLogs, LogRequest{ServiceID: "svc_1"})
	if err != nil {
		t.Fatalf("log stream: %v", err)
	}
	ignoreErr(rc.Close())
	callCtx, callCancel := context.WithTimeout(ctx, 5*time.Second)
	defer callCancel()
	var stats backend.ResourceStats
	if err := cp.Hub().Call(callCtx, cfg.NodeID, MethodMetrics, ServiceRequest{ServiceID: "svc_1"}, &stats); err != nil {
		t.Fatalf("metrics after abandoned stream: %v", err)
	}
}
