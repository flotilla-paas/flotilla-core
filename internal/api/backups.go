package api

import (
	"context"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/flotilla-paas/flotilla-core/internal/reconciler"
	"github.com/flotilla-paas/flotilla-core/internal/store"
)

func (s *Server) createServiceBackup(w http.ResponseWriter, r *http.Request) {
	sid := store.ServiceID(r.PathValue("id"))
	backup, err := s.ctrl.CreateBackup(r.Context(), sid)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, backup)
}

func (s *Server) createBackup(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ServiceID store.ServiceID `json:"service_id"`
	}
	if err := decode(r, &body); err != nil || body.ServiceID == "" {
		writeErr(w, r, http.StatusBadRequest, codeInvalid, "service_id is required", nil)
		return
	}
	backup, err := s.ctrl.CreateBackup(r.Context(), body.ServiceID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, backup)
}

func (s *Server) listServiceBackups(w http.ResponseWriter, r *http.Request) {
	sid := store.ServiceID(r.PathValue("id"))
	backups, err := s.ctrl.ListBackups(r.Context(), sid)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writePage(w, r, "backups", pageModels(backups, func(b *store.Backup) (string, time.Time) { return string(b.ID), b.CreatedAt }), true)
}

func (s *Server) listBackups(w http.ResponseWriter, r *http.Request) {
	sid := store.ServiceID(r.URL.Query().Get("service_id"))
	backups, err := s.ctrl.ListBackups(r.Context(), sid)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writePage(w, r, "backups", pageModels(backups, func(b *store.Backup) (string, time.Time) { return string(b.ID), b.CreatedAt }), true)
}

func (s *Server) getBackup(w http.ResponseWriter, r *http.Request) {
	b, err := s.ctrl.GetBackup(r.Context(), store.BackupID(r.PathValue("id")))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, b)
}

func (s *Server) downloadBackup(w http.ResponseWriter, r *http.Request) {
	f, b, err := s.ctrl.OpenBackup(r.Context(), store.BackupID(r.PathValue("id")))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	defer func() {
		if err := f.Close(); err != nil {
			return
		}
	}()
	info, err := f.Stat()
	if err != nil {
		s.fail(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/x-tar")
	w.Header().Set("Content-Disposition", `attachment; filename="`+b.Filename+`"`)
	w.Header().Set("Content-Length", strconv.FormatInt(info.Size(), 10))
	w.WriteHeader(http.StatusOK)
	if _, err := io.Copy(w, f); err != nil {
		return
	}
}

func (s *Server) deleteBackup(w http.ResponseWriter, r *http.Request) {
	if err := s.ctrl.DeleteBackup(r.Context(), store.BackupID(r.PathValue("id"))); err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func (s *Server) restoreBackup(w http.ResponseWriter, r *http.Request) {
	bid := store.BackupID(r.PathValue("id"))
	fp := requestFingerprint("restore_backup", string(bid))
	s.idempotentOperation(w, r, fp, func(ctx context.Context, opts reconciler.OperationOptions) (*store.Operation, error) {
		return s.ctrl.StartRestore(ctx, bid, opts)
	})
}
