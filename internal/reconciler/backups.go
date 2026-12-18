package reconciler

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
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

func (c *Controller) archiveVolumeToTemp(ctx context.Context, dir, pattern string, serviceID store.ServiceID, spec backend.VolumeSpec, restartOnError func() error) (string, int64, error) {
	tmp, err := os.CreateTemp(dir, pattern)
	if err != nil {
		return "", 0, fmt.Errorf("create archive: %w", err)
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			if err := os.Remove(tmpName); err != nil && !os.IsNotExist(err) {
				c.logf("remove temporary archive %s: %v", tmpName, err)
			}
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		closeErr := tmp.Close()
		return "", 0, errors.Join(fmt.Errorf("secure archive: %w", err), closeErr)
	}
	if err := c.be.Destroy(ctx, serviceID); err != nil {
		closeErr := tmp.Close()
		return "", 0, errors.Join(fmt.Errorf("stop service: %w", err), closeErr)
	}
	var archiveErr error
	if err := c.be.ArchiveVolume(ctx, spec, tmp); err != nil {
		archiveErr = fmt.Errorf("archive volume: %w", err)
		if closeErr := tmp.Close(); closeErr != nil {
			archiveErr = errors.Join(archiveErr, closeErr)
		}
	} else if err := tmp.Sync(); err != nil {
		archiveErr = fmt.Errorf("sync archive: %w", err)
		if closeErr := tmp.Close(); closeErr != nil {
			archiveErr = errors.Join(archiveErr, closeErr)
		}
	} else if err := tmp.Close(); err != nil {
		archiveErr = fmt.Errorf("close archive: %w", err)
	}
	if archiveErr != nil {
		if restartErr := restartOnError(); restartErr != nil {
			return "", 0, errors.Join(archiveErr, fmt.Errorf("restart service: %w", restartErr))
		}
		return "", 0, archiveErr
	}
	info, err := os.Stat(tmpName)
	if err != nil {
		statErr := fmt.Errorf("stat archive: %w", err)
		if restartErr := restartOnError(); restartErr != nil {
			return "", 0, errors.Join(statErr, fmt.Errorf("restart service: %w", restartErr))
		}
		return "", 0, statErr
	}
	cleanup = false
	return tmpName, info.Size(), nil
}

func (c *Controller) CreateBackup(ctx context.Context, serviceID store.ServiceID) (*store.Backup, error) {
	unlock := c.lockService(serviceID)
	defer unlock()
	sv, err := c.st.GetService(ctx, serviceID)
	if err != nil {
		return nil, err
	}
	if err := c.ensureNoActiveOperation(ctx, serviceID); err != nil {
		return nil, err
	}
	if sv.ActiveReleaseID == "" {
		return nil, fmt.Errorf("%w: service has no active release", ErrValidation)
	}
	spec, err := c.backupSpec(ctx, sv)
	if err != nil {
		return nil, err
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
	opCtx := context.WithoutCancel(ctx)
	tmpName, size, err := c.archiveVolumeToTemp(opCtx, dir, ".backup-*", serviceID, spec, func() error {
		return c.restartOnRelease(opCtx, sv, sv.ActiveReleaseID)
	})
	if err != nil {
		return nil, err
	}
	installed := false
	defer func() {
		if !installed {
			if err := os.Remove(tmpName); err != nil && !os.IsNotExist(err) {
				c.logf("remove temporary backup %s: %v", tmpName, err)
			}
		}
	}()
	if err := c.restartOnRelease(opCtx, sv, sv.ActiveReleaseID); err != nil {
		return nil, fmt.Errorf("restart service after backup: %w", err)
	}
	if err := os.Rename(tmpName, finalPath); err != nil {
		return nil, fmt.Errorf("install backup archive: %w", err)
	}
	installed = true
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
		SizeBytes: size,
		CreatedAt: time.Now().UTC(),
	}
	if err := c.st.CreateBackup(opCtx, record); err != nil {
		if removeErr := os.Remove(finalPath); removeErr != nil {
			return nil, errors.Join(err, removeErr)
		}
		return nil, err
	}
	return record, nil
}

func (c *Controller) ListBackups(ctx context.Context, serviceID store.ServiceID) ([]*store.Backup, error) {
	items, err := c.st.ListBackups(ctx, serviceID)
	if err != nil {
		return nil, err
	}
	if serviceID != "" && len(items) == 0 {
		if _, err := c.st.GetService(ctx, serviceID); err != nil {
			return nil, err
		}
	}
	if items == nil {
		items = []*store.Backup{}
	}
	return items, nil
}

func (c *Controller) GetBackup(ctx context.Context, backupID store.BackupID) (*store.Backup, error) {
	b, err := c.st.GetBackup(ctx, backupID)
	if err != nil {
		return nil, err
	}
	if _, err := c.verifiedBackupPath(b); err != nil {
		return nil, err
	}
	return b, nil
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
	unlock := c.lockService(b.ServiceID)
	defer unlock()
	b, err = c.st.GetBackup(ctx, backupID)
	if err != nil {
		return err
	}
	if err := c.ensureNoActiveOperation(ctx, b.ServiceID); err != nil {
		return err
	}
	archivePath, err := c.verifiedBackupPath(b)
	if err != nil {
		return err
	}
	if err := os.Remove(archivePath); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("delete backup archive: %w", err)
	}
	if err := c.st.DeleteBackup(ctx, backupID); err != nil {
		return err
	}
	return nil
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
	if err := c.ensureNoActiveOperation(ctx, b.ServiceID); err != nil {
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

func (c *Controller) restartOnRelease(ctx context.Context, sv *store.Service, releaseID store.ReleaseID) error {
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

func (c *Controller) restoreSafetyPath(dir string, opID lifecycle.OperationID) string {
	sum := sha256.Sum256([]byte(opID))
	return filepath.Join(dir, fmt.Sprintf(".restore-%x.tar", sum[:]))
}

func (c *Controller) recoverInterruptedRestore(ctx context.Context, sv *store.Service, op *store.Operation) {
	dir, err := c.ensureBackupDir()
	if err != nil {
		c.logf("recover interrupted restore directory: %v", err)
		return
	}
	safetyPath := c.restoreSafetyPath(dir, op.ID)
	if _, err := os.Stat(safetyPath); err != nil {
		if !os.IsNotExist(err) {
			c.logf("stat interrupted restore safety archive for service %s: %v", sv.ID, err)
		}
		return
	}
	spec, err := c.backupSpec(ctx, sv)
	if err != nil {
		c.logf("resolve interrupted restore volume for service %s: %v", sv.ID, err)
		return
	}
	if err := c.reopenSafety(ctx, spec, safetyPath); err != nil {
		c.logf("recover interrupted restore safety archive for service %s: %v", sv.ID, err)
		return
	}
	if err := os.Remove(safetyPath); err != nil && !os.IsNotExist(err) {
		c.logf("remove recovered restore safety archive: %v", err)
	}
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
	safetyPath := c.restoreSafetyPath(dir, op.ID)
	if err := os.Remove(safetyPath); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("remove stale restore safety archive: %w", err)
	}
	tmpPath, _, err := c.archiveVolumeToTemp(ctx, dir, ".restore-*", op.ServiceID, spec, func() error {
		return c.restartOnRelease(ctx, sv, op.TargetReleaseID)
	})
	if err != nil {
		return err
	}
	if err := os.Rename(tmpPath, safetyPath); err != nil {
		if removeErr := os.Remove(tmpPath); removeErr != nil && !os.IsNotExist(removeErr) {
			c.logf("remove temporary restore safety archive: %v", removeErr)
		}
		installErr := fmt.Errorf("install restore safety archive: %w", err)
		if restartErr := c.restartOnRelease(ctx, sv, op.TargetReleaseID); restartErr != nil {
			return errors.Join(installErr, fmt.Errorf("restart service: %w", restartErr))
		}
		return installErr
	}
	if err := c.be.RestoreVolume(ctx, spec, archive); err != nil {
		restoreErr := fmt.Errorf("restore volume: %w", err)
		safetyErr := c.reopenSafety(ctx, spec, safetyPath)
		if safetyErr != nil {
			safetyErr = fmt.Errorf("restore safety archive for service %s: %w", sv.ID, safetyErr)
		} else {
			c.removeSafetyArchive(safetyPath)
		}
		restartErr := c.restartOnRelease(ctx, sv, op.TargetReleaseID)
		if restartErr != nil {
			restartErr = fmt.Errorf("restart service after restore failure: %w", restartErr)
		}
		return errors.Join(restoreErr, safetyErr, restartErr)
	}
	if err := c.restartOnRelease(ctx, sv, op.TargetReleaseID); err != nil {
		restartErr := fmt.Errorf("restart service: %w", err)
		safetyErr := c.reopenSafety(ctx, spec, safetyPath)
		if safetyErr != nil {
			safetyErr = fmt.Errorf("restore safety archive for service %s: %w", sv.ID, safetyErr)
		} else {
			c.removeSafetyArchive(safetyPath)
		}
		recoveryErr := c.restartOnRelease(ctx, sv, op.TargetReleaseID)
		if recoveryErr != nil {
			recoveryErr = fmt.Errorf("restart service after restore failure: %w", recoveryErr)
		}
		return errors.Join(restartErr, safetyErr, recoveryErr)
	}
	c.removeSafetyArchive(safetyPath)
	return nil
}

func (c *Controller) removeSafetyArchive(safetyPath string) {
	if err := os.Remove(safetyPath); err != nil && !os.IsNotExist(err) {
		c.logf("remove restore safety archive: %v", err)
	}
}

func (c *Controller) reopenSafety(ctx context.Context, spec backend.VolumeSpec, safetyPath string) error {
	f, err := os.Open(safetyPath)
	if err != nil {
		return err
	}
	restoreErr := c.be.RestoreVolume(ctx, spec, f)
	closeErr := f.Close()
	return errors.Join(restoreErr, closeErr)
}
