package reconciler

import (
	"context"
	"errors"
	"os"
	"testing"

	"github.com/flotilla-paas/flotilla-core/internal/lifecycle"
	"github.com/flotilla-paas/flotilla-core/internal/persistence"
	"github.com/flotilla-paas/flotilla-core/internal/store"
)

func createDatabaseService(t *testing.T, ctrl *Controller, engine store.EngineType, image, dataPath string) *store.Service {
	t.Helper()
	ctx := context.Background()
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
		Name:          "DB",
		Type:          store.TypeDatabase,
		Source:        store.SourceImage,
		Image:         image,
		Engine:        engine,
		DataPath:      dataPath,
	})
	if err != nil {
		t.Fatalf("create database service: %v", err)
	}
	return sv
}

func TestDatabaseDestroyRequiresPurge(t *testing.T) {
	ctx := context.Background()
	ctrl, be := newTestController(t)
	sv := createDatabaseService(t, ctrl, store.EngineRedis, "redis:7", "")
	if _, err := ctrl.StartDestroy(ctx, sv.ID, false); !errors.Is(err, ErrValidation) {
		t.Fatalf("database destroy without purge error = %v, want validation", err)
	}
	if be.destroyCalls != 0 || len(be.deleteVolumes) != 0 {
		t.Fatalf("destroy calls=%d deleteVolumes=%v, want none", be.destroyCalls, be.deleteVolumes)
	}
	op, err := ctrl.StartDestroy(ctx, sv.ID, true)
	if err != nil {
		t.Fatalf("start purge destroy: %v", err)
	}
	final, err := ctrl.WaitOperation(context.Background(), op.ID)
	if err != nil {
		t.Fatalf("wait purge destroy: %v", err)
	}
	if final.Status != lifecycle.OperationSucceeded || !final.PurgeData {
		t.Fatalf("destroy operation = %+v", final)
	}
	if be.destroyCalls != 1 {
		t.Fatalf("destroy calls = %d, want 1", be.destroyCalls)
	}
	if len(be.deleteVolumes) != 1 || be.deleteVolumes[0] != persistence.VolumeName(sv.ID) {
		t.Fatalf("delete volumes = %v, want %q", be.deleteVolumes, persistence.VolumeName(sv.ID))
	}
}

func TestBackupLifecycleAndRestoreOperation(t *testing.T) {
	ctx := context.Background()
	ctrl, be := newTestController(t)
	dir := t.TempDir()
	ctrl.SetBackupsDir(dir)
	be.archiveData = []byte("backup-content")
	sv := createDatabaseService(t, ctrl, store.EnginePostgres, "postgres:16", "")
	if _, err := ctrl.Deploy(ctx, sv.ID); err != nil {
		t.Fatalf("deploy: %v", err)
	}
	backup, err := ctrl.CreateBackup(ctx, sv.ID)
	if err != nil {
		t.Fatalf("create backup: %v", err)
	}
	if backup.ID == "" || backup.ServiceID != sv.ID || backup.Filename == "" || backup.SizeBytes != int64(len(be.archiveData)) {
		t.Fatalf("backup = %+v", backup)
	}
	archivePath, err := persistence.BackupPath(dir, backup.ID)
	if err != nil {
		t.Fatalf("backup path: %v", err)
	}
	info, err := os.Stat(archivePath)
	if err != nil {
		t.Fatalf("stat archive: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("archive mode = %o, want 600", info.Mode().Perm())
	}
	dirInfo, err := os.Stat(dir)
	if err != nil {
		t.Fatalf("stat backup dir: %v", err)
	}
	if dirInfo.Mode().Perm() != 0o700 {
		t.Fatalf("backup dir mode = %o, want 700", dirInfo.Mode().Perm())
	}
	content, err := os.ReadFile(archivePath)
	if err != nil || string(content) != "backup-content" {
		t.Fatalf("archive content = %q err=%v", content, err)
	}
	items, err := ctrl.ListBackups(ctx, sv.ID)
	if err != nil || len(items) != 1 || items[0].ID != backup.ID {
		t.Fatalf("list backups = %+v err=%v", items, err)
	}
	op, err := ctrl.StartRestore(ctx, backup.ID)
	if err != nil {
		t.Fatalf("start restore: %v", err)
	}
	final, err := ctrl.WaitOperation(context.Background(), op.ID)
	if err != nil {
		t.Fatalf("wait restore: %v", err)
	}
	if final.Status != lifecycle.OperationSucceeded || final.Kind != lifecycle.OperationRestore || final.BackupID != backup.ID {
		t.Fatalf("restore operation = %+v", final)
	}
	if string(be.restoredData) != "backup-content" {
		t.Fatalf("restored data = %q", be.restoredData)
	}
	if be.reconcileCalls == 0 {
		t.Fatal("restore did not reconcile service")
	}
	if err := ctrl.DeleteBackup(ctx, backup.ID); err != nil {
		t.Fatalf("delete backup: %v", err)
	}
	if _, err := os.Stat(archivePath); !os.IsNotExist(err) {
		t.Fatalf("archive still exists after delete: %v", err)
	}
	if _, err := ctrl.GetBackup(ctx, backup.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("get deleted backup error = %v, want not found", err)
	}
}

func TestRestoreFailureReportsAndKeepsServiceRecoverable(t *testing.T) {
	ctx := context.Background()
	ctrl, be := newTestController(t)
	ctrl.SetBackupsDir(t.TempDir())
	be.archiveData = []byte("backup-content")
	sv := createDatabaseService(t, ctrl, store.EngineRedis, "redis:7", "")
	if _, err := ctrl.Deploy(ctx, sv.ID); err != nil {
		t.Fatalf("deploy: %v", err)
	}
	backup, err := ctrl.CreateBackup(ctx, sv.ID)
	if err != nil {
		t.Fatalf("create backup: %v", err)
	}
	be.failRestore = errors.New("restore failed")
	op, err := ctrl.StartRestore(ctx, backup.ID)
	if err != nil {
		t.Fatalf("start restore: %v", err)
	}
	final, err := ctrl.WaitOperation(context.Background(), op.ID)
	if err == nil || final.Status != lifecycle.OperationFailed || final.Message == "" {
		t.Fatalf("restore failure final=%+v err=%v", final, err)
	}
	if _, gerr := ctrl.Store().GetService(ctx, sv.ID); gerr != nil {
		t.Fatalf("service lost after failed restore: %v", gerr)
	}
}

func TestDestroyPurgesBackupArchives(t *testing.T) {
	ctx := context.Background()
	ctrl, be := newTestController(t)
	ctrl.SetBackupsDir(t.TempDir())
	be.archiveData = []byte("backup-content")
	sv := createDatabaseService(t, ctrl, store.EnginePostgres, "postgres:16", "")
	if _, err := ctrl.Deploy(ctx, sv.ID); err != nil {
		t.Fatalf("deploy: %v", err)
	}
	backup, err := ctrl.CreateBackup(ctx, sv.ID)
	if err != nil {
		t.Fatalf("create backup: %v", err)
	}
	archivePath, err := persistence.BackupPath(ctrl.BackupsDir(), backup.ID)
	if err != nil {
		t.Fatalf("backup path: %v", err)
	}
	if err := ctrl.Destroy(ctx, sv.ID); !errors.Is(err, ErrValidation) {
		t.Fatalf("controller database destroy error = %v, want validation", err)
	}
	op, err := ctrl.StartDestroy(ctx, sv.ID, true)
	if err != nil {
		t.Fatalf("start purge destroy: %v", err)
	}
	if _, err := ctrl.WaitOperation(context.Background(), op.ID); err != nil {
		t.Fatalf("wait purge destroy: %v", err)
	}
	if _, err := os.Stat(archivePath); !os.IsNotExist(err) {
		t.Fatalf("backup archive after destroy: %v", err)
	}
	if len(be.deleteVolumes) != 1 || be.deleteVolumes[0] != persistence.VolumeName(sv.ID) {
		t.Fatalf("delete volumes = %v, want %q", be.deleteVolumes, persistence.VolumeName(sv.ID))
	}
}

func TestPurgeNonDatabaseDeletesExplicitVolume(t *testing.T) {
	ctx := context.Background()
	ctrl, be := newTestController(t)
	p, err := ctrl.CreateProject(ctx, "Web")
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
		Name:          "web",
		Type:          store.TypeWeb,
		Source:        store.SourceImage,
		Image:         "busybox",
		DataPath:      "/data",
	})
	if err != nil {
		t.Fatalf("create web service: %v", err)
	}
	op, err := ctrl.StartDestroy(ctx, sv.ID, true)
	if err != nil {
		t.Fatalf("start purge destroy: %v", err)
	}
	if _, err := ctrl.WaitOperation(context.Background(), op.ID); err != nil {
		t.Fatalf("wait purge destroy: %v", err)
	}
	if len(be.deleteVolumes) != 1 || be.deleteVolumes[0] != persistence.VolumeName(sv.ID) {
		t.Fatalf("delete volumes = %v, want %q", be.deleteVolumes, persistence.VolumeName(sv.ID))
	}
}

func TestBackupStopsAndRestartsService(t *testing.T) {
	ctx := context.Background()
	ctrl, be := newTestController(t)
	ctrl.SetBackupsDir(t.TempDir())
	be.archiveData = []byte("backup-content")
	sv := createDatabaseService(t, ctrl, store.EngineRedis, "redis:7", "")
	if _, err := ctrl.Deploy(ctx, sv.ID); err != nil {
		t.Fatalf("deploy: %v", err)
	}
	reconcileBefore := be.reconcileCalls
	if _, err := ctrl.CreateBackup(ctx, sv.ID); err != nil {
		t.Fatalf("create backup: %v", err)
	}
	if be.destroyCalls != 1 {
		t.Fatalf("destroy calls during backup = %d, want 1", be.destroyCalls)
	}
	if be.reconcileCalls <= reconcileBefore {
		t.Fatal("backup did not restart service")
	}
}
