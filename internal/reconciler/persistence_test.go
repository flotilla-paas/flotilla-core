package reconciler

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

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
	dir := t.TempDir()
	ctrl.SetBackupsDir(dir)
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
	if _, statErr := os.Stat(ctrl.restoreSafetyPath(dir, op.ID)); statErr != nil {
		t.Fatalf("safety archive after failed recovery: %v", statErr)
	}
}

func TestDestroyRetainsBackupArchives(t *testing.T) {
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
	if _, err := os.Stat(archivePath); err != nil {
		t.Fatalf("backup archive after destroy: %v", err)
	}
	got, err := ctrl.GetBackup(ctx, backup.ID)
	if err != nil || got.ID != backup.ID || got.ServiceID != sv.ID {
		t.Fatalf("backup metadata after destroy = %+v err=%v", got, err)
	}
	items, err := ctrl.ListBackups(ctx, sv.ID)
	if err != nil || len(items) != 1 || items[0].ID != backup.ID {
		t.Fatalf("list backups after destroy = %+v err=%v", items, err)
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

func TestNonDatabaseDestroyDeletesExplicitVolumeWithoutPurge(t *testing.T) {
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
	op, err := ctrl.StartDestroy(ctx, sv.ID, false)
	if err != nil {
		t.Fatalf("start destroy: %v", err)
	}
	if _, err := ctrl.WaitOperation(context.Background(), op.ID); err != nil {
		t.Fatalf("wait destroy: %v", err)
	}
	if len(be.deleteVolumes) != 1 || be.deleteVolumes[0] != persistence.VolumeName(sv.ID) {
		t.Fatalf("delete volumes = %v, want %q", be.deleteVolumes, persistence.VolumeName(sv.ID))
	}
}

func TestBackupSurvivesRequestCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	ctrl, be := newTestController(t)
	ctrl.SetBackupsDir(t.TempDir())
	be.archiveData = []byte("backup-content")
	sv := createDatabaseService(t, ctrl, store.EngineRedis, "redis:7", "")
	if _, err := ctrl.Deploy(ctx, sv.ID); err != nil {
		t.Fatalf("deploy: %v", err)
	}
	reconcileBefore := be.reconcileCalls
	be.onDestroy = cancel
	if _, err := ctrl.CreateBackup(ctx, sv.ID); err != nil {
		t.Fatalf("create backup with cancelled request: %v", err)
	}
	if be.reconcileCalls <= reconcileBefore {
		t.Fatal("cancelled backup request left service stopped")
	}
}

func TestRecoverInterruptedRestoreUsesSafetyArchive(t *testing.T) {
	ctx := context.Background()
	ctrl, be := newTestController(t)
	dir := t.TempDir()
	ctrl.SetBackupsDir(dir)
	be.archiveData = []byte("safety-state")
	sv := createDatabaseService(t, ctrl, store.EngineRedis, "redis:7", "")
	if _, err := ctrl.Deploy(ctx, sv.ID); err != nil {
		t.Fatalf("deploy: %v", err)
	}
	backup, err := ctrl.CreateBackup(ctx, sv.ID)
	if err != nil {
		t.Fatalf("create backup: %v", err)
	}
	opID := lifecycle.OperationID(NewID("op"))
	safetyPath := ctrl.restoreSafetyPath(dir, opID)
	if err := os.WriteFile(safetyPath, []byte("safety-state"), 0o600); err != nil {
		t.Fatalf("write safety archive: %v", err)
	}
	now := time.Now().UTC()
	op := &store.Operation{
		ID:              opID,
		BackupID:        backup.ID,
		ServiceID:       sv.ID,
		ProjectID:       sv.ProjectID,
		EnvironmentID:   sv.EnvironmentID,
		Kind:            lifecycle.OperationRestore,
		Status:          lifecycle.OperationRunning,
		Stage:           lifecycle.StageStartup,
		Progress:        lifecycle.Progress{Stage: lifecycle.StageStartup},
		TargetReleaseID: sv.ActiveReleaseID,
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	if err := ctrl.Store().CreateOperation(ctx, op); err != nil {
		t.Fatalf("create restore operation: %v", err)
	}
	be.restoredData = []byte("partial-state")
	if err := ctrl.RecoverInterrupted(ctx); err != nil {
		t.Fatalf("recover interrupted: %v", err)
	}
	if string(be.restoredData) != "safety-state" {
		t.Fatalf("recovered volume = %q, want safety-state", be.restoredData)
	}
	if _, err := os.Stat(safetyPath); !os.IsNotExist(err) {
		t.Fatalf("safety archive after recovery: %v", err)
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

func TestPurgeDestroyDeletesVolumeAfterServiceRemoval(t *testing.T) {
	ctx := context.Background()
	ctrl, be := newTestController(t)
	sv := createDatabaseService(t, ctrl, store.EnginePostgres, "postgres:16", "")
	if _, err := ctrl.Deploy(ctx, sv.ID); err != nil {
		t.Fatalf("deploy: %v", err)
	}
	var deleteErr error
	be.onDeleteVolume = func() {
		_, deleteErr = ctrl.Store().GetService(ctx, sv.ID)
	}
	op, err := ctrl.StartDestroy(ctx, sv.ID, true)
	if err != nil {
		t.Fatalf("start purge destroy: %v", err)
	}
	if _, err := ctrl.WaitOperation(context.Background(), op.ID); err != nil {
		t.Fatalf("wait purge destroy: %v", err)
	}
	if !errors.Is(deleteErr, store.ErrNotFound) {
		t.Fatalf("service at volume deletion error = %v, want not found", deleteErr)
	}
}

func TestPurgeDestroyVolumeFailureReportsWithoutResurrection(t *testing.T) {
	ctx := context.Background()
	ctrl, be := newTestController(t)
	sv := createDatabaseService(t, ctrl, store.EnginePostgres, "postgres:16", "")
	if _, err := ctrl.Deploy(ctx, sv.ID); err != nil {
		t.Fatalf("deploy: %v", err)
	}
	be.deleteVolumeErr = errors.New("volume delete failed")
	op, err := ctrl.StartDestroy(ctx, sv.ID, true)
	if err != nil {
		t.Fatalf("start purge destroy: %v", err)
	}
	final, err := ctrl.WaitOperation(context.Background(), op.ID)
	if err == nil || final.Status != lifecycle.OperationFailed {
		t.Fatalf("destroy final=%+v err=%v, want failure", final, err)
	}
	if _, gerr := ctrl.Store().GetService(ctx, sv.ID); !errors.Is(gerr, store.ErrNotFound) {
		t.Fatalf("service after failed volume delete = %v, want not found", gerr)
	}
}

func TestDeleteEnvironmentPurgesDatabaseService(t *testing.T) {
	ctx := context.Background()
	ctrl, be := newTestController(t)
	p, err := ctrl.CreateProject(ctx, "Data")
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
		Name:          "DB",
		Type:          store.TypeDatabase,
		Source:        store.SourceImage,
		Image:         "postgres:16",
		Engine:        store.EnginePostgres,
	})
	if err != nil {
		t.Fatalf("create database service: %v", err)
	}
	if err := ctrl.DeleteEnvironment(ctx, env.ID); err != nil {
		t.Fatalf("delete environment: %v", err)
	}
	if _, gerr := ctrl.Store().GetService(ctx, sv.ID); !errors.Is(gerr, store.ErrNotFound) {
		t.Fatalf("service after environment delete = %v, want not found", gerr)
	}
	if len(be.deleteVolumes) != 1 || be.deleteVolumes[0] != persistence.VolumeName(sv.ID) {
		t.Fatalf("delete volumes = %v, want %q", be.deleteVolumes, persistence.VolumeName(sv.ID))
	}
}
