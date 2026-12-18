package api

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"testing"

	"github.com/flotilla-paas/flotilla-core/internal/backend"
	"github.com/flotilla-paas/flotilla-core/internal/persistence"
	"github.com/flotilla-paas/flotilla-core/internal/store"
)

type volumeStubBackend struct {
	stubBackend
	archiveData  []byte
	restoredData []byte
	deleted      []string
	restoreErr   error
}

func (v *volumeStubBackend) ArchiveVolume(_ context.Context, _ backend.VolumeSpec, dst io.Writer) error {
	_, err := dst.Write(v.archiveData)
	return err
}

func (v *volumeStubBackend) RestoreVolume(_ context.Context, _ backend.VolumeSpec, src io.Reader) error {
	if v.restoreErr != nil {
		return v.restoreErr
	}
	data, err := io.ReadAll(src)
	if err != nil {
		return err
	}
	v.restoredData = data
	return nil
}

func (v *volumeStubBackend) DeleteVolume(_ context.Context, spec backend.VolumeSpec) error {
	v.deleted = append(v.deleted, spec.Name)
	return nil
}

func newVolumeAPI(t *testing.T) (http.Handler, *Server, *volumeStubBackend) {
	t.Helper()
	be := &volumeStubBackend{archiveData: []byte("state")}
	srv, token := newTestServerWithBackend(t, be)
	srv.ctrl.SetBackupsDir(t.TempDir())
	return bearerHandler{Handler: srv.Handler(), token: token}, srv, be
}

func TestPersistenceAPIValidation(t *testing.T) {
	h := newTestAPI(t)
	_, env := createProject(t, h, "Demo")
	cases := []string{
		`{"name":"db","type":"database","source":"image","image":"postgres:16","engine":"oracle"}`,
		`{"name":"db","type":"database","source":"image","image":"postgres:16","engine":"postgres","data_path":"relative/data"}`,
		`{"name":"db","type":"database","source":"image","image":"postgres:16","engine":"postgres","data_path":"/var/../etc"}`,
		`{"name":"db","type":"database","source":"image","image":"postgres:16","engine":"postgres","data_path":"/"}`,
		`{"name":"web","type":"web","source":"image","image":"busybox","data_path":"relative"}`,
	}
	for _, body := range cases {
		code, out := doJSON(t, h, http.MethodPost, "/api/v1/environments/"+env+"/services", body)
		if code != http.StatusBadRequest {
			t.Fatalf("create %s status=%d body=%v, want 400", body, code, out)
		}
	}
	code, created := doJSON(t, h, http.MethodPost, "/api/v1/environments/"+env+"/services",
		`{"name":"pg","type":"database","source":"image","image":"postgres:16","engine":"postgres","container_port":5432}`)
	if code != http.StatusCreated {
		t.Fatalf("create postgres status=%d body=%v", code, created)
	}
	ref := created["id"].(string)
	code, patched := doJSON(t, h, http.MethodPatch, "/api/v1/services/"+ref, `{"data_path":"/srv/pg"}`)
	if code != http.StatusOK || patched["data_path"] != "/srv/pg" {
		t.Fatalf("patch data_path status=%d body=%v", code, patched)
	}
	code, out := doJSON(t, h, http.MethodPatch, "/api/v1/services/"+ref, `{"engine":"unknown"}`)
	if code != http.StatusBadRequest {
		t.Fatalf("patch invalid engine status=%d body=%v", code, out)
	}
}

func TestDestroyAPIRejectsDatabaseWithoutPurge(t *testing.T) {
	h, _, be := newVolumeAPI(t)
	_, env := createProject(t, h, "Demo")
	sid := createService(t, h, env, `{"name":"pg","type":"database","source":"image","image":"postgres:16","engine":"postgres","container_port":5432}`)
	code, out := doJSON(t, h, http.MethodDelete, "/api/v1/services/"+sid, `{}`)
	if code != http.StatusBadRequest {
		t.Fatalf("database destroy without purge status=%d body=%v, want 400", code, out)
	}
	code, out = doJSON(t, h, http.MethodGet, "/api/v1/services/"+sid, "")
	if code != http.StatusOK {
		t.Fatalf("service missing after rejected destroy status=%d body=%v", code, out)
	}
	code, out = doJSON(t, h, http.MethodDelete, "/api/v1/services/"+sid, `{"purge_data":true}`)
	if code != http.StatusAccepted {
		t.Fatalf("database destroy with purge status=%d body=%v, want 202", code, out)
	}
	opRef := out["operation_id"].(string)
	final := waitOperationTerminal(t, h, opRef)
	if final["status"] != "succeeded" {
		t.Fatalf("purge operation = %v", final)
	}
	wantVolume := persistence.VolumeName(store.ServiceID(sid))
	if len(be.deleted) != 1 || be.deleted[0] != wantVolume {
		t.Fatalf("deleted volumes = %v, want %q", be.deleted, wantVolume)
	}
	webSID := createService(t, h, env, `{"name":"web","type":"web","source":"image","image":"busybox"}`)
	code, out = doJSON(t, h, http.MethodDelete, "/api/v1/services/"+webSID, `{}`)
	if code != http.StatusAccepted {
		t.Fatalf("non-database destroy status=%d body=%v, want 202", code, out)
	}
	waitOperationTerminal(t, h, out["operation_id"].(string))
}

func TestBackupAPIValidationAndLifecycle(t *testing.T) {
	h, srv, be := newVolumeAPI(t)
	_, env := createProject(t, h, "Demo")
	webSID := createService(t, h, env, `{"name":"web","type":"web","source":"image","image":"busybox"}`)
	code, out := doJSON(t, h, http.MethodPost, "/api/v1/services/"+webSID+"/backups", `{}`)
	if code != http.StatusBadRequest {
		t.Fatalf("backup unknown image status=%d body=%v, want 400", code, out)
	}
	dbSID := createService(t, h, env, `{"name":"cache","type":"database","source":"image","image":"redis:7","engine":"redis","container_port":6379}`)
	code, out = doJSON(t, h, http.MethodPost, "/api/v1/services/"+dbSID+"/backups", `{}`)
	if code != http.StatusBadRequest {
		t.Fatalf("backup undeployed status=%d body=%v, want 400", code, out)
	}
	code, out = doJSON(t, h, http.MethodPost, "/api/v1/backups", `{"service_id":""}`)
	if code != http.StatusBadRequest {
		t.Fatalf("create backup missing service status=%d body=%v, want 400", code, out)
	}
	code, out = doJSON(t, h, http.MethodPost, "/api/v1/services/"+dbSID+"/deploy", "")
	if code != http.StatusAccepted {
		t.Fatalf("deploy status=%d body=%v", code, out)
	}
	waitOperationTerminal(t, h, out["operation_id"].(string))
	code, backup := doJSON(t, h, http.MethodPost, "/api/v1/services/"+dbSID+"/backups", "")
	if code != http.StatusCreated {
		t.Fatalf("create backup status=%d body=%v", code, backup)
	}
	bid := backup["id"].(string)
	if bid[:4] != "bkp_" {
		t.Fatalf("backup id = %q", bid)
	}
	code, list := doJSON(t, h, http.MethodGet, "/api/v1/services/"+dbSID+"/backups", "")
	if code != http.StatusOK || len(list["backups"].([]any)) != 1 {
		t.Fatalf("list backups status=%d body=%v", code, list)
	}
	code, got := doJSON(t, h, http.MethodGet, "/api/v1/backups/"+bid, "")
	if code != http.StatusOK || got["id"] != bid {
		t.Fatalf("get backup status=%d body=%v", code, got)
	}
	rr := doRequest(t, h, http.MethodGet, "/api/v1/backups/"+bid+"/download", "")
	if rr.Code != http.StatusOK || rr.Body.String() != "state" || rr.Header().Get("Content-Type") != "application/x-tar" {
		t.Fatalf("download status=%d body=%q headers=%v", rr.Code, rr.Body.String(), rr.Header())
	}
	archivePath, err := persistence.BackupPath(srv.ctrl.BackupsDir(), store.BackupID(bid))
	if err != nil {
		t.Fatalf("backup path: %v", err)
	}
	info, err := os.Stat(archivePath)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("backup archive stat=%v err=%v", info, err)
	}
	code, restore := doJSON(t, h, http.MethodPost, "/api/v1/backups/"+bid+"/restore", "")
	if code != http.StatusAccepted {
		t.Fatalf("restore status=%d body=%v", code, restore)
	}
	final := waitOperationTerminal(t, h, restore["operation_id"].(string))
	if final["status"] != "succeeded" || final["kind"] != "restore" || final["backup_id"] != bid {
		t.Fatalf("restore operation = %v", final)
	}
	if string(be.restoredData) != "state" {
		t.Fatalf("restored data = %q", be.restoredData)
	}
	code, out = doJSON(t, h, http.MethodDelete, "/api/v1/backups/"+bid, "")
	if code != http.StatusOK {
		t.Fatalf("delete backup status=%d body=%v", code, out)
	}
	if _, err := os.Stat(archivePath); !os.IsNotExist(err) {
		t.Fatalf("archive exists after delete: %v", err)
	}
	code, _ = doJSON(t, h, http.MethodGet, "/api/v1/backups/"+bid, "")
	if code != http.StatusNotFound {
		t.Fatalf("get deleted backup status=%d, want 404", code)
	}
	code, _ = doJSON(t, h, http.MethodPost, "/api/v1/backups/"+bid+"/restore", "")
	if code != http.StatusNotFound {
		t.Fatalf("restore deleted backup status=%d, want 404", code)
	}
	be.restoreErr = errors.New("boom")
	code, backup = doJSON(t, h, http.MethodPost, "/api/v1/backups", `{"service_id":"`+dbSID+`"}`)
	if code != http.StatusCreated {
		t.Fatalf("create second backup status=%d body=%v", code, backup)
	}
	code, restore = doJSON(t, h, http.MethodPost, "/api/v1/backups/"+backup["id"].(string)+"/restore", "")
	if code != http.StatusAccepted {
		t.Fatalf("start failing restore status=%d body=%v", code, restore)
	}
	failed := waitOperationTerminal(t, h, restore["operation_id"].(string))
	if failed["status"] != "failed" || failed["message"] == "" {
		t.Fatalf("failed restore operation = %v", failed)
	}
}
