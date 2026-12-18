package api

import (
	"net/http"
	"strings"
	"testing"
)

func TestEnvAPIWriteOnlyAndConfigReleaseSnapshots(t *testing.T) {
	h := newTestAPI(t)
	_, _, sid := setupProjectAndService(t, h)
	code, deployBody := doJSON(t, h, http.MethodPost, "/api/v1/services/"+sid+"/deploy", `{}`)
	if code != http.StatusAccepted {
		t.Fatalf("deploy status = %d body = %v", code, deployBody)
	}
	if op := waitOperationTerminal(t, h, deployBody["operation_id"].(string)); op["status"] != "succeeded" {
		t.Fatalf("deploy operation = %v", op)
	}
	code, out := doJSON(t, h, http.MethodPut, "/api/v1/services/"+sid+"/env", `{"key":"SECRET_KEY","value":"top-secret-value","secret":true}`)
	if code != http.StatusOK {
		t.Fatalf("put env status = %d body = %v", code, out)
	}
	if out["operation_id"] == nil || out["operation_status"] != "succeeded" {
		t.Fatalf("config operation response = %v", out)
	}
	rr := doRequest(t, h, http.MethodGet, "/api/v1/services/"+sid+"/env", "")
	if rr.Code != http.StatusOK {
		t.Fatalf("get env status = %d body = %s", rr.Code, rr.Body.String())
	}
	if strings.Contains(rr.Body.String(), "top-secret-value") {
		t.Fatalf("env response leaked value: %s", rr.Body.String())
	}
	code, envBody := doJSON(t, h, http.MethodGet, "/api/v1/services/"+sid+"/env", "")
	if code != http.StatusOK {
		t.Fatalf("get env status = %d", code)
	}
	items := envBody["env"].([]any)
	if len(items) != 1 {
		t.Fatalf("env = %v", items)
	}
	item := items[0].(map[string]any)
	if item["key"] != "SECRET_KEY" || item["secret"] != true {
		t.Fatalf("env metadata = %v", item)
	}
	if _, ok := item["value"]; ok {
		t.Fatalf("env response exposed value field: %v", item)
	}
	code, out = doJSON(t, h, http.MethodPost, "/api/v1/services/"+sid+"/env/import", `{"dotenv":"SECRET_KEY=second-secret\nOTHER=plain","secret":true}`)
	if code != http.StatusOK || out["count"].(float64) != 2 {
		t.Fatalf("import env status = %d out = %v", code, out)
	}
	code, rels := doJSON(t, h, http.MethodGet, "/api/v1/services/"+sid+"/releases", "")
	if code != http.StatusOK {
		t.Fatalf("list releases status = %d", code)
	}
	releaseItems := rels["releases"].([]any)
	if len(releaseItems) != 3 {
		t.Fatalf("releases = %d, want 3", len(releaseItems))
	}
	newest := releaseItems[0].(map[string]any)
	for _, field := range []string{"container_port", "health_path", "replicas", "status", "image"} {
		if _, ok := newest[field]; !ok {
			t.Fatalf("release missing %s: %v", field, newest)
		}
	}
	for _, field := range []string{"env_snapshot", "attachments_snapshot"} {
		if _, ok := newest[field]; ok {
			t.Fatalf("release exposed %s: %v", field, newest)
		}
	}
	rr = doRequest(t, h, http.MethodGet, "/api/v1/releases/"+newest["id"].(string), "")
	if rr.Code != http.StatusOK {
		t.Fatalf("get release status = %d body = %s", rr.Code, rr.Body.String())
	}
	if strings.Contains(rr.Body.String(), "second-secret") || strings.Contains(rr.Body.String(), "top-secret-value") {
		t.Fatalf("release detail leaked secret: %s", rr.Body.String())
	}
	code, out = doJSON(t, h, http.MethodDelete, "/api/v1/services/"+sid+"/env/SECRET_KEY", "")
	if code != http.StatusOK {
		t.Fatalf("delete env status = %d out = %v", code, out)
	}
	code, envBody = doJSON(t, h, http.MethodGet, "/api/v1/services/"+sid+"/env", "")
	if code != http.StatusOK || len(envBody["env"].([]any)) != 1 {
		t.Fatalf("env after delete = %v", envBody)
	}
}

func TestRollbackAPIHistoryAndPointers(t *testing.T) {
	h := newTestAPI(t)
	_, _, sid := setupProjectAndService(t, h)
	code, out := doJSON(t, h, http.MethodPut, "/api/v1/services/"+sid+"/env", `{"key":"KEY","value":"one"}`)
	if code != http.StatusOK {
		t.Fatalf("draft env status = %d out = %v", code, out)
	}
	code, deployBody := doJSON(t, h, http.MethodPost, "/api/v1/services/"+sid+"/deploy", `{}`)
	if code != http.StatusAccepted {
		t.Fatalf("deploy status = %d", code)
	}
	op := waitOperationTerminal(t, h, deployBody["operation_id"].(string))
	firstRelease := op["target_release_id"].(string)
	code, out = doJSON(t, h, http.MethodPut, "/api/v1/services/"+sid+"/env", `{"key":"KEY","value":"two"}`)
	if code != http.StatusOK {
		t.Fatalf("live env status = %d out = %v", code, out)
	}
	code, rollbackBody := doJSON(t, h, http.MethodPost, "/api/v1/services/"+sid+"/rollback", `{"release_id":"`+firstRelease+`"}`)
	if code != http.StatusAccepted {
		t.Fatalf("rollback status = %d body = %v", code, rollbackBody)
	}
	if rollbackBody["rollback_of"] != firstRelease {
		t.Fatalf("rollback operation = %v", rollbackBody)
	}
	rollbackOp := waitOperationTerminal(t, h, rollbackBody["operation_id"].(string))
	if rollbackOp["status"] != "succeeded" || rollbackOp["rollback_of"] != firstRelease {
		t.Fatalf("rollback operation final = %v", rollbackOp)
	}
	code, rels := doJSON(t, h, http.MethodGet, "/api/v1/services/"+sid+"/releases", "")
	if code != http.StatusOK {
		t.Fatalf("list releases status = %d", code)
	}
	newest := rels["releases"].([]any)[0].(map[string]any)
	if newest["rollback_of"] != firstRelease || newest["status"] != "active" {
		t.Fatalf("rollback release = %v", newest)
	}
	rollbackID := newest["id"].(string)
	code, svc := doJSON(t, h, http.MethodGet, "/api/v1/services/"+sid, "")
	if code != http.StatusOK {
		t.Fatalf("get service status = %d", code)
	}
	if svc["active_release_id"] != rollbackID || svc["desired_release_id"] != rollbackID {
		t.Fatalf("service pointers = %v", svc)
	}
	code, detail := doJSON(t, h, http.MethodGet, "/api/v1/releases/"+rollbackID, "")
	if code != http.StatusOK || detail["rollback_of"] != firstRelease {
		t.Fatalf("release detail status = %d body = %v", code, detail)
	}
}
