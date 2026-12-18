package api

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/flotilla-paas/flotilla-core/internal/reconciler"
	"github.com/flotilla-paas/flotilla-core/internal/store"
)

type webhookResponse struct {
	ServiceID        store.ServiceID `json:"service_id"`
	EndpointURL      string          `json:"endpoint_url"`
	Ref              string          `json:"ref"`
	SecretConfigured bool            `json:"secret_configured"`
	CreatedAt        time.Time       `json:"created_at"`
	UpdatedAt        time.Time       `json:"updated_at"`
	RotatedAt        *time.Time      `json:"rotated_at,omitempty"`
	Secret           string          `json:"secret,omitempty"`
}

func newWebhookResponse(serviceID store.ServiceID, cfg *store.WebhookConfig) webhookResponse {
	return webhookResponse{
		ServiceID:        serviceID,
		EndpointURL:      "/api/v1/webhooks/git/" + string(serviceID),
		Ref:              cfg.Ref,
		SecretConfigured: cfg.SecretSealed != "",
		CreatedAt:        cfg.CreatedAt,
		UpdatedAt:        cfg.UpdatedAt,
		RotatedAt:        cfg.RotatedAt,
	}
}

func (s *Server) getWebhook(w http.ResponseWriter, r *http.Request) {
	serviceID := store.ServiceID(r.PathValue("id"))
	cfg, err := s.ctrl.GetWebhookConfig(r.Context(), serviceID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, newWebhookResponse(serviceID, cfg))
}

func decodeWebhookRef(r *http.Request) (*string, bool) {
	var body struct {
		Ref    *string `json:"ref"`
		Branch *string `json:"branch"`
	}
	if r.Body != nil {
		if err := decode(r, &body); err != nil && !errors.Is(err, io.EOF) {
			return nil, false
		}
	}
	if body.Ref != nil {
		return body.Ref, true
	}
	return body.Branch, true
}

func (s *Server) rotateWebhook(w http.ResponseWriter, r *http.Request) {
	ref, ok := decodeWebhookRef(r)
	if !ok {
		writeErr(w, r, http.StatusBadRequest, codeInvalid, "invalid body", nil)
		return
	}
	serviceID := store.ServiceID(r.PathValue("id"))
	cfg, secret, err := s.ctrl.RotateWebhookSecret(r.Context(), serviceID, ref)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	resp := newWebhookResponse(serviceID, cfg)
	resp.Secret = secret
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) createWebhook(w http.ResponseWriter, r *http.Request) {
	ref, ok := decodeWebhookRef(r)
	if !ok {
		writeErr(w, r, http.StatusBadRequest, codeInvalid, "invalid body", nil)
		return
	}
	serviceID := store.ServiceID(r.PathValue("id"))
	cfg, secret, err := s.ctrl.ConfigureWebhook(r.Context(), serviceID, ref)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	resp := newWebhookResponse(serviceID, cfg)
	resp.Secret = secret
	code := http.StatusOK
	if secret != "" {
		code = http.StatusCreated
	}
	writeJSON(w, code, resp)
}

func verifyWebhookHMAC(header string, body []byte, secret string) bool {
	parts := strings.SplitN(strings.TrimSpace(header), "=", 2)
	if len(parts) != 2 || !strings.EqualFold(parts[0], "sha256") {
		return false
	}
	provided, err := hex.DecodeString(strings.TrimSpace(parts[1]))
	if err != nil {
		return false
	}
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write(body)
	return hmac.Equal(mac.Sum(nil), provided)
}

func verifyWebhookSignature(r *http.Request, body []byte, secret string) (bool, bool) {
	present := false
	valid := false
	if v := r.Header.Get("X-Hub-Signature-256"); v != "" {
		present = true
		if verifyWebhookHMAC(v, body, secret) {
			valid = true
		}
	}
	if v := r.Header.Get("X-Flotilla-Signature"); v != "" {
		present = true
		if verifyWebhookHMAC(v, body, secret) {
			valid = true
		}
	}
	if v := r.Header.Get("X-Gitlab-Token"); v != "" {
		present = true
		if subtle.ConstantTimeCompare([]byte(v), []byte(secret)) == 1 {
			valid = true
		}
	}
	return present, valid
}

type webhookCommitID string

type webhookCommit struct {
	ID webhookCommitID `json:"id"`
}

type gitWebhookPayload struct {
	Ref         string          `json:"ref"`
	After       string          `json:"after"`
	CheckoutSHA string          `json:"checkout_sha"`
	Commit      string          `json:"commit"`
	SHA         string          `json:"sha"`
	Event       string          `json:"event"`
	EventName   string          `json:"event_name"`
	Action      string          `json:"action"`
	Zen         string          `json:"zen"`
	Deleted     bool            `json:"deleted"`
	Commits     []webhookCommit `json:"commits"`
}

func zeroWebhookSHA(value string) bool {
	sha := strings.TrimSpace(value)
	if len(sha) < 40 {
		return false
	}
	for _, ch := range sha {
		if ch != '0' {
			return false
		}
	}
	return true
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		v = strings.TrimSpace(v)
		if v != "" {
			return v
		}
	}
	return ""
}

func webhookHeaderEvent(r *http.Request) (string, bool) {
	gh := strings.TrimSpace(r.Header.Get("X-GitHub-Event"))
	gl := strings.TrimSpace(r.Header.Get("X-Gitlab-Event"))
	fl := strings.TrimSpace(r.Header.Get("X-Flotilla-Event"))
	if strings.EqualFold(gh, "ping") || strings.EqualFold(gl, "ping") || strings.EqualFold(fl, "ping") ||
		strings.Contains(strings.ToLower(gl), "ping") {
		return "ping", true
	}
	if gh != "" && !strings.EqualFold(gh, "push") {
		return "event", true
	}
	if gl != "" {
		lower := strings.ToLower(gl)
		if lower != "push hook" && lower != "push" && lower != "repo push" {
			return "event", true
		}
	}
	if fl != "" && !strings.EqualFold(fl, "push") {
		return "event", true
	}
	return "", false
}

func webhookDeliveryKey(r *http.Request) string {
	return firstNonEmpty(
		r.Header.Get("X-GitHub-Delivery"),
		r.Header.Get("X-Gitlab-Delivery"),
		r.Header.Get("X-Gitlab-Event-UUID"),
		r.Header.Get("X-Flotilla-Delivery"),
		r.Header.Get("X-Flotilla-Delivery-Id"),
	)
}

func (s *Server) gitWebhook(w http.ResponseWriter, r *http.Request) {
	serviceID := store.ServiceID(r.PathValue("service"))
	cfg, secret, err := s.ctrl.OpenWebhookConfig(r.Context(), serviceID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(nil, r.Body, 1<<20))
	if err != nil {
		writeErr(w, r, http.StatusBadRequest, codeInvalid, "invalid webhook body", nil)
		return
	}
	if err := r.Body.Close(); err != nil {
		writeErr(w, r, http.StatusBadRequest, codeInvalid, "invalid webhook body", nil)
		return
	}
	present, valid := verifyWebhookSignature(r, body, secret)
	rateKey := "webhook:" + s.clientKey(r)
	if !present || !valid {
		if err := s.reserveAttempt(rateKey); err != nil {
			s.writeAuthError(w, r, err)
			return
		}
		if !present {
			writeErr(w, r, http.StatusUnauthorized, codeUnauthenticated, "webhook signature required", nil)
			return
		}
		writeErr(w, r, http.StatusForbidden, codeForbidden, "invalid webhook signature", nil)
		return
	}
	s.auth.ResetAttempts(rateKey)
	if reason, ignored := webhookHeaderEvent(r); ignored {
		writeJSON(w, http.StatusOK, map[string]any{"status": "ignored", "reason": reason})
		return
	}
	var payload gitWebhookPayload
	if len(strings.TrimSpace(string(body))) == 0 {
		writeErr(w, r, http.StatusBadRequest, codeInvalid, "invalid webhook body", nil)
		return
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		writeErr(w, r, http.StatusBadRequest, codeInvalid, "invalid webhook body", nil)
		return
	}
	bodyEvent := firstNonEmpty(payload.Event, payload.EventName)
	if strings.EqualFold(bodyEvent, "ping") || strings.Contains(strings.ToLower(bodyEvent), "ping") {
		writeJSON(w, http.StatusOK, map[string]any{"status": "ignored", "reason": "ping"})
		return
	}
	if bodyEvent != "" && !strings.EqualFold(bodyEvent, "push") {
		writeJSON(w, http.StatusOK, map[string]any{"status": "ignored", "reason": "event"})
		return
	}
	if payload.Zen != "" && payload.Ref == "" {
		writeJSON(w, http.StatusOK, map[string]any{"status": "ignored", "reason": "ping"})
		return
	}
	if payload.Deleted || zeroWebhookSHA(payload.After) {
		writeJSON(w, http.StatusOK, map[string]any{"status": "ignored", "reason": "deleted"})
		return
	}
	payloadRef := reconciler.NormalizeWebhookRef(payload.Ref)
	configRef := reconciler.NormalizeWebhookRef(cfg.Ref)
	if payloadRef == "" || configRef == "" || payloadRef != configRef {
		writeJSON(w, http.StatusOK, map[string]any{"status": "ignored", "reason": "ref"})
		return
	}
	commit := firstNonEmpty(payload.After, payload.CheckoutSHA, payload.Commit, payload.SHA)
	if commit == "" && len(payload.Commits) > 0 {
		commit = strings.TrimSpace(string(payload.Commits[len(payload.Commits)-1].ID))
	}
	delivery := webhookDeliveryKey(r)
	keys := make([]string, 0, 2)
	if delivery != "" {
		keys = append(keys, "delivery:"+delivery)
	}
	if commit != "" {
		keys = append(keys, "commit:"+payloadRef+":"+commit)
	}
	if len(keys) == 0 {
		keys = append(keys, "ref:"+payloadRef)
	}
	s.webhookMu.Lock()
	defer s.webhookMu.Unlock()
	for _, key := range keys {
		record, derr := s.ctrl.Store().GetWebhookDelivery(r.Context(), serviceID, key)
		if derr == nil {
			op, oerr := s.ctrl.Store().GetOperation(r.Context(), record.OperationID)
			if oerr != nil {
				s.fail(w, r, oerr)
				return
			}
			writeOperation(w, http.StatusAccepted, op)
			return
		}
		if !errors.Is(derr, store.ErrNotFound) {
			s.fail(w, r, derr)
			return
		}
	}
	metadata := firstNonEmpty(delivery, commit)
	if metadata != "" {
		metadata = "git-webhook:" + metadata
	}
	op, _, err := s.ctrl.StartDeploy(r.Context(), serviceID, metadata, reconciler.OperationOptions{
		RequestMetadata:   requestID(r),
		WebhookDedupeKeys: keys,
	})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeOperation(w, http.StatusAccepted, op)
}
