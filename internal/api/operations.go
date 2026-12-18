package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/flotilla-paas/flotilla-core/internal/lifecycle"
	"github.com/flotilla-paas/flotilla-core/internal/store"
)

type operationResponse struct {
	*store.Operation
	OperationID lifecycle.OperationID `json:"operation_id"`
}

func writeOperation(w http.ResponseWriter, code int, op *store.Operation) {
	writeJSON(w, code, operationResponse{Operation: op, OperationID: op.ID})
}

func requestFingerprint(parts ...string) string {
	h := sha256.New()
	for _, part := range parts {
		h.Write([]byte(part))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}

func isLifecycleError(err error) bool {
	var te *lifecycle.TransitionError
	if errors.As(err, &te) {
		return true
	}
	return errors.Is(err, lifecycle.ErrIllegalTransition) || errors.Is(err, lifecycle.ErrCancellationRejected) || errors.Is(err, lifecycle.ErrConflict) || errors.Is(err, lifecycle.ErrOperationInProgress) || errors.Is(err, lifecycle.ErrOperationNotActive) || errors.Is(err, lifecycle.ErrNoRetryableOperation) || errors.Is(err, lifecycle.ErrInvalidScale) || errors.Is(err, lifecycle.ErrServiceDestroyed) || errors.Is(err, lifecycle.ErrIncompleteOperation) || errors.Is(err, lifecycle.ErrStaleOperation)
}

func lifecycleErrorResponse(err error) (string, int, string) {
	var te *lifecycle.TransitionError
	if !errors.As(err, &te) {
		if errors.Is(err, lifecycle.ErrInvalidScale) {
			return codeValidation, http.StatusBadRequest, "replicas must be at least one"
		}
		return codeConflict, http.StatusConflict, "conflict"
	}
	msg := te.Message
	if msg == "" {
		msg = te.Error()
	}
	switch te.Code {
	case lifecycle.ErrorInvalidScale:
		return codeValidation, http.StatusBadRequest, msg
	case lifecycle.ErrorIllegalTransition, lifecycle.ErrorCancellationRejected, lifecycle.ErrorOperationInProgress, lifecycle.ErrorOperationNotActive, lifecycle.ErrorNoRetryableOperation, lifecycle.ErrorServiceDestroyed, lifecycle.ErrorIncompleteOperation, lifecycle.ErrorStaleOperation:
		return codeConflict, http.StatusConflict, msg
	default:
		return codeConflict, http.StatusConflict, msg
	}
}

func (s *Server) idempotentOperation(w http.ResponseWriter, r *http.Request, fingerprint string, create func(context.Context) (*store.Operation, error)) {
	s.idempotencyMu.Lock()
	defer s.idempotencyMu.Unlock()
	key := store.IdempotencyKey(strings.TrimSpace(r.Header.Get("Idempotency-Key")))
	if key != "" {
		rec, err := s.ctrl.Store().GetIdempotencyRecord(r.Context(), key)
		if err == nil {
			now := time.Now().UTC()
			if rec.ExpiresAt.After(now) {
				if rec.Fingerprint != fingerprint {
					writeErr(w, r, http.StatusConflict, codeConflict, "idempotency key reused for a different request", nil)
					return
				}
				op, oerr := s.ctrl.Store().GetOperation(r.Context(), rec.OperationID)
				if oerr != nil {
					s.fail(w, r, oerr)
					return
				}
				writeOperation(w, http.StatusAccepted, op)
				return
			}
			if derr := s.ctrl.Store().DeleteIdempotencyRecord(r.Context(), key); derr != nil {
				s.fail(w, r, derr)
				return
			}
		} else if !errors.Is(err, store.ErrNotFound) {
			s.fail(w, r, err)
			return
		}
	}
	op, err := create(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if key != "" {
		now := time.Now().UTC()
		rec := &store.IdempotencyRecord{
			Key:         key,
			Fingerprint: fingerprint,
			OperationID: op.ID,
			CreatedAt:   now,
			ExpiresAt:   now.Add(24 * time.Hour),
		}
		if err := s.ctrl.Store().CreateIdempotencyRecord(r.Context(), rec); err != nil {
			if errors.Is(err, store.ErrConflict) {
				existing, gerr := s.ctrl.Store().GetIdempotencyRecord(r.Context(), key)
				if gerr == nil && existing.Fingerprint == fingerprint {
					if prev, oerr := s.ctrl.Store().GetOperation(r.Context(), existing.OperationID); oerr == nil {
						writeOperation(w, http.StatusAccepted, prev)
						return
					}
				}
				writeErr(w, r, http.StatusConflict, codeConflict, "idempotency key reused for a different request", nil)
				return
			}
			s.fail(w, r, err)
			return
		}
	}
	writeOperation(w, http.StatusAccepted, op)
}

func (s *Server) destroyService(w http.ResponseWriter, r *http.Request) {
	var body struct {
		PurgeData bool `json:"purge_data"`
	}
	if r.Body != nil {
		if err := decode(r, &body); err != nil && !errors.Is(err, io.EOF) {
			writeErr(w, r, http.StatusBadRequest, codeInvalid, "invalid body", nil)
			return
		}
	}
	sid := store.ServiceID(r.PathValue("id"))
	fp := requestFingerprint("destroy", string(sid), strconv.FormatBool(body.PurgeData))
	s.idempotentOperation(w, r, fp, func(ctx context.Context) (*store.Operation, error) {
		return s.ctrl.StartDestroy(ctx, sid, body.PurgeData)
	})
}

func firstQueryValue(r *http.Request, keys ...string) string {
	for _, key := range keys {
		if v := strings.TrimSpace(r.URL.Query().Get(key)); v != "" {
			return v
		}
	}
	return ""
}

func (s *Server) listOperations(w http.ResponseWriter, r *http.Request) {
	filter := store.OperationFilter{
		ServiceID:     store.ServiceID(firstQueryValue(r, "service_id", "service")),
		EnvironmentID: store.EnvironmentID(firstQueryValue(r, "environment_id", "environment", "env")),
		ProjectID:     store.ProjectID(firstQueryValue(r, "project_id", "project")),
		Status:        lifecycle.OperationStatus(firstQueryValue(r, "status")),
	}
	ops, err := s.ctrl.Store().ListOperations(r.Context(), filter)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writePage(w, r, "operations", pageModels(ops, func(op *store.Operation) (string, time.Time) {
		return string(op.ID), op.CreatedAt
	}), true)
}

func (s *Server) getOperation(w http.ResponseWriter, r *http.Request) {
	op, err := s.ctrl.Store().GetOperation(r.Context(), lifecycle.OperationID(r.PathValue("id")))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeOperation(w, http.StatusOK, op)
}

func (s *Server) cancelOperation(w http.ResponseWriter, r *http.Request) {
	op, err := s.ctrl.CancelOperation(r.Context(), lifecycle.OperationID(r.PathValue("id")))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeOperation(w, http.StatusOK, op)
}

func (s *Server) retryOperation(w http.ResponseWriter, r *http.Request) {
	opID := lifecycle.OperationID(r.PathValue("id"))
	fp := requestFingerprint("retry", string(opID))
	s.idempotentOperation(w, r, fp, func(ctx context.Context) (*store.Operation, error) {
		return s.ctrl.RetryOperation(ctx, opID)
	})
}

func parseLastEventID(r *http.Request) (store.OperationEventID, error) {
	raw := strings.TrimSpace(r.Header.Get("Last-Event-ID"))
	if raw == "" {
		raw = strings.TrimSpace(r.URL.Query().Get("last_event_id"))
	}
	if raw == "" {
		return 0, nil
	}
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || n < 0 {
		return 0, errors.New("invalid last event id")
	}
	return store.OperationEventID(n), nil
}

func writeSSEIDEvent(w http.ResponseWriter, f http.Flusher, id store.OperationEventID, event string, data []byte) bool {
	if _, err := fmt.Fprintf(w, "id: %d\nevent: %s\n", id, event); err != nil {
		return false
	}
	for _, line := range splitLines(string(data)) {
		if _, err := fmt.Fprintf(w, "data: %s\n", line); err != nil {
			return false
		}
	}
	if _, err := fmt.Fprint(w, "\n"); err != nil {
		return false
	}
	f.Flush()
	return true
}

func (s *Server) operationEvents(w http.ResponseWriter, r *http.Request) {
	opID := lifecycle.OperationID(r.PathValue("id"))
	if _, err := s.ctrl.Store().GetOperation(r.Context(), opID); err != nil {
		s.fail(w, r, err)
		return
	}
	last, err := parseLastEventID(r)
	if err != nil {
		writeErr(w, r, http.StatusBadRequest, codeInvalid, "invalid Last-Event-ID", nil)
		return
	}
	f, ok := sseHeaders(w)
	if !ok {
		writeErr(w, r, http.StatusInternalServerError, codeInternal, "streaming unsupported", nil)
		return
	}
	poll := time.NewTicker(25 * time.Millisecond)
	defer poll.Stop()
	heartbeat := time.NewTicker(time.Second)
	defer heartbeat.Stop()
	done := r.Context().Done()
	emit := func() bool {
		events, lerr := s.ctrl.Store().ListOperationEvents(r.Context(), opID, last)
		if lerr != nil {
			return false
		}
		for _, ev := range events {
			data, merr := json.Marshal(ev)
			if merr != nil {
				return false
			}
			if !writeSSEIDEvent(w, f, ev.ID, string(ev.Kind), data) {
				return false
			}
			last = ev.ID
		}
		return true
	}
	for {
		if !emit() {
			return
		}
		op, oerr := s.ctrl.Store().GetOperation(r.Context(), opID)
		if oerr == nil && !operationActive(op.Status) {
			if !emit() {
				return
			}
			return
		}
		select {
		case <-done:
			return
		case <-poll.C:
		case <-heartbeat.C:
			if _, err := fmt.Fprint(w, "event: heartbeat\ndata: {}\n\n"); err != nil {
				return
			}
			f.Flush()
		}
	}
}

func operationActive(status lifecycle.OperationStatus) bool {
	return status == lifecycle.OperationPending || status == lifecycle.OperationRunning
}
