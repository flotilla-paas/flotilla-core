package backend

import (
	"context"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/docker/docker/api/types/container"
	"github.com/flotilla-paas/flotilla-core/internal/store"
)

type routeUpdate struct {
	hosts []string
	ups   []string
}

type fakeUpstreamer struct {
	mu      sync.Mutex
	updates []routeUpdate
	removed []string
}

func (f *fakeUpstreamer) UpdateService(_ store.ServiceID, hostnames []string, upstreams []string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.updates = append(f.updates, routeUpdate{hosts: append([]string{}, hostnames...), ups: append([]string{}, upstreams...)})
	return nil
}

func (f *fakeUpstreamer) RemoveService(sid store.ServiceID) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.removed = append(f.removed, string(sid))
	return nil
}

func (f *fakeUpstreamer) last() routeUpdate {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.updates) == 0 {
		return routeUpdate{}
	}
	return f.updates[len(f.updates)-1]
}

func integrationBackend(t *testing.T) (*DockerBackend, *fakeUpstreamer) {
	t.Helper()
	if os.Getenv("FLOTILLA_DOCKER_TESTS") != "1" {
		t.Skip("set FLOTILLA_DOCKER_TESTS=1 to run Docker integration tests")
	}
	up := &fakeUpstreamer{}
	d, err := NewDockerBackend(up, t.Logf)
	if err != nil {
		t.Skipf("docker unavailable: %v", err)
	}
	t.Cleanup(func() {
		if err := d.Close(); err != nil {
			t.Errorf("close docker backend: %v", err)
		}
	})
	return d, up
}

func countRunning(t *testing.T, d *DockerBackend, sid store.ServiceID) int {
	t.Helper()
	cs, err := d.listContainers(context.Background(), sid, false)
	if err != nil {
		t.Fatalf("list containers: %v", err)
	}
	return len(cs)
}

func TestDockerRollingDeployHealthGateScaleRollbackSelfHeal(t *testing.T) {
	d, up := integrationBackend(t)
	ctx := context.Background()
	suffix := fmt.Sprintf("%d", time.Now().UnixNano())
	sid := store.ServiceID("svc_int_" + suffix)
	netName := "flotilla_test_" + suffix
	t.Cleanup(func() {
		if err := d.Destroy(context.Background(), sid, false); err != nil {
			t.Logf("cleanup destroy: %v", err)
		}
		if err := d.cli.NetworkRemove(context.Background(), netName); err != nil {
			t.Logf("cleanup network: %v", err)
		}
	})
	base := Intent{
		ServiceID:       sid,
		ProjectID:       "prj_int",
		EnvironmentID:   "env_int",
		ServiceSlug:     "intweb",
		ProjectSlug:     "intdemo",
		EnvironmentSlug: "production",
		ReleaseID:       store.ReleaseID("rel_one_" + suffix),
		Image:           "httpd:2.4-alpine",
		Replicas:        1,
		Env:             map[string]string{"VERSION": "1"},
		Network:         netName,
		ContainerPort:   80,
		HealthPath:      "/",
		Hostnames:       []string{"int.example.com"},
	}
	st, err := d.Reconcile(ctx, base)
	if err != nil {
		t.Fatalf("first reconcile: %v", err)
	}
	if !st.Healthy || len(st.Upstreams) != 1 {
		t.Fatalf("first state = %+v", st)
	}
	firstContainers, err := d.listContainers(ctx, sid, true)
	if err != nil || len(firstContainers) != 1 {
		t.Fatalf("first containers = %d err=%v", len(firstContainers), err)
	}
	firstName := firstContainers[0].Names[0]
	second := base
	second.Env = map[string]string{"VERSION": "2"}
	st, err = d.Reconcile(ctx, second)
	if err != nil {
		t.Fatalf("config restart reconcile: %v", err)
	}
	if !st.Healthy {
		t.Fatalf("config restart state = %+v", st)
	}
	secondContainers, err := d.listContainers(ctx, sid, true)
	if err != nil || len(secondContainers) != 1 {
		t.Fatalf("second containers = %d err=%v", len(secondContainers), err)
	}
	if secondContainers[0].Names[0] == firstName {
		t.Fatalf("container name did not change for config restart: %s", firstName)
	}
	updatesBefore := len(up.updates)
	bad := base
	bad.ReleaseID = store.ReleaseID("rel_bad_" + suffix)
	bad.Image = "alpine:latest"
	bad.Command = []string{"sh", "-c", "exit 1"}
	if _, err := d.Reconcile(ctx, bad); err == nil {
		t.Fatal("expected health gate abort")
	}
	if len(up.updates) != updatesBefore {
		t.Fatalf("router updated during aborted deploy")
	}
	if countRunning(t, d, sid) != 1 {
		t.Fatalf("last-good container lost after aborted deploy")
	}
	scaled := second
	scaled.Replicas = 2
	if err := d.Scale(ctx, scaled); err != nil {
		t.Fatalf("scale up: %v", err)
	}
	if countRunning(t, d, sid) != 2 || len(up.last().ups) != 2 {
		t.Fatalf("scale up running=%d ups=%d", countRunning(t, d, sid), len(up.last().ups))
	}
	scaled.Replicas = 1
	if err := d.Scale(ctx, scaled); err != nil {
		t.Fatalf("scale down: %v", err)
	}
	if countRunning(t, d, sid) != 1 || len(up.last().ups) != 1 {
		t.Fatalf("scale down running=%d ups=%d", countRunning(t, d, sid), len(up.last().ups))
	}
	rollbackTarget := base
	d.SetIntentResolver(func(_ context.Context, _ store.ServiceID, rid store.ReleaseID) (Intent, error) {
		if rid != rollbackTarget.ReleaseID {
			return Intent{}, fmt.Errorf("unexpected release %s", rid)
		}
		return rollbackTarget, nil
	})
	if err := d.Rollback(ctx, sid, rollbackTarget.ReleaseID); err != nil {
		t.Fatalf("rollback: %v", err)
	}
	rolled, err := d.listContainers(ctx, sid, true)
	if err != nil || len(rolled) != 1 {
		t.Fatalf("rolled containers = %d err=%v", len(rolled), err)
	}
	if rolled[0].Labels[labelRelease] != string(rollbackTarget.ReleaseID) {
		t.Fatalf("rolled label = %q, want %q", rolled[0].Labels[labelRelease], rollbackTarget.ReleaseID)
	}
	if err := d.cli.ContainerRemove(ctx, rolled[0].ID, container.RemoveOptions{Force: true}); err != nil {
		t.Fatalf("remove for self-heal: %v", err)
	}
	if _, err := d.Reconcile(ctx, rollbackTarget); err != nil {
		t.Fatalf("self-heal reconcile: %v", err)
	}
	if countRunning(t, d, sid) != 1 || len(up.last().ups) != 1 {
		t.Fatalf("self-heal running=%d ups=%d", countRunning(t, d, sid), len(up.last().ups))
	}
}
