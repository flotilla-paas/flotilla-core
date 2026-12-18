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
	"time"

	"github.com/flotilla-paas/flotilla-core/internal/auth"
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

func (stubBackend) RemoveNetwork(context.Context, string) error { return nil }

func (stubBackend) ArchiveVolume(context.Context, backend.VolumeSpec, io.Writer) error {
	return nil
}

func (stubBackend) RestoreVolume(context.Context, backend.VolumeSpec, io.Reader) error {
	return nil
}

func (stubBackend) DeleteVolume(context.Context, backend.VolumeSpec) error { return nil }

type bearerHandler struct {
	http.Handler
	token string
}

func (h bearerHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	clone := r.Clone(r.Context())
	clone.Header.Set("Authorization", "Bearer "+h.token)
	h.Handler.ServeHTTP(w, clone)
}

func newTestServer(t *testing.T) (*Server, string) {
	t.Helper()
	return newTestServerWithBackend(t, stubBackend{})
}

func newTestServerWithBackend(t *testing.T, be backend.Backend) (*Server, string) {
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
	ctrl := reconciler.NewController(st, be, nil, sealer, nil, nil, func(string, ...any) {})
	ctrl.SetPublicSuffix("example.com")
	srv := New(ctrl, auth.DefaultConfig())
	if _, err := srv.auth.Bootstrap(context.Background(), "admin", "test-password"); err != nil {
		t.Fatalf("bootstrap admin: %v", err)
	}
	_, raw, err := srv.auth.CreateAPIToken(context.Background(), "test", nil)
	if err != nil {
		t.Fatalf("create api token: %v", err)
	}
	return srv, raw
}

func newTestAPI(t *testing.T) http.Handler {
	t.Helper()
	srv, token := newTestServer(t)
	return bearerHandler{Handler: srv.Handler(), token: token}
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

func doRequest(t *testing.T, h http.Handler, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	return rr
}

func createProject(t *testing.T, h http.Handler, name string) (string, string) {
	t.Helper()
	code, project := doJSON(t, h, http.MethodPost, "/api/v1/projects", `{"name":"`+name+`"}`)
	if code != http.StatusCreated {
		t.Fatalf("create project status = %d body = %v", code, project)
	}
	pid := project["id"].(string)
	code, list := doJSON(t, h, http.MethodGet, "/api/v1/projects/"+pid+"/environments", "")
	if code != http.StatusOK {
		t.Fatalf("list environments status = %d body = %v", code, list)
	}
	envs := list["environments"].([]any)
	if len(envs) != 1 {
		t.Fatalf("environments = %v, want production only", envs)
	}
	env := envs[0].(map[string]any)
	if env["slug"] != "production" {
		t.Fatalf("environment slug = %v, want production", env["slug"])
	}
	return pid, env["id"].(string)
}

func createService(t *testing.T, h http.Handler, env, body string) string {
	t.Helper()
	code, svc := doJSON(t, h, http.MethodPost, "/api/v1/environments/"+env+"/services", body)
	if code != http.StatusCreated {
		t.Fatalf("create service status = %d body = %v", code, svc)
	}
	return svc["id"].(string)
}

func waitOperationTerminal(t *testing.T, h http.Handler, operationRef string) map[string]any {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		code, op := doJSON(t, h, http.MethodGet, "/api/v1/operations/"+operationRef, "")
		if code != http.StatusOK {
			t.Fatalf("get operation status = %d body = %v", code, op)
		}
		status, _ := op["status"].(string)
		if status != "pending" && status != "running" {
			return op
		}
		if time.Now().After(deadline) {
			t.Fatalf("operation %s did not finish: %v", operationRef, op)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func setupProjectAndService(t *testing.T, h http.Handler) (string, string, string) {
	t.Helper()
	pid, env := createProject(t, h, "Demo")
	sid := createService(t, h, env, `{"name":"web","type":"web","source":"image","image":"busybox:latest","container_port":80}`)
	return pid, env, sid
}

func TestProductionEnvironmentAutoCreation(t *testing.T) {
	h := newTestAPI(t)
	pid, env := createProject(t, h, "Demo")
	code, out := doJSON(t, h, http.MethodGet, "/api/v1/environments/"+env, "")
	if code != http.StatusOK {
		t.Fatalf("get environment status = %d body = %v", code, out)
	}
	if out["project_id"] != pid || out["slug"] != "production" {
		t.Fatalf("environment = %v", out)
	}
	code, updated := doJSON(t, h, http.MethodPatch, "/api/v1/environments/"+env, `{"name":"Live"}`)
	if code != http.StatusOK || updated["name"] != "Live" {
		t.Fatalf("patch environment status = %d body = %v", code, updated)
	}
	code, created := doJSON(t, h, http.MethodPost, "/api/v1/projects/"+pid+"/environments", `{"name":"Staging"}`)
	if code != http.StatusCreated || created["slug"] != "staging" {
		t.Fatalf("create staging status = %d body = %v", code, created)
	}
	staging := created["id"].(string)
	code, out = doJSON(t, h, http.MethodDelete, "/api/v1/environments/"+staging, "")
	if code != http.StatusOK {
		t.Fatalf("delete staging status = %d body = %v", code, out)
	}
	code, out = doJSON(t, h, http.MethodDelete, "/api/v1/environments/"+env, "")
	if code != http.StatusBadRequest {
		t.Fatalf("delete production status = %d body = %v", code, out)
	}
	code, patched := doJSON(t, h, http.MethodPatch, "/api/v1/projects/"+pid, `{"name":"Demo Two"}`)
	if code != http.StatusOK || patched["name"] != "Demo Two" {
		t.Fatalf("patch project status = %d body = %v", code, patched)
	}
	code, blank := doJSON(t, h, http.MethodPatch, "/api/v1/projects/"+pid, `{"name":""}`)
	if code != http.StatusBadRequest {
		t.Fatalf("blank project name status = %d body = %v", code, blank)
	}
	code, blank = doJSON(t, h, http.MethodPatch, "/api/v1/environments/"+env, `{"name":"   "}`)
	if code != http.StatusBadRequest {
		t.Fatalf("blank environment name status = %d body = %v", code, blank)
	}
}

func TestErrorEnvelopeAndRequestID(t *testing.T) {
	h := newTestAPI(t)
	rr := doRequest(t, h, http.MethodPost, "/api/v1/projects", `{`)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("status = %d body = %s", rr.Code, rr.Body.String())
	}
	if rr.Header().Get("X-Request-Id") == "" {
		t.Fatal("missing X-Request-Id header")
	}
	var envelope struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
		Request string `json:"request_id"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &envelope); err != nil {
		t.Fatalf("decode envelope %q: %v", rr.Body.String(), err)
	}
	if envelope.Error.Code != codeInvalid || envelope.Request == "" {
		t.Fatalf("envelope = %+v", envelope)
	}
	req := httptest.NewRequest(http.MethodGet, "/api/v1/projects", nil)
	req.Header.Set("X-Request-Id", "bad id!")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Header().Get("X-Request-Id") == "bad id!" || !strings.HasPrefix(rec.Header().Get("X-Request-Id"), "req_") {
		t.Fatalf("invalid request id was not replaced: %q", rec.Header().Get("X-Request-Id"))
	}
	rr = doRequest(t, h, http.MethodGet, "/api/v1/services/svc_missing", "")
	if rr.Code != http.StatusNotFound {
		t.Fatalf("missing service status = %d body = %s", rr.Code, rr.Body.String())
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &envelope); err != nil {
		t.Fatalf("decode not found envelope: %v", err)
	}
	if envelope.Error.Code != codeNotFound {
		t.Fatalf("not found code = %q", envelope.Error.Code)
	}
	_, env, _ := setupProjectAndService(t, h)
	rr = doRequest(t, h, http.MethodPost, "/api/v1/environments/"+env+"/services", `{"name":"bad","type":"worker","source":"image","image":"x"}`)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("validation status = %d body = %s", rr.Code, rr.Body.String())
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &envelope); err != nil {
		t.Fatalf("decode validation envelope: %v", err)
	}
	if envelope.Error.Code != codeValidation || strings.Contains(envelope.Error.Message, "constraint") {
		t.Fatalf("validation envelope = %+v", envelope)
	}
}

func TestRouterErrorsUseEnvelope(t *testing.T) {
	h := newTestAPI(t)
	cases := []struct {
		method string
		path   string
		status int
		code   string
	}{
		{http.MethodGet, "/api/v1/does-not-exist", http.StatusNotFound, codeNotFound},
		{http.MethodPost, "/api/v1/health", http.StatusMethodNotAllowed, codeMethodNotAllowed},
	}
	for _, tc := range cases {
		rr := doRequest(t, h, tc.method, tc.path, "")
		if rr.Code != tc.status {
			t.Fatalf("%s %s status = %d body = %s", tc.method, tc.path, rr.Code, rr.Body.String())
		}
		var envelope apiErrorEnvelope
		if err := json.Unmarshal(rr.Body.Bytes(), &envelope); err != nil {
			t.Fatalf("%s %s decode envelope %q: %v", tc.method, tc.path, rr.Body.String(), err)
		}
		if envelope.Error.Code != tc.code || envelope.Request == "" {
			t.Fatalf("%s %s envelope = %+v", tc.method, tc.path, envelope)
		}
	}
}

func TestPaginationCursorSurvivesDeletion(t *testing.T) {
	h := newTestAPI(t)
	for _, name := range []string{"One", "Two", "Three"} {
		createProject(t, h, name)
	}
	code, first := doJSON(t, h, http.MethodGet, "/api/v1/projects?limit=2", "")
	if code != http.StatusOK {
		t.Fatalf("first page status = %d body = %v", code, first)
	}
	page := first["projects"].([]any)
	if len(page) != 2 {
		t.Fatalf("first page len = %d", len(page))
	}
	firstID := page[0].(map[string]any)["id"].(string)
	cursor := first["next_cursor"].(string)
	code, deleted := doJSON(t, h, http.MethodDelete, "/api/v1/projects/"+firstID, "")
	if code != http.StatusOK {
		t.Fatalf("delete first status = %d body = %v", code, deleted)
	}
	code, second := doJSON(t, h, http.MethodGet, "/api/v1/projects?limit=2&cursor="+cursor, "")
	if code != http.StatusOK {
		t.Fatalf("second page status = %d body = %v", code, second)
	}
	if len(second["projects"].([]any)) != 1 {
		t.Fatalf("second page after deletion = %v", second["projects"])
	}
}

func TestPaginationLimitsAndCursor(t *testing.T) {
	h := newTestAPI(t)
	for _, name := range []string{"One", "Two", "Three"} {
		createProject(t, h, name)
	}
	code, out := doJSON(t, h, http.MethodGet, "/api/v1/projects?limit=500", "")
	if code != http.StatusOK {
		t.Fatalf("list status = %d body = %v", code, out)
	}
	if out["limit"].(float64) != maxPageLimit {
		t.Fatalf("clamped limit = %v", out["limit"])
	}
	if len(out["projects"].([]any)) != 3 {
		t.Fatalf("projects = %v", out["projects"])
	}
	code, first := doJSON(t, h, http.MethodGet, "/api/v1/projects?limit=2", "")
	if code != http.StatusOK {
		t.Fatalf("first page status = %d body = %v", code, first)
	}
	page := first["projects"].([]any)
	if len(page) != 2 {
		t.Fatalf("first page len = %d", len(page))
	}
	cursor, ok := first["next_cursor"].(string)
	if !ok || cursor == "" {
		t.Fatalf("missing next_cursor: %v", first)
	}
	code, second := doJSON(t, h, http.MethodGet, "/api/v1/projects?limit=2&cursor="+cursor, "")
	if code != http.StatusOK {
		t.Fatalf("second page status = %d body = %v", code, second)
	}
	if len(second["projects"].([]any)) != 1 {
		t.Fatalf("second page = %v", second["projects"])
	}
	if _, ok := second["next_cursor"]; ok {
		t.Fatalf("unexpected next cursor: %v", second)
	}
	code, out = doJSON(t, h, http.MethodGet, "/api/v1/projects?cursor=bad!", "")
	if code != http.StatusBadRequest || out["error"].(map[string]any)["code"] != codeInvalid {
		t.Fatalf("invalid cursor status = %d body = %v", code, out)
	}
}

func TestValidationAndErrorStatuses(t *testing.T) {
	h := newTestAPI(t)
	_, env, sid := setupProjectAndService(t, h)
	badBodies := []string{
		`{"name":"x","type":"worker","source":"image","image":"x"}`,
		`{"name":"x","type":"web","source":"git"}`,
		`{"name":"x","type":"web","source":"image","image":"x","container_port":70000}`,
		`{"name":"x","type":"web","source":"image","image":"x","health_path":"health"}`,
		`{"name":"x","type":"web","source":"image","container_port":80}`,
	}
	for _, body := range badBodies {
		code, out := doJSON(t, h, http.MethodPost, "/api/v1/environments/"+env+"/services", body)
		if code != http.StatusBadRequest {
			t.Fatalf("body %s status = %d out = %v", body, code, out)
		}
	}
	code, out := doJSON(t, h, http.MethodPost, "/api/v1/services/"+sid+"/scale", `{"replicas":0}`)
	if code != http.StatusBadRequest {
		t.Fatalf("scale zero status = %d out = %v", code, out)
	}
	code, out = doJSON(t, h, http.MethodPost, "/api/v1/services/"+sid+"/rollback", `{"release_id":"rel_missing"}`)
	if code != http.StatusNotFound {
		t.Fatalf("rollback missing status = %d out = %v", code, out)
	}
	code, out = doJSON(t, h, http.MethodPost, "/api/v1/services/"+sid+"/attach", `{"provider_id":"`+sid+`"}`)
	if code != http.StatusBadRequest {
		t.Fatalf("self attach status = %d out = %v", code, out)
	}
	code, out = doJSON(t, h, http.MethodPut, "/api/v1/services/"+sid+"/env", `{"key":"BAD KEY","value":"v"}`)
	if code != http.StatusBadRequest {
		t.Fatalf("bad env key status = %d out = %v", code, out)
	}
}

func TestAttachmentsAndEnvLifecycle(t *testing.T) {
	h := newTestAPI(t)
	_, env, consumer := setupProjectAndService(t, h)
	provider := createService(t, h, env, `{"name":"cache","type":"database","engine":"redis","source":"image","image":"redis:7-alpine","container_port":6379}`)
	code, deployBody := doJSON(t, h, http.MethodPost, "/api/v1/services/"+consumer+"/deploy", `{}`)
	if code != http.StatusAccepted {
		t.Fatalf("deploy status = %d body = %v", code, deployBody)
	}
	op := waitOperationTerminal(t, h, deployBody["operation_id"].(string))
	if op["status"] != "succeeded" {
		t.Fatalf("deploy operation = %v", op)
	}
	code, out := doJSON(t, h, http.MethodPut, "/api/v1/services/"+consumer+"/env", `{"key":"A","value":"1","restart":true}`)
	if code != http.StatusOK || out["restarted"] != true {
		t.Fatalf("set env status = %d out = %v", code, out)
	}
	code, out = doJSON(t, h, http.MethodPost, "/api/v1/services/"+consumer+"/attach",
		`{"provider_id":"`+provider+`","env_key":"REDIS_URL"}`)
	if code != http.StatusCreated {
		t.Fatalf("attach status = %d out = %v", code, out)
	}
	code, out = doJSON(t, h, http.MethodGet, "/api/v1/services/"+consumer+"/attachments", "")
	if code != http.StatusOK {
		t.Fatalf("list attachments status = %d out = %v", code, out)
	}
	atts := out["attachments"].([]any)
	if len(atts) != 1 {
		t.Fatalf("attachments len = %d, want 1", len(atts))
	}
	att := atts[0].(map[string]any)
	aid := att["id"].(string)
	code, out = doJSON(t, h, http.MethodDelete, "/api/v1/services/"+consumer+"/attach/"+aid, "")
	if code != http.StatusOK {
		t.Fatalf("detach status = %d out = %v", code, out)
	}
	code, out = doJSON(t, h, http.MethodGet, "/api/v1/services/"+consumer+"/attachments", "")
	if code != http.StatusOK {
		t.Fatalf("list attachments after detach status = %d out = %v", code, out)
	}
	if len(out["attachments"].([]any)) != 0 {
		t.Fatalf("attachments not removed: %v", out)
	}
	code, out = doJSON(t, h, http.MethodDelete, "/api/v1/services/"+consumer+"/env/A?restart=true", "")
	if code != http.StatusOK || out["restarted"] != true {
		t.Fatalf("delete env status = %d out = %v", code, out)
	}
}

func TestCrossEnvironmentAttachmentRejected(t *testing.T) {
	h := newTestAPI(t)
	pid, prod, consumer := setupProjectAndService(t, h)
	code, stagingBody := doJSON(t, h, http.MethodPost, "/api/v1/projects/"+pid+"/environments", `{"name":"Staging"}`)
	if code != http.StatusCreated {
		t.Fatalf("create staging status = %d body = %v", code, stagingBody)
	}
	staging := stagingBody["id"].(string)
	provider := createService(t, h, staging, `{"name":"cache","type":"database","engine":"redis","source":"image","image":"redis:7","container_port":6379}`)
	code, out := doJSON(t, h, http.MethodPost, "/api/v1/services/"+consumer+"/attach",
		`{"provider_id":"`+provider+`","env_key":"REDIS_URL"}`)
	if code != http.StatusBadRequest {
		t.Fatalf("cross environment attach status = %d out = %v", code, out)
	}
	code, out = doJSON(t, h, http.MethodGet, "/api/v1/services/"+consumer+"/attachments", "")
	if code != http.StatusOK || len(out["attachments"].([]any)) != 0 {
		t.Fatalf("cross environment attachment was stored: %d %v", code, out)
	}
	same := createService(t, h, prod, `{"name":"cache","type":"database","engine":"redis","source":"image","image":"redis:7","container_port":6379}`)
	code, out = doJSON(t, h, http.MethodPost, "/api/v1/services/"+consumer+"/attach",
		`{"provider_id":"`+same+`","env_key":"REDIS_URL"}`)
	if code != http.StatusCreated {
		t.Fatalf("same environment attach status = %d out = %v", code, out)
	}
}

func TestEnvironmentScopedServiceLists(t *testing.T) {
	h := newTestAPI(t)
	pid, prod, _ := setupProjectAndService(t, h)
	code, stagingBody := doJSON(t, h, http.MethodPost, "/api/v1/projects/"+pid+"/environments", `{"name":"Staging"}`)
	if code != http.StatusCreated {
		t.Fatalf("create staging status = %d body = %v", code, stagingBody)
	}
	staging := stagingBody["id"].(string)
	createService(t, h, staging, `{"name":"web","type":"web","source":"image","image":"busybox:latest","container_port":80}`)
	code, out := doJSON(t, h, http.MethodGet, "/api/v1/environments/"+prod+"/services", "")
	if code != http.StatusOK || len(out["services"].([]any)) != 1 {
		t.Fatalf("production services status = %d body = %v", code, out)
	}
	code, out = doJSON(t, h, http.MethodGet, "/api/v1/environments/"+staging+"/services", "")
	if code != http.StatusOK || len(out["services"].([]any)) != 1 {
		t.Fatalf("staging services status = %d body = %v", code, out)
	}
	svc := out["services"].([]any)[0].(map[string]any)
	if svc["environment_id"] != staging || svc["project_id"] != pid {
		t.Fatalf("service scope = %v", svc)
	}
}
