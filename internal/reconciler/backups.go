package reconciler

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/flotilla-paas/flotilla-core/internal/backend"
	"github.com/flotilla-paas/flotilla-core/internal/lifecycle"
	"github.com/flotilla-paas/flotilla-core/internal/persistence"
	"github.com/flotilla-paas/flotilla-core/internal/store"
)

func (c *Controller) ensureBackupDir() (string, error) {
	dir := c.backupsDir
	if dir == "" {
		return "", fmt.Errorf("backup directory is not configured")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("create backup directory: %w", err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return "", fmt.Errorf("secure backup directory: %w", err)
	}
	return dir, nil
}

func (c *Controller) backupSpec(ctx context.Context, sv *store.Service) (backend.VolumeSpec, error) {
	engine := sv.Engine
	image := sv.Image
	dataPath := sv.DataPath
	releaseID := sv.ActiveReleaseID
	if releaseID == "" {
		releaseID = sv.DesiredReleaseID
	}
	if releaseID != "" {
		rel, err := c.st.GetRelease(ctx, releaseID)
		if err == nil {
			if rel.Engine != "" {
				engine = rel.Engine
			}
			if rel.Image != "" {
				image = rel.Image
			}
			if rel.DataPath != "" {
				dataPath = rel.DataPath
			}
		} else if !errors.Is(err, store.ErrNotFound) {
			return backend.VolumeSpec{}, err
		}
	}
	resolved, err := persistence.ResolveDataPath(sv.Type, engine, image, dataPath)
	if err != nil {
		return backend.VolumeSpec{}, fmt.Errorf("%w: %v", ErrValidation, err)
	}
	if resolved == "" {
		return backend.VolumeSpec{}, fmt.Errorf("%w: service has no persistent volume", ErrValidation)
	}
	return backend.VolumeSpec{
		ServiceID: sv.ID,
		Name:      persistence.VolumeName(sv.ID),
		DataPath:  resolved,
		Image:     image,
	}, nil
}

func (c *Controller) CreateBackup(ctx context.Context, serviceID store.ServiceID) (*store.Backup, error) {
	unlock := c.lockService(serviceID)
	defer unlock()
	sv, err := c.st.GetService(ctx, serviceID)
	if err != nil {
		return nil, err
	}
	if sv.ActiveReleaseID == "" {
		return nil, fmt.Errorf("%w: service has no active release", ErrValidation)
	}
	spec, err := c.backupSpec(ctx, sv)
	if err != nil {
		return nil, err
	}
	volumes, ok := c.be.(backend.VolumeBackend)
	if !ok {
		return nil, fmt.Errorf("volume backend unavailable")
	}
	dir, err := c.ensureBackupDir()
	if err != nil {
		return nil, err
	}
	backupID := store.BackupID(NewID("bkp"))
	filename, err := persistence.BackupFilename(backupID)
	if err != nil {
		return nil, err
	}
	finalPath, err := persistence.BackupPath(dir, backupID)
	if err != nil {
		return nil, err
	}
	tmp, err := os.CreateTemp(dir, ".backup-*")
	if err != nil {
		return nil, fmt.Errorf("create backup archive: %w", err)
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			if err := os.Remove(tmpName); err != nil && !os.IsNotExist(err) {
				c.logf("remove temporary backup %s: %v", tmpName, err)
			}
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		if closeErr := tmp.Close(); closeErr != nil {
			return nil, errors.Join(fmt.Errorf("secure backup archive: %w", err), closeErr)
		}
		return nil, fmt.Errorf("secure backup archive: %w", err)
	}
	if err := volumes.ArchiveVolume(ctx, spec, tmp); err != nil {
		if closeErr := tmp.Close(); closeErr != nil {
			return nil, errors.Join(fmt.Errorf("archive volume: %w", err), closeErr)
		}
		return nil, fmt.Errorf("archive volume: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		if closeErr := tmp.Close(); closeErr != nil {
			return nil, errors.Join(fmt.Errorf("sync backup archive: %w", err), closeErr)
		}
		return nil, fmt.Errorf("sync backup archive: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return nil, fmt.Errorf("close backup archive: %w", err)
	}
	info, err := os.Stat(tmpName)
	if err != nil {
		return nil, fmt.Errorf("stat backup archive: %w", err)
	}
	if err := os.Rename(tmpName, finalPath); err != nil {
		return nil, fmt.Errorf("install backup archive: %w", err)
	}
	cleanup = false
	if err := os.Chmod(finalPath, 0o600); err != nil {
		if removeErr := os.Remove(finalPath); removeErr != nil {
			return nil, errors.Join(fmt.Errorf("secure backup archive: %w", err), removeErr)
		}
		return nil, fmt.Errorf("secure backup archive: %w", err)
	}
	record := &store.Backup{
		ID:        backupID,
		ServiceID: sv.ID,
		Filename:  filename,
		SizeBytes: info.Size(),
		CreatedAt: time.Now().UTC(),
	}
	if err := c.st.CreateBackup(ctx, record); err != nil {
		if removeErr := os.Remove(finalPath); removeErr != nil {
			return nil, errors.Join(err, removeErr)
		}
		return nil, err
	}
	return record, nil
}

func (c *Controller) ListBackups(ctx context.Context, serviceID store.ServiceID) ([]*store.Backup, error) {
	if serviceID != "" {
		if _, err := c.st.GetService(ctx, serviceID); err != nil {
			return nil, err
		}
	}
	items, err := c.st.ListBackups(ctx, serviceID)
	if err != nil {
		return nil, err
	}
	if items == nil {
		items = []*store.Backup{}
	}
	return items, nil
}

func (c *Controller) GetBackup(ctx context.Context, backupID store.BackupID) (*store.Backup, error) {
	return c.st.GetBackup(ctx, backupID)
}

func (c *Controller) verifiedBackupPath(b *store.Backup) (string, error) {
	filename, err := persistence.BackupFilename(b.ID)
	if err != nil {
		return "", err
	}
	if b.Filename != filename {
		return "", fmt.Errorf("invalid backup filename")
	}
	return persistence.BackupPath(c.backupsDir, b.ID)
}

func (c *Controller) OpenBackup(ctx context.Context, backupID store.BackupID) (*os.File, *store.Backup, error) {
	b, err := c.st.GetBackup(ctx, backupID)
	if err != nil {
		return nil, nil, err
	}
	archivePath, err := c.verifiedBackupPath(b)
	if err != nil {
		return nil, nil, err
	}
	f, err := os.Open(archivePath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil, store.ErrNotFound
		}
		return nil, nil, err
	}
	return f, b, nil
}

func (c *Controller) DeleteBackup(ctx context.Context, backupID store.BackupID) error {
	b, err := c.st.GetBackup(ctx, backupID)
	if err != nil {
		return err
	}
	archivePath, err := c.verifiedBackupPath(b)
	if err != nil {
		return err
	}
	if err := os.Remove(archivePath); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("delete backup archive: %w", err)
	}
	return c.st.DeleteBackup(ctx, backupID)
}

func (c *Controller) StartRestore(ctx context.Context, backupID store.BackupID, opts ...OperationOptions) (*store.Operation, error) {
	options := firstOperationOptions(opts)
	b, err := c.st.GetBackup(ctx, backupID)
	if err != nil {
		return nil, err
	}
	unlock := c.lockService(b.ServiceID)
	defer unlock()
	b, err = c.st.GetBackup(ctx, backupID)
	if err != nil {
		return nil, err
	}
	sv, err := c.st.GetService(ctx, b.ServiceID)
	if err != nil {
		return nil, err
	}
	if sv.ActiveReleaseID == "" {
		return nil, fmt.Errorf("%w: service has no active release", ErrValidation)
	}
	if _, err := c.backupSpec(ctx, sv); err != nil {
		return nil, err
	}
	archivePath, err := c.verifiedBackupPath(b)
	if err != nil {
		return nil, err
	}
	if _, err := os.Stat(archivePath); err != nil {
		if os.IsNotExist(err) {
			return nil, store.ErrNotFound
		}
		return nil, err
	}
	state, err := c.lifecycleState(ctx, sv, nil)
	if err != nil {
		return nil, err
	}
	opID := lifecycle.OperationID(NewID("op"))
	event := lifecycle.Event{
		Kind:        lifecycle.EventRestore,
		OperationID: opID,
		Stage:       lifecycle.StageQueued,
		Replicas:    sv.Replicas,
		BackupID:    lifecycle.BackupID(b.ID),
	}
	next, _, err := lifecycle.Transition(state, event)
	if err != nil {
		return nil, err
	}
	op, err := c.createOperationFromState(ctx, sv, next.Operation, options, lifecycle.EventRestore, "restore queued")
	if err != nil {
		return nil, err
	}
	go c.executeOperation(op.ID)
	return op, nil
}

func (c *Controller) restoreRelease(ctx context.Context, sv *store.Service, releaseID store.ReleaseID) error {
	rel, err := c.st.GetRelease(ctx, releaseID)
	if err != nil {
		return err
	}
	env, err := c.envFromSnapshot(rel.EnvSnapshot)
	if err != nil {
		return err
	}
	if rel.EnvSnapshot == "" {
		env, err = c.envMap(ctx, sv.ID)
		if err != nil {
			return err
		}
	}
	_, err = c.convergeRelease(ctx, sv, rel, env)
	return err
}

func (c *Controller) performRestore(ctx context.Context, op *store.Operation) error {
	b, err := c.st.GetBackup(ctx, op.BackupID)
	if err != nil {
		return err
	}
	sv, err := c.st.GetService(ctx, op.ServiceID)
	if err != nil {
		return err
	}
	spec, err := c.backupSpec(ctx, sv)
	if err != nil {
		return err
	}
	volumes, ok := c.be.(backend.VolumeBackend)
	if !ok {
		return fmt.Errorf("volume backend unavailable")
	}
	archivePath, err := c.verifiedBackupPath(b)
	if err != nil {
		return err
	}
	archive, err := os.Open(archivePath)
	if err != nil {
		if os.IsNotExist(err) {
			return store.ErrNotFound
		}
		return err
	}
	defer func() {
		if err := archive.Close(); err != nil {
			c.logf("close backup archive: %v", err)
		}
	}()
	dir, err := c.ensureBackupDir()
	if err != nil {
		return err
	}
	safety, err := os.CreateTemp(dir, ".restore-*")
	if err != nil {
		return fmt.Errorf("create restore safety archive: %w", err)
	}
	safetyPath := safety.Name()
	defer func() {
		if err := os.Remove(safetyPath); err != nil && !os.IsNotExist(err) {
			c.logf("remove restore safety archive: %v", err)
		}
	}()
	if err := safety.Chmod(0o600); err != nil {
		if closeErr := safety.Close(); closeErr != nil {
			return errors.Join(fmt.Errorf("secure restore safety archive: %w", err), closeErr)
		}
		return fmt.Errorf("secure restore safety archive: %w", err)
	}
	if err := volumes.ArchiveVolume(ctx, spec, safety); err != nil {
		if closeErr := safety.Close(); closeErr != nil {
			return errors.Join(fmt.Errorf("archive current volume: %w", err), closeErr)
		}
		return fmt.Errorf("archive current volume: %w", err)
	}
	if err := safety.Close(); err != nil {
		return fmt.Errorf("close restore safety archive: %w", err)
	}
	if err := c.be.Destroy(ctx, op.ServiceID); err != nil {
		return fmt.Errorf("stop service for restore: %w", err)
	}
	restoreErr := volumes.RestoreVolume(ctx, spec, archive)
	if restoreErr != nil {
		sre := c.reopenSafety(ctx, volumes, spec, safetyPath)
		if sre != nil {
			c.logf("restore safety archive for service %s: %v", sv.ID, sre)
			return fmt.Errorf("restore volume: %w", errors.Join(restoreErr, sre))
		}
		return fmt.Errorf("restore volume: %w", restoreErr)
	}
	if err := c.restoreRelease(ctx, sv, op.TargetReleaseID); err != nil {
		restartErr := err
		safetyFile, openErr := os.Open(safetyPath)
		if openErr != nil {
			return fmt.Errorf("restart service: %w", errors.Join(restartErr, openErr))
		}
		sre := volumes.RestoreVolume(ctx, spec, safetyFile)
		if closeErr := safetyFile.Close(); closeErr != nil && sre == nil {
			sre = closeErr
		}
		if sre != nil {
			c.logf("restore safety archive for service %s: %v", sv.ID, sre)
			return fmt.Errorf("restart service: %w", errors.Join(restartErr, sre))
		}
		if rerr := c.restoreRelease(ctx, sv, op.TargetReleaseID); rerr != nil {
			c.logf("restart service after restore failure %s: %v", sv.ID, rerr)
		}
		return fmt.Errorf("restart service: %w", restartErr)
	}
	return nil
}

func (c *Controller) reopenSafety(ctx context.Context, volumes backend.VolumeBackend, spec backend.VolumeSpec, safetyPath string) error {
	f, err := os.Open(safetyPath)
	if err != nil {
		return err
	}
	restoreErr := volumes.RestoreVolume(ctx, spec, f)
	closeErr := f.Close()
	return errors.Join(restoreErr, closeErr)
}
