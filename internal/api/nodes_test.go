package api

import (
	"net/http"
	"testing"
	"time"

	"github.com/flotilla-paas/flotilla-core/internal/store"
)

func TestNodeEndpointsListUpdateAndLocalProtection(t *testing.T) {
	srv, token := newTestServer(t)
	h := bearerHandler{Handler: srv.Handler(), token: token}
	rr := requestJSON(t, h, http.MethodGet, "/api/v1/nodes", "", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("list nodes status = %d body=%s", rr.Code, rr.Body.String())
	}
	body := decodeBody(t, rr)
	nodes, ok := body["nodes"].([]any)
	if !ok || len(nodes) != 1 {
		t.Fatalf("nodes = %#v", body["nodes"])
	}
	first := nodes[0].(map[string]any)
	if first["id"] != string(store.LocalNodeID) || first["is_local"] != true {
		t.Fatalf("local node = %#v", first)
	}
	rr = requestJSON(t, h, http.MethodPatch, "/api/v1/nodes/"+string(store.LocalNodeID), `{"draining":true}`, nil)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("drain local status = %d body=%s", rr.Code, rr.Body.String())
	}
	rr = requestJSON(t, h, http.MethodPatch, "/api/v1/nodes/"+string(store.LocalNodeID), `{"connection_hint":"root@127.0.0.1"}`, nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("hint local status = %d body=%s", rr.Code, rr.Body.String())
	}
	rr = requestJSON(t, h, http.MethodPatch, "/api/v1/nodes/"+string(store.LocalNodeID), `{"connection_hint":"bad hint"}`, nil)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("bad hint status = %d body=%s", rr.Code, rr.Body.String())
	}
	rr = requestJSON(t, h, http.MethodDelete, "/api/v1/nodes/"+string(store.LocalNodeID), "", nil)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("delete local status = %d body=%s", rr.Code, rr.Body.String())
	}
	rr = requestJSON(t, h, http.MethodPost, "/api/v1/nodes/enroll-keys", `{}`, nil)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("enroll key without fleet status = %d body=%s", rr.Code, rr.Body.String())
	}
	now := time.Now().UTC()
	worker := &store.Node{ID: "nod_test_worker", Name: "worker", Status: store.NodeStatusOnline, Address: "10.0.0.9", ProxyPort: 18080, CreatedAt: now, UpdatedAt: now}
	if err := srv.ctrl.Store().CreateNode(t.Context(), worker); err != nil {
		t.Fatalf("create worker: %v", err)
	}
	rr = requestJSON(t, h, http.MethodPatch, "/api/v1/nodes/nod_test_worker", `{"draining":true}`, nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("drain worker status = %d body=%s", rr.Code, rr.Body.String())
	}
	updated := decodeBody(t, rr)
	if updated["draining"] != true {
		t.Fatalf("worker = %#v", updated)
	}
	rr = requestJSON(t, h, http.MethodDelete, "/api/v1/nodes/nod_test_worker", "", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("delete worker status = %d body=%s", rr.Code, rr.Body.String())
	}
}
