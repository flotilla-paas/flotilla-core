package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/flotilla-paas/flotilla-core/internal/backend"
	"github.com/flotilla-paas/flotilla-core/internal/crypto"
	"github.com/flotilla-paas/flotilla-core/internal/reconciler"
	"github.com/flotilla-paas/flotilla-core/internal/store"
)

type stubBackend struct{}

func (stubBackend) Reconcile(_ context.Context, intent backend.Intent) (backend.ServiceState, error) {
	return backend.ServiceState{ServiceID: intent.ServiceID, ReleaseID: intent.ReleaseID, Healthy: true}, nil
}

func (stubBackend) Scale(context.Context, backend.Intent) error { return nil }

func (stubBackend) Logs(context.Context, store.ServiceID, bool) (io.ReadCloser, error) {
	return nil, nil
}

func (stubBackend) Metrics(context.Context, store.ServiceID) (backend.ResourceStats, error) {
	return backend.ResourceStats{}, nil
}

func (stubBackend) Rollback(context.Context, store.ServiceID, store.ReleaseID) error { return nil }

func (stubBackend) Destroy(context.Context, store.ServiceID) error { return nil }

func newTestAPI(t *testing.T) http.Handler {
	t.Helper()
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
	ctrl := reconciler.NewController(st, stubBackend{}, nil, sealer, nil, nil, func(string, ...any) {})
	ctrl.SetPublicSuffix("example.com")
	return New(ctrl).Handler()
}

func doJSON(t *testing.T, h http.Handler, method, path, body string) (int, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	out := map[string]any{}
	if rr.Body.Len() > 0 {
		if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil {
			t.Fatalf("%s %s decode response %q: %v", method, path, rr.Body.String(), err)
		}
	}
	return rr.Code, out
}

func setupProjectAndService(t *testing.T, h http.Handler) (string, string) {
	t.Helper()
	code, project := doJSON(t, h, http.MethodPost, "/api/v0/projects", `{"name":"Demo"}`)
	if code != http.StatusCreated {
		t.Fatalf("create project status = %d body = %v", code, project)
	}
	pid := project["id"].(string)
	code, svc := doJSON(t, h, http.MethodPost, "/api/v0/projects/"+pid+"/services",
		`{"name":"web","type":"web","source":"image","image":"busybox:latest","container_port":80}`)
	if code != http.StatusCreated {
		t.Fatalf("create service status = %d body = %v", code, svc)
	}
	return pid, svc["id"].(string)
}

func TestValidationAndErrorStatuses(t *testing.T) {
	h := newTestAPI(t)
	pid, sid := setupProjectAndService(t, h)
	badBodies := []string{
		`{"name":"x","type":"worker","source":"image","image":"x"}`,
		`{"name":"x","type":"web","source":"git"}`,
		`{"name":"x","type":"web","source":"image","image":"x","container_port":70000}`,
		`{"name":"x","type":"web","source":"image","image":"x","health_path":"health"}`,
		`{"name":"x","type":"web","source":"image","container_port":80}`,
	}
	for _, body := range badBodies {
		code, out := doJSON(t, h, http.MethodPost, "/api/v0/projects/"+pid+"/services", body)
		if code != http.StatusBadRequest {
			t.Fatalf("body %s status = %d out = %v", body, code, out)
		}
	}
	code, out := doJSON(t, h, http.MethodPost, "/api/v0/services/"+sid+"/scale", `{"replicas":0}`)
	if code != http.StatusBadRequest {
		t.Fatalf("scale zero status = %d out = %v", code, out)
	}
	code, out = doJSON(t, h, http.MethodPost, "/api/v0/services/"+sid+"/rollback", `{"release_id":"rel_missing"}`)
	if code != http.StatusNotFound {
		t.Fatalf("rollback missing status = %d out = %v", code, out)
	}
	code, out = doJSON(t, h, http.MethodPost, "/api/v0/services/"+sid+"/attach", `{"provider_id":"`+sid+`"}`)
	if code != http.StatusBadRequest {
		t.Fatalf("self attach status = %d out = %v", code, out)
	}
	code, out = doJSON(t, h, http.MethodPut, "/api/v0/services/"+sid+"/env", `{"key":"BAD KEY","value":"v"}`)
	if code != http.StatusBadRequest {
		t.Fatalf("bad env key status = %d out = %v", code, out)
	}
}

func TestAttachmentsAndEnvLifecycle(t *testing.T) {
	h := newTestAPI(t)
	pid, consumer := setupProjectAndService(t, h)
	code, providerBody := doJSON(t, h, http.MethodPost, "/api/v0/projects/"+pid+"/services",
		`{"name":"cache","type":"database","engine":"redis","source":"image","image":"redis:7-alpine","container_port":6379}`)
	if code != http.StatusCreated {
		t.Fatalf("create provider status = %d body = %v", code, providerBody)
	}
	provider := providerBody["id"].(string)
	code, deployBody := doJSON(t, h, http.MethodPost, "/api/v0/services/"+consumer+"/deploy", `{}`)
	if code != http.StatusCreated {
		t.Fatalf("deploy status = %d body = %v", code, deployBody)
	}
	code, out := doJSON(t, h, http.MethodPut, "/api/v0/services/"+consumer+"/env", `{"key":"A","value":"1","restart":true}`)
	if code != http.StatusOK || out["restarted"] != true {
		t.Fatalf("set env status = %d out = %v", code, out)
	}
	code, out = doJSON(t, h, http.MethodPost, "/api/v0/services/"+consumer+"/attach",
		`{"provider_id":"`+provider+`","env_key":"REDIS_URL"}`)
	if code != http.StatusCreated {
		t.Fatalf("attach status = %d out = %v", code, out)
	}
	code, out = doJSON(t, h, http.MethodGet, "/api/v0/services/"+consumer+"/attachments", "")
	if code != http.StatusOK {
		t.Fatalf("list attachments status = %d out = %v", code, out)
	}
	atts := out["attachments"].([]any)
	if len(atts) != 1 {
		t.Fatalf("attachments len = %d, want 1", len(atts))
	}
	att := atts[0].(map[string]any)
	aid := att["id"].(string)
	code, out = doJSON(t, h, http.MethodDelete, "/api/v0/services/"+consumer+"/attach/"+aid, "")
	if code != http.StatusOK {
		t.Fatalf("detach status = %d out = %v", code, out)
	}
	code, out = doJSON(t, h, http.MethodGet, "/api/v0/services/"+consumer+"/attachments", "")
	if code != http.StatusOK {
		t.Fatalf("list attachments after detach status = %d out = %v", code, out)
	}
	if len(out["attachments"].([]any)) != 0 {
		t.Fatalf("attachments not removed: %v", out)
	}
	code, out = doJSON(t, h, http.MethodDelete, "/api/v0/services/"+consumer+"/env/A?restart=true", "")
	if code != http.StatusOK || out["restarted"] != true {
		t.Fatalf("delete env status = %d out = %v", code, out)
	}
}
