package backend

import (
	"archive/tar"
	"bytes"
	"context"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/docker/docker/api/types/container"
	"github.com/flotilla-paas/flotilla-core/internal/persistence"
	"github.com/flotilla-paas/flotilla-core/internal/store"
)

func writeContainerFile(t *testing.T, d *DockerBackend, containerRef, dir, name, content string) {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	hdr := &tar.Header{Name: name, Mode: 0o644, Size: int64(len(content))}
	if err := tw.WriteHeader(hdr); err != nil {
		t.Fatalf("tar header: %v", err)
	}
	if _, err := tw.Write([]byte(content)); err != nil {
		t.Fatalf("tar write: %v", err)
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("tar close: %v", err)
	}
	if err := d.cli.CopyToContainer(context.Background(), containerRef, dir, &buf, container.CopyToContainerOptions{}); err != nil {
		t.Fatalf("copy to container: %v", err)
	}
}

func readContainerFile(t *testing.T, d *DockerBackend, containerRef, filePath string) string {
	t.Helper()
	rc, _, err := d.cli.CopyFromContainer(context.Background(), containerRef, filePath)
	if err != nil {
		t.Fatalf("copy from container: %v", err)
	}
	defer func() {
		if err := rc.Close(); err != nil {
			t.Errorf("close copy stream: %v", err)
		}
	}()
	tr := tar.NewReader(rc)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("read archive: %v", err)
		}
		if strings.TrimPrefix(hdr.Name, "./") == strings.TrimPrefix(filePath[strings.LastIndex(filePath, "/")+1:], "./") {
			data, err := io.ReadAll(tr)
			if err != nil {
				t.Fatalf("read file: %v", err)
			}
			return string(data)
		}
	}
	t.Fatalf("file %s not found in archive", filePath)
	return ""
}

func runningContainerID(t *testing.T, d *DockerBackend, sid store.ServiceID) string {
	t.Helper()
	cs, err := d.listContainers(context.Background(), sid, false)
	if err != nil || len(cs) != 1 {
		t.Fatalf("running containers = %d err=%v", len(cs), err)
	}
	return cs[0].ID
}

func TestDockerVolumePersistenceBackupRestoreAndPurge(t *testing.T) {
	d, _ := integrationBackend(t)
	ctx := context.Background()
	suffix := fmt.Sprintf("%d", time.Now().UnixNano())
	sid := store.ServiceID("svc_vol_" + suffix)
	netName := "flotilla_vol_" + suffix
	volName := persistence.VolumeName(sid)
	t.Cleanup(func() {
		if err := d.Destroy(context.Background(), sid); err != nil {
			t.Logf("cleanup destroy: %v", err)
		}
		if err := d.DeleteVolume(context.Background(), VolumeSpec{ServiceID: sid, Name: volName}); err != nil {
			t.Logf("cleanup volume: %v", err)
		}
		if err := d.cli.NetworkRemove(context.Background(), netName); err != nil {
			t.Logf("cleanup network: %v", err)
		}
	})
	dataPath := "/usr/local/apache2/htdocs"
	base := Intent{
		ServiceID:       sid,
		ProjectID:       "prj_vol",
		EnvironmentID:   "env_vol",
		ServiceSlug:     "volweb",
		ProjectSlug:     "voldemo",
		EnvironmentSlug: "production",
		ReleaseID:       store.ReleaseID("rel_v1_" + suffix),
		Image:           "httpd:2.4-alpine",
		Replicas:        1,
		Env:             map[string]string{"VERSION": "1"},
		Network:         netName,
		ContainerPort:   80,
		HealthPath:      "/",
		DataPath:        dataPath,
		Hostnames:       []string{"vol.example.com"},
	}
	if st, err := d.Reconcile(ctx, base); err != nil || !st.Healthy {
		t.Fatalf("first reconcile state=%+v err=%v", st, err)
	}
	vol, err := d.cli.VolumeInspect(ctx, volName)
	if err != nil {
		t.Fatalf("inspect volume: %v", err)
	}
	if vol.Labels[labelService] != string(sid) || vol.Labels[labelVolume] != "true" {
		t.Fatalf("volume labels = %v", vol.Labels)
	}
	firstContainer := runningContainerID(t, d, sid)
	writeContainerFile(t, d, firstContainer, dataPath, "marker.txt", "first")
	second := base
	second.ReleaseID = store.ReleaseID("rel_v2_" + suffix)
	second.Env = map[string]string{"VERSION": "2"}
	if st, err := d.Reconcile(ctx, second); err != nil || !st.Healthy {
		t.Fatalf("second reconcile state=%+v err=%v", st, err)
	}
	secondContainer := runningContainerID(t, d, sid)
	if secondContainer == firstContainer {
		t.Fatal("redeploy did not replace container")
	}
	if got := readContainerFile(t, d, secondContainer, dataPath+"/marker.txt"); got != "first" {
		t.Fatalf("marker after redeploy = %q, want first", got)
	}
	spec := VolumeSpec{ServiceID: sid, Name: volName, DataPath: dataPath, Image: base.Image}
	var archive bytes.Buffer
	if err := d.ArchiveVolume(ctx, spec, &archive); err != nil {
		t.Fatalf("archive volume: %v", err)
	}
	writeContainerFile(t, d, secondContainer, dataPath, "marker.txt", "second")
	if err := d.RestoreVolume(ctx, spec, bytes.NewReader(archive.Bytes())); err != nil {
		t.Fatalf("restore volume: %v", err)
	}
	if got := readContainerFile(t, d, secondContainer, dataPath+"/marker.txt"); got != "first" {
		t.Fatalf("marker after restore = %q, want first", got)
	}
	if err := d.Destroy(ctx, sid); err != nil {
		t.Fatalf("destroy containers: %v", err)
	}
	if _, err := d.cli.VolumeInspect(ctx, volName); err != nil {
		t.Fatalf("volume missing after non-purge destroy: %v", err)
	}
	if err := d.DeleteVolume(ctx, spec); err != nil {
		t.Fatalf("delete volume: %v", err)
	}
	if _, err := d.cli.VolumeInspect(ctx, volName); err == nil {
		t.Fatal("volume still exists after purge delete")
	}
}
