package api

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/flotilla-paas/flotilla-core/internal/store"
)

func TestDomainAPINormalizationUniquenessAndFields(t *testing.T) {
	srv, token := newTestServer(t)
	srv.ctrl.SetPublicSuffix("example.com")
	srv.ctrl.SetPublicAddress("203.0.113.10")
	h := bearerHandler{Handler: srv.Handler(), token: token}
	_, env, sid := setupProjectAndService(t, h)
	code, created := doJSON(t, h, http.MethodPost, "/api/v1/services/"+sid+"/domains", `{"hostname":"  App.Example.COM. "}`)
	if code != http.StatusCreated {
		t.Fatalf("add domain status = %d body = %v", code, created)
	}
	if created["hostname"] != "app.example.com" || created["type"] != "custom" || created["status"] != "pending" {
		t.Fatalf("created domain = %v", created)
	}
	if created["dns_verification_target"] != "203.0.113.10" || !strings.Contains(created["dns_instructions"].(string), "203.0.113.10") {
		t.Fatalf("dns fields = %v", created)
	}
	domainID := created["id"].(string)
	expires := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	stored, err := srv.ctrl.Store().GetDomain(context.Background(), store.DomainID(domainID))
	if err != nil {
		t.Fatalf("get domain: %v", err)
	}
	stored.CertificateStatus = store.CertificateActive
	stored.CertificateExpiresAt = &expires
	if err := srv.ctrl.Store().UpdateDomain(context.Background(), stored); err != nil {
		t.Fatalf("update domain: %v", err)
	}
	code, list := doJSON(t, h, http.MethodGet, "/api/v1/services/"+sid+"/domains", "")
	if code != http.StatusOK {
		t.Fatalf("list domains status = %d body = %v", code, list)
	}
	domains := list["domains"].([]any)
	var item map[string]any
	for _, raw := range domains {
		candidate := raw.(map[string]any)
		if candidate["id"] == domainID {
			item = candidate
		}
	}
	if item == nil {
		t.Fatalf("custom domain missing from list = %v", domains)
	}
	if item["certificate_status"] != "active" || item["certificate_expires_at"] == "" || item["certificate_expires_at"] == nil {
		t.Fatalf("domain certificate fields = %v", item)
	}
	other := createService(t, h, env, `{"name":"other","type":"web","source":"image","image":"busybox:latest","container_port":80}`)
	code, conflict := doJSON(t, h, http.MethodPost, "/api/v1/services/"+other+"/domains", `{"hostname":"APP.EXAMPLE.COM"}`)
	if code != http.StatusConflict || conflict["error"].(map[string]any)["code"] != codeConflict {
		t.Fatalf("duplicate domain status = %d body = %v", code, conflict)
	}
	code, malformed := doJSON(t, h, http.MethodPost, "/api/v1/services/"+sid+"/domains", `{"hostname":"bad host"}`)
	if code != http.StatusBadRequest || malformed["error"].(map[string]any)["code"] != codeValidation {
		t.Fatalf("malformed domain status = %d body = %v", code, malformed)
	}
	managed, err := srv.ctrl.EnsureDomain(context.Background(), mustService(t, srv, store.ServiceID(sid)))
	if err != nil {
		t.Fatalf("ensure managed domain: %v", err)
	}
	code, _ = doJSON(t, h, http.MethodDelete, "/api/v1/services/"+sid+"/domains/"+string(managed.ID), "")
	if code != http.StatusBadRequest {
		t.Fatalf("delete managed status = %d", code)
	}
	code, _ = doJSON(t, h, http.MethodDelete, "/api/v1/services/"+sid+"/domains/"+domainID, "")
	if code != http.StatusOK {
		t.Fatalf("delete custom status = %d", code)
	}
}

func mustService(t *testing.T, srv *Server, id store.ServiceID) *store.Service {
	t.Helper()
	sv, err := srv.ctrl.Store().GetService(context.Background(), id)
	if err != nil {
		t.Fatalf("get service: %v", err)
	}
	return sv
}

func TestManagedDomainListedForDeployedService(t *testing.T) {
	h := newTestAPI(t)
	_, _, sid := setupProjectAndService(t, h)
	code, op := doJSON(t, h, http.MethodPost, "/api/v1/services/"+sid+"/deploy", "")
	if code != http.StatusAccepted {
		t.Fatalf("deploy status = %d body = %v", code, op)
	}
	waitOperationTerminal(t, h, op["id"].(string))
	code, list := doJSON(t, h, http.MethodGet, "/api/v1/services/"+sid+"/domains", "")
	if code != http.StatusOK {
		t.Fatalf("list domains status = %d body = %v", code, list)
	}
	domains := list["domains"].([]any)
	if len(domains) != 1 {
		t.Fatalf("deployed domains = %v", domains)
	}
	item := domains[0].(map[string]any)
	if item["hostname"] != "web.production.demo.example.com" || item["type"] != "managed" || item["status"] != "active" || item["certificate_status"] == "" {
		t.Fatalf("managed domain = %v", item)
	}
}
