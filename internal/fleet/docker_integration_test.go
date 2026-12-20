package fleet

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/flotilla-paas/flotilla-core/internal/backend"
	"github.com/flotilla-paas/flotilla-core/internal/store"
)

func TestDockerFleetAgentRemoteLifecycle(t *testing.T) {
	if os.Getenv("FLOTILLA_DOCKER_TESTS") != "1" {
		t.Skip("set FLOTILLA_DOCKER_TESTS=1 to run Docker integration tests")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	st := openTestStore(t)
	cp, err := NewControlPlane(st, ControlPlaneConfig{Listen: "127.0.0.1:0", Advertise: "127.0.0.1", DataDir: t.TempDir(), Logf: t.Logf})
	if err != nil {
		t.Fatalf("control plane: %v", err)
	}
	defer cp.Close()
	go cp.Start(ctx)

	proxy, err := NewLocalProxy("127.0.0.1:0", t.Logf)
	if err != nil {
		t.Fatalf("local proxy: %v", err)
	}
	proxy.Start()
	defer proxy.Close()
	proxyAddr := fmt.Sprintf("127.0.0.1:%d", proxy.Port())

	key, _, err := cp.NewEnrollmentKey(ctx, time.Hour)
	if err != nil {
		t.Fatalf("key: %v", err)
	}
	cfg, err := EnrollAgent(ctx, key, EnrollOptions{Name: "docker-worker", Address: "127.0.0.1", ProxyListen: proxyAddr})
	if err != nil {
		t.Fatalf("enroll: %v", err)
	}
	remoteDB, err := backend.NewDockerBackend(proxy, t.Logf)
	if err != nil {
		t.Skipf("docker unavailable: %v", err)
	}
	defer func() { ignoreErr(remoteDB.Close()) }()
	agentCtx, stopAgent := context.WithCancel(ctx)
	defer stopAgent()
	go RunAgent(agentCtx, cfg, remoteDB, t.Logf)
	deadline := time.Now().Add(5 * time.Second)
	for !cp.Hub().Online(cfg.NodeID) {
		if time.Now().After(deadline) {
			t.Fatal("agent did not connect")
		}
		time.Sleep(25 * time.Millisecond)
	}

	localRouter := &recordingRouter{}
	localDB, err := backend.NewDockerBackend(localRouter, t.Logf)
	if err != nil {
		t.Fatalf("local docker backend: %v", err)
	}
	defer func() { ignoreErr(localDB.Close()) }()
	router := &recordingRouter{}
	fb := NewFleetBackend(localDB, st, cp.Hub(), router, "node_local", t.Logf)

	suffix := fmt.Sprintf("%d", time.Now().UnixNano())
	serviceID := store.ServiceID("svc_remote_" + suffix)
	releaseID := store.ReleaseID("rel_remote_" + suffix)
	netName := "flotilla_fleet_" + suffix
	hostname := "remote-" + suffix + ".test"
	now := time.Now().UTC()
	projectID := store.ProjectID("prj_remote_" + suffix)
	envID := store.EnvironmentID("env_remote_" + suffix)
	if err := st.CreateProject(ctx, &store.Project{ID: projectID, Name: "Remote", Slug: "remote-" + suffix, Network: netName, CreatedAt: now}); err != nil {
		t.Fatalf("create project: %v", err)
	}
	if err := st.CreateEnvironment(ctx, &store.Environment{ID: envID, ProjectID: projectID, Name: "Production", Slug: "production", Network: netName, CreatedAt: now}); err != nil {
		t.Fatalf("create environment: %v", err)
	}
	if err := st.CreateService(ctx, &store.Service{ID: serviceID, ProjectID: projectID, EnvironmentID: envID, Name: "Remote", Slug: "remoteweb", Type: store.TypeWeb, Source: store.SourceImage, Image: "traefik/whoami", ContainerPort: 80, HealthPath: "/", Replicas: 1, NodeID: cfg.NodeID, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("create service: %v", err)
	}
	intent := backend.Intent{
		ServiceID:       serviceID,
		ProjectID:       projectID,
		EnvironmentID:   envID,
		NodeID:          cfg.NodeID,
		ServiceSlug:     "remoteweb",
		ProjectSlug:     "remoteprj",
		EnvironmentSlug: "production",
		ReleaseID:       releaseID,
		Image:           "traefik/whoami@sha256:80f8bb74f634d45d55967820a702c5fddf01cf92968bb29ed7a3573dd16b0e55",
		Replicas:        1,
		Env:             map[string]string{"FLOTILLA_TEST": "1"},
		Network:         netName,
		ContainerPort:   80,
		HealthPath:      "/",
		Hostnames:       []string{hostname},
	}
	t.Cleanup(func() {
		ignoreErr(fb.Destroy(context.Background(), serviceID))
		ignoreErr(fb.RemoveNetwork(context.Background(), netName))
	})
	state, err := fb.Reconcile(ctx, intent)
	if err != nil {
		t.Fatalf("remote reconcile: %v", err)
	}
	if !state.Healthy {
		t.Fatalf("remote state unhealthy: %+v", state)
	}
	gotUps := router.updated[serviceID]
	if len(gotUps) != 1 || gotUps[0] != proxyAddr {
		t.Fatalf("control plane upstreams = %v, want %s", gotUps, proxyAddr)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+proxyAddr+"/", nil)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	req.Host = hostname
	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("request through worker proxy: %v", err)
	}
	body, err := io.ReadAll(resp.Body)
	ignoreErr(resp.Body.Close())
	if err != nil {
		t.Fatalf("read proxy response: %v", err)
	}
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), "Hostname") {
		t.Fatalf("proxy response status=%d body=%s", resp.StatusCode, string(body))
	}
	rc, err := fb.LogsOptions(ctx, serviceID, backend.LogOptions{Follow: false, Tail: 20})
	if err != nil {
		t.Fatalf("remote logs: %v", err)
	}
	logBytes, err := io.ReadAll(rc)
	ignoreErr(rc.Close())
	if err != nil {
		t.Fatalf("read remote logs: %v", err)
	}
	if len(logBytes) == 0 {
		t.Fatal("empty remote logs")
	}
	stats, err := fb.Metrics(ctx, serviceID)
	if err != nil || len(stats.Replicas) == 0 {
		t.Fatalf("remote metrics: %+v err=%v", stats, err)
	}
	if err := fb.Scale(ctx, intent); err != nil {
		t.Fatalf("remote scale: %v", err)
	}
	if err := fb.Destroy(ctx, serviceID); err != nil {
		t.Fatalf("remote destroy: %v", err)
	}
	if len(router.removed) == 0 || router.removed[0] != serviceID {
		t.Fatalf("router removed = %v", router.removed)
	}
	if err := fb.RemoveNetwork(ctx, netName); err != nil {
		t.Fatalf("remove network: %v", err)
	}
	proxyReq, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+proxyAddr+"/", nil)
	if err != nil {
		t.Fatalf("post-destroy request: %v", err)
	}
	proxyReq.Host = hostname
	resp, err = client.Do(proxyReq)
	if err != nil {
		t.Fatalf("post-destroy proxy request: %v", err)
	}
	ignoreErr(resp.Body.Close())
	if resp.StatusCode == http.StatusOK {
		t.Fatal("proxy still served destroyed service")
	}
}
