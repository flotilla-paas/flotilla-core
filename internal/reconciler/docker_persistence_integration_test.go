package reconciler

import (
	"archive/tar"
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/docker/docker/client"
	"github.com/flotilla-paas/flotilla-core/internal/backend"
	"github.com/flotilla-paas/flotilla-core/internal/crypto"
	"github.com/flotilla-paas/flotilla-core/internal/lifecycle"
	"github.com/flotilla-paas/flotilla-core/internal/persistence"
	"github.com/flotilla-paas/flotilla-core/internal/store"
)

type integrationUpstreamer struct{}

func (integrationUpstreamer) UpdateService(store.ServiceID, []string, []string) error {
	return nil
}

func (integrationUpstreamer) RemoveService(store.ServiceID) error { return nil }

func restoreIntegrationMarker(t *testing.T, be backend.Backend, spec backend.VolumeSpec, content string) {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	hdr := &tar.Header{Name: "marker.txt", Mode: 0o644, Size: int64(len(content)), ModTime: time.Unix(0, 0)}
	if err := tw.WriteHeader(hdr); err != nil {
		t.Fatalf("tar header: %v", err)
	}
	if _, err := tw.Write([]byte(content)); err != nil {
		t.Fatalf("tar write: %v", err)
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("tar close: %v", err)
	}
	if err := be.RestoreVolume(context.Background(), spec, bytes.NewReader(buf.Bytes())); err != nil {
		t.Fatalf("restore marker %q: %v", content, err)
	}
}

func TestDockerControllerPersistenceRestoreAndPurge(t *testing.T) {
	if os.Getenv("FLOTILLA_DOCKER_TESTS") != "1" {
		t.Skip("set FLOTILLA_DOCKER_TESTS=1 to run Docker integration tests")
	}
	ctx := context.Background()
	be, err := backend.NewDockerBackend(integrationUpstreamer{}, t.Logf)
	if err != nil {
		t.Skipf("docker unavailable: %v", err)
	}
	t.Cleanup(func() {
		if err := be.Close(); err != nil {
			t.Errorf("close docker backend: %v", err)
		}
	})
	cli, err := client.NewClientWithOpts(client.FromEnv, client.WithAPIVersionNegotiation())
	if err != nil {
		t.Fatalf("docker client: %v", err)
	}
	t.Cleanup(func() {
		if err := cli.Close(); err != nil {
			t.Errorf("close docker client: %v", err)
		}
	})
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
	sealer, err := crypto.LoadOrCreateSealer(filepath.Join(dir, "secret.key"))
	if err != nil {
		t.Fatalf("load sealer: %v", err)
	}
	ctrl := NewController(st, be, nil, sealer, nil, nil, t.Logf)
	ctrl.SetBackupsDir(filepath.Join(dir, "backups"))
	p, err := ctrl.CreateProject(ctx, "Docker Data")
	if err != nil {
		t.Fatalf("create project: %v", err)
	}
	envs, err := ctrl.Store().ListEnvironments(ctx, p.ID)
	if err != nil || len(envs) != 1 {
		t.Fatalf("environments = %v err=%v", envs, err)
	}
	env := envs[0]
	sv, err := ctrl.CreateService(ctx, CreateServiceInput{
		ProjectID:     p.ID,
		EnvironmentID: env.ID,
		Name:          "data",
		Type:          store.TypeDatabase,
		Source:        store.SourceImage,
		Image:         "httpd:2.4-alpine",
		ContainerPort: 80,
		HealthPath:    "/",
		DataPath:      "/usr/local/apache2/htdocs",
	})
	if err != nil {
		t.Fatalf("create service: %v", err)
	}
	volName := persistence.VolumeName(sv.ID)
	t.Cleanup(func() {
		if err := be.Destroy(context.Background(), sv.ID); err != nil {
			t.Logf("cleanup destroy: %v", err)
		}
		if err := be.DeleteVolume(context.Background(), backend.VolumeSpec{ServiceID: sv.ID, Name: volName}); err != nil {
			t.Logf("cleanup volume: %v", err)
		}
		if err := be.RemoveNetwork(context.Background(), env.Network); err != nil {
			t.Logf("cleanup network: %v", err)
		}
	})
	if _, err := ctrl.Deploy(ctx, sv.ID); err != nil {
		t.Fatalf("first deploy: %v", err)
	}
	if _, err := cli.VolumeInspect(ctx, volName); err != nil {
		t.Fatalf("inspect volume: %v", err)
	}
	spec := backend.VolumeSpec{ServiceID: sv.ID, Name: volName, DataPath: "/usr/local/apache2/htdocs", Image: "httpd:2.4-alpine"}
	restoreIntegrationMarker(t, be, spec, "v1")
	if _, err := ctrl.Deploy(ctx, sv.ID); err != nil {
		t.Fatalf("redeploy: %v", err)
	}
	backup, err := ctrl.CreateBackup(ctx, sv.ID)
	if err != nil {
		t.Fatalf("create backup: %v", err)
	}
	restoreIntegrationMarker(t, be, spec, "v2")
	op, err := ctrl.StartRestore(ctx, backup.ID)
	if err != nil {
		t.Fatalf("start restore: %v", err)
	}
	final, err := ctrl.WaitOperation(context.Background(), op.ID)
	if err != nil {
		t.Fatalf("wait restore: %v", err)
	}
	if final.Status != lifecycle.OperationSucceeded || final.Kind != lifecycle.OperationRestore {
		t.Fatalf("restore operation = %+v", final)
	}
	var archive bytes.Buffer
	if err := be.ArchiveVolume(ctx, spec, &archive); err != nil {
		t.Fatalf("archive restored volume: %v", err)
	}
	if !bytes.Contains(archive.Bytes(), []byte("v1")) || bytes.Contains(archive.Bytes(), []byte("v2")) {
		t.Fatalf("restored volume does not contain backup state")
	}
	destroy, err := ctrl.StartDestroy(ctx, sv.ID, true)
	if err != nil {
		t.Fatalf("start purge destroy: %v", err)
	}
	destroyed, err := ctrl.WaitOperation(context.Background(), destroy.ID)
	if err != nil {
		t.Fatalf("wait purge destroy: %v", err)
	}
	if destroyed.Status != lifecycle.OperationSucceeded || !destroyed.PurgeData {
		t.Fatalf("destroy operation = %+v", destroyed)
	}
	if _, err := cli.VolumeInspect(ctx, volName); err == nil {
		t.Fatal("volume still exists after purge destroy")
	}
	archivePath, err := persistence.BackupPath(ctrl.BackupsDir(), backup.ID)
	if err != nil {
		t.Fatalf("backup path: %v", err)
	}
	if _, err := os.Stat(archivePath); !os.IsNotExist(err) {
		t.Fatalf("backup archive after purge destroy: %v", err)
	}
}
