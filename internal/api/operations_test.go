package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/flotilla-paas/flotilla-core/internal/backend"
	"github.com/flotilla-paas/flotilla-core/internal/lifecycle"
	"github.com/flotilla-paas/flotilla-core/internal/reconciler"
	"github.com/flotilla-paas/flotilla-core/internal/store"
)

func doJSONWithHeaders(t *testing.T, h http.Handler, method, path, body string, headers map[string]string) (int, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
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

func TestOperationAPIListGetFilterSSEReplay(t *testing.T) {
	h := newTestAPI(t)
	pid, env, sid := setupProjectAndService(t, h)
	code, first := doJSON(t, h, http.MethodPost, "/api/v1/services/"+sid+"/deploy", `{}`)
	if code != http.StatusAccepted {
		t.Fatalf("deploy status = %d body = %v", code, first)
	}
	opID, _ := first["operation_id"].(string)
	if opID == "" || first["id"] != opID {
		t.Fatalf("deploy operation response = %v", first)
	}
	if first["kind"] != "deploy" || first["service_id"] != sid {
		t.Fatalf("deploy operation fields = %v", first)
	}
	done := waitOperationTerminal(t, h, opID)
	if done["status"] != "succeeded" || done["stage"] != "cleanup" {
		t.Fatalf("completed operation = %v", done)
	}
	code, got := doJSON(t, h, http.MethodGet, "/api/v1/operations/"+opID, "")
	if code != http.StatusOK || got["status"] != "succeeded" {
		t.Fatalf("get operation status = %d body = %v", code, got)
	}
	for _, path := range []string{
		"/api/v1/operations?service_id=" + sid,
		"/api/v1/operations?environment_id=" + env,
		"/api/v1/operations?project_id=" + pid,
	} {
		code, list := doJSON(t, h, http.MethodGet, path, "")
		if code != http.StatusOK {
			t.Fatalf("list %s status = %d body = %v", path, code, list)
		}
		ops, _ := list["operations"].([]any)
		if len(ops) != 1 {
			t.Fatalf("list %s operations = %v", path, list)
		}
	}
	code, empty := doJSON(t, h, http.MethodGet, "/api/v1/operations?service_id=svc_missing", "")
	if code != http.StatusOK || len(empty["operations"].([]any)) != 0 {
		t.Fatalf("filtered empty list status = %d body = %v", code, empty)
	}
	code, second := doJSON(t, h, http.MethodPost, "/api/v1/services/"+sid+"/deploy", `{}`)
	if code != http.StatusAccepted {
		t.Fatalf("second deploy status = %d body = %v", code, second)
	}
	waitOperationTerminal(t, h, second["operation_id"].(string))
	code, page1 := doJSON(t, h, http.MethodGet, "/api/v1/operations?service_id="+sid+"&limit=1", "")
	if code != http.StatusOK || len(page1["operations"].([]any)) != 1 {
		t.Fatalf("first operations page status = %d body = %v", code, page1)
	}
	cursor, ok := page1["next_cursor"].(string)
	if !ok || cursor == "" {
		t.Fatalf("missing next_cursor: %v", page1)
	}
	code, page2 := doJSON(t, h, http.MethodGet, "/api/v1/operations?service_id="+sid+"&limit=1&cursor="+cursor, "")
	if code != http.StatusOK || len(page2["operations"].([]any)) != 1 {
		t.Fatalf("second operations page status = %d body = %v", code, page2)
	}

	rr := doRequest(t, h, http.MethodGet, "/api/v1/operations/"+opID+"/events", "")
	if rr.Code != http.StatusOK {
		t.Fatalf("events status = %d body = %s", rr.Code, rr.Body.String())
	}
	if !strings.Contains(rr.Header().Get("Content-Type"), "text/event-stream") {
		t.Fatalf("events content type = %q", rr.Header().Get("Content-Type"))
	}
	var ids []int64
	var lastID int64
	terminal := false
	for _, line := range strings.Split(rr.Body.String(), "\n") {
		if strings.HasPrefix(line, "id: ") {
			n, err := strconv.ParseInt(strings.TrimSpace(strings.TrimPrefix(line, "id: ")), 10, 64)
			if err != nil {
				t.Fatalf("bad event id line %q: %v", line, err)
			}
			if len(ids) > 0 && n <= ids[len(ids)-1] {
				t.Fatalf("event ids not monotonic: %v", append(ids, n))
			}
			ids = append(ids, n)
			lastID = n
		}
		if strings.HasPrefix(line, "event: succeed") {
			terminal = true
		}
	}
	if len(ids) < 2 || !terminal {
		t.Fatalf("events body = %q", rr.Body.String())
	}
	req := httptest.NewRequest(http.MethodGet, "/api/v1/operations/"+opID+"/events", nil)
	req.Header.Set("Last-Event-ID", strconv.FormatInt(lastID, 10))
	replay := httptest.NewRecorder()
	h.ServeHTTP(replay, req)
	if replay.Code != http.StatusOK || strings.TrimSpace(replay.Body.String()) != "" {
		t.Fatalf("last event replay status = %d body = %q", replay.Code, replay.Body.String())
	}
	req = httptest.NewRequest(http.MethodGet, "/api/v1/operations/"+opID+"/events", nil)
	req.Header.Set("Last-Event-ID", strconv.FormatInt(ids[0], 10))
	replay = httptest.NewRecorder()
	h.ServeHTTP(replay, req)
	body := replay.Body.String()
	if strings.Contains(body, "id: "+strconv.FormatInt(ids[0], 10)+"\n") || !strings.Contains(body, "event: succeed") {
		t.Fatalf("replay after first event = %q", body)
	}
}

func TestOperationSSEHeartbeatAndTerminalClose(t *testing.T) {
	srv, token := newTestServer(t)
	h := bearerHandler{Handler: srv.Handler(), token: token}
	_, _, sid := setupProjectAndService(t, h)
	svc, err := srv.ctrl.Store().GetService(context.Background(), store.ServiceID(sid))
	if err != nil {
		t.Fatalf("get service: %v", err)
	}
	now := time.Now().UTC()
	op := &store.Operation{
		ID:            lifecycle.OperationID(reconciler.NewID("op")),
		ServiceID:     svc.ID,
		ProjectID:     svc.ProjectID,
		EnvironmentID: svc.EnvironmentID,
		Kind:          lifecycle.OperationDeploy,
		Status:        lifecycle.OperationPending,
		Stage:         lifecycle.StageQueued,
		Progress:      lifecycle.Progress{Stage: lifecycle.StageQueued},
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	if err := srv.ctrl.Store().CreateOperation(context.Background(), op); err != nil {
		t.Fatalf("create operation: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 1200*time.Millisecond)
	defer cancel()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/operations/"+string(op.ID)+"/events", nil).WithContext(ctx)
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if !strings.Contains(rr.Body.String(), "event: heartbeat") {
		t.Fatalf("stream missing heartbeat: %q", rr.Body.String())
	}
	ev := &store.OperationEvent{OperationID: op.ID, Kind: lifecycle.EventSucceed, Stage: lifecycle.StageCleanup, Status: lifecycle.OperationSucceeded, Progress: lifecycle.Progress{Stage: lifecycle.StageCleanup}, CreatedAt: now}
	if err := srv.ctrl.Store().AppendOperationEvent(context.Background(), ev); err != nil {
		t.Fatalf("append terminal event: %v", err)
	}
	op.Status = lifecycle.OperationSucceeded
	op.Stage = lifecycle.StageCleanup
	op.Progress.Stage = lifecycle.StageCleanup
	if err := srv.ctrl.Store().UpdateOperation(context.Background(), op); err != nil {
		t.Fatalf("complete operation: %v", err)
	}
	rr = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/v1/operations/"+string(op.ID)+"/events", nil)
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), "event: succeed") {
		t.Fatalf("terminal stream status = %d body = %q", rr.Code, rr.Body.String())
	}
}

func TestOperationIdempotencyReplayAndMismatch(t *testing.T) {
	srv, token := newTestServer(t)
	h := bearerHandler{Handler: srv.Handler(), token: token}
	_, _, sid := setupProjectAndService(t, h)
	headers := map[string]string{"Idempotency-Key": "idem-key-1"}
	code, first := doJSONWithHeaders(t, h, http.MethodPost, "/api/v1/services/"+sid+"/deploy", `{}`, headers)
	if code != http.StatusAccepted {
		t.Fatalf("first deploy status = %d body = %v", code, first)
	}
	opID := first["operation_id"].(string)
	code, replay := doJSONWithHeaders(t, h, http.MethodPost, "/api/v1/services/"+sid+"/deploy", `{}`, headers)
	if code != http.StatusAccepted || replay["operation_id"] != opID {
		t.Fatalf("idempotent replay status = %d body = %v", code, replay)
	}
	code, list := doJSON(t, h, http.MethodGet, "/api/v1/operations?service_id="+sid, "")
	if code != http.StatusOK || len(list["operations"].([]any)) != 1 {
		t.Fatalf("operations after replay status = %d body = %v", code, list)
	}
	code, mismatch := doJSONWithHeaders(t, h, http.MethodPost, "/api/v1/services/"+sid+"/scale", `{"replicas":2}`, headers)
	if code != http.StatusConflict {
		t.Fatalf("idempotency mismatch status = %d body = %v", code, mismatch)
	}
	if mismatch["error"].(map[string]any)["code"] != codeConflict {
		t.Fatalf("idempotency mismatch body = %v", mismatch)
	}
	rec, err := srv.ctrl.Store().GetIdempotencyRecord(context.Background(), "idem-key-1")
	if err != nil {
		t.Fatalf("get idempotency record: %v", err)
	}
	if rec.OperationID != lifecycle.OperationID(opID) || rec.Fingerprint == "" {
		t.Fatalf("idempotency record = %+v", rec)
	}
	if rec.ExpiresAt.Sub(rec.CreatedAt) != 24*time.Hour {
		t.Fatalf("idempotency expiry window = %v", rec.ExpiresAt.Sub(rec.CreatedAt))
	}
	waitOperationTerminal(t, h, opID)
}

func TestOperationCancelAPIBeforeAndAfterCommit(t *testing.T) {
	srv, token := newTestServer(t)
	h := bearerHandler{Handler: srv.Handler(), token: token}
	_, _, sid := setupProjectAndService(t, h)
	svc, err := srv.ctrl.Store().GetService(context.Background(), store.ServiceID(sid))
	if err != nil {
		t.Fatalf("get service: %v", err)
	}
	now := time.Now().UTC()
	pending := &store.Operation{
		ID:             lifecycle.OperationID(reconciler.NewID("op")),
		ServiceID:      svc.ID,
		ProjectID:      svc.ProjectID,
		EnvironmentID:  svc.EnvironmentID,
		Kind:           lifecycle.OperationDeploy,
		Status:         lifecycle.OperationPending,
		Stage:          lifecycle.StageQueued,
		Progress:       lifecycle.Progress{Stage: lifecycle.StageQueued},
		TargetReplicas: 1,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	if err := srv.ctrl.Store().CreateOperation(context.Background(), pending); err != nil {
		t.Fatalf("create pending operation: %v", err)
	}
	code, out := doJSON(t, h, http.MethodPost, "/api/v1/operations/"+string(pending.ID)+"/cancel", `{}`)
	if code != http.StatusOK || out["status"] != "cancelled" {
		t.Fatalf("cancel before commit status = %d body = %v", code, out)
	}
	committed := &store.Operation{
		ID:             lifecycle.OperationID(reconciler.NewID("op")),
		ServiceID:      svc.ID,
		ProjectID:      svc.ProjectID,
		EnvironmentID:  svc.EnvironmentID,
		Kind:           lifecycle.OperationDeploy,
		Status:         lifecycle.OperationRunning,
		Stage:          lifecycle.StageRouteSwap,
		Progress:       lifecycle.Progress{Stage: lifecycle.StageRouteSwap, Current: 4, Total: 6},
		TargetReplicas: 1,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	if err := srv.ctrl.Store().CreateOperation(context.Background(), committed); err != nil {
		t.Fatalf("create committed operation: %v", err)
	}
	code, out = doJSON(t, h, http.MethodPost, "/api/v1/operations/"+string(committed.ID)+"/cancel", `{}`)
	if code != http.StatusConflict {
		t.Fatalf("cancel after commit status = %d body = %v", code, out)
	}
	stored, err := srv.ctrl.Store().GetOperation(context.Background(), committed.ID)
	if err != nil {
		t.Fatalf("get committed operation: %v", err)
	}
	if stored.Status != lifecycle.OperationRunning {
		t.Fatalf("rejected cancel changed operation: %+v", stored)
	}
}

type blockingBackend struct {
	stubBackend
	started chan struct{}
	release chan struct{}
	once    sync.Once
}

func (b *blockingBackend) Reconcile(_ context.Context, intent backend.Intent) (backend.ServiceState, error) {
	b.once.Do(func() { close(b.started) })
	<-b.release
	return backend.ServiceState{ServiceID: intent.ServiceID, ReleaseID: intent.ReleaseID, Healthy: true}, nil
}

func TestOperationAPIRecoveryMarksInterrupted(t *testing.T) {
	srv, token := newTestServer(t)
	h := bearerHandler{Handler: srv.Handler(), token: token}
	_, _, sid := setupProjectAndService(t, h)
	svc, err := srv.ctrl.Store().GetService(context.Background(), store.ServiceID(sid))
	if err != nil {
		t.Fatalf("get service: %v", err)
	}
	now := time.Now().UTC()
	rel := &store.Release{
		ID:        store.ReleaseID(reconciler.NewID("rel")),
		ServiceID: svc.ID,
		Image:     svc.Image,
		Source:    svc.Source,
		Status:    store.ReleaseBuilt,
		CreatedAt: now,
	}
	if err := srv.ctrl.Store().CreateRelease(context.Background(), rel); err != nil {
		t.Fatalf("create release: %v", err)
	}
	svc.DesiredReleaseID = rel.ID
	if err := srv.ctrl.Store().UpdateService(context.Background(), svc); err != nil {
		t.Fatalf("set desired: %v", err)
	}
	op := &store.Operation{
		ID:              lifecycle.OperationID(reconciler.NewID("op")),
		ServiceID:       svc.ID,
		ProjectID:       svc.ProjectID,
		EnvironmentID:   svc.EnvironmentID,
		Kind:            lifecycle.OperationDeploy,
		Status:          lifecycle.OperationRunning,
		Stage:           lifecycle.StageHealthGate,
		Progress:        lifecycle.Progress{Stage: lifecycle.StageHealthGate, Current: 3, Total: 6},
		TargetReleaseID: rel.ID,
		TargetReplicas:  svc.Replicas,
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	if err := srv.ctrl.Store().CreateOperation(context.Background(), op); err != nil {
		t.Fatalf("create operation: %v", err)
	}
	if err := srv.ctrl.RecoverInterrupted(context.Background()); err != nil {
		t.Fatalf("recover: %v", err)
	}
	code, got := doJSON(t, h, http.MethodGet, "/api/v1/operations/"+string(op.ID), "")
	if code != http.StatusOK || got["status"] != "failed" || got["failure_reason"] != "interrupted" || got["error_code"] != "interrupted" {
		t.Fatalf("recovered operation status = %d body = %v", code, got)
	}
	storedSvc, err := srv.ctrl.Store().GetService(context.Background(), svc.ID)
	if err != nil {
		t.Fatalf("get recovered service: %v", err)
	}
	if storedSvc.DesiredReleaseID != "" || storedSvc.ActiveReleaseID != "" {
		t.Fatalf("recovered service = %+v", storedSvc)
	}
	raw := doRequest(t, h, http.MethodGet, "/api/v1/operations/"+string(op.ID)+"/events", "")
	if raw.Code != http.StatusOK || !strings.Contains(raw.Body.String(), "event: recover") {
		t.Fatalf("recovery events status = %d body = %q", raw.Code, raw.Body.String())
	}
}

func TestOperationAPIRejectsConcurrentUpdates(t *testing.T) {
	be := &blockingBackend{started: make(chan struct{}), release: make(chan struct{})}
	srv, token := newTestServerWithBackend(t, be)
	h := bearerHandler{Handler: srv.Handler(), token: token}
	_, _, sid := setupProjectAndService(t, h)
	code, first := doJSON(t, h, http.MethodPost, "/api/v1/services/"+sid+"/deploy", `{}`)
	if code != http.StatusAccepted {
		t.Fatalf("first deploy status = %d body = %v", code, first)
	}
	select {
	case <-be.started:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for deploy")
	}
	var wg sync.WaitGroup
	codes := make(chan int, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rr := doRequest(t, h, http.MethodPost, "/api/v1/services/"+sid+"/deploy", `{}`)
			codes <- rr.Code
		}()
	}
	wg.Wait()
	close(codes)
	for c := range codes {
		if c != http.StatusConflict {
			t.Fatalf("concurrent deploy status = %d, want 409", c)
		}
	}
	close(be.release)
	done := waitOperationTerminal(t, h, first["operation_id"].(string))
	if done["status"] != "succeeded" {
		t.Fatalf("completed operation = %v", done)
	}
}
