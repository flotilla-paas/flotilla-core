package api

import (
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/flotilla-paas/flotilla-core/internal/reconciler"
	"github.com/flotilla-paas/flotilla-core/internal/store"
)

func (s *Server) listNodes(w http.ResponseWriter, r *http.Request) {
	nodes, err := s.ctrl.ListNodes(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writePage(w, r, "nodes", pageModels(nodes, func(n *store.Node) (string, time.Time) { return string(n.ID), n.CreatedAt }), false)
}

func (s *Server) getNode(w http.ResponseWriter, r *http.Request) {
	node, err := s.ctrl.GetNode(r.Context(), store.NodeID(r.PathValue("id")))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, node)
}

func (s *Server) patchNode(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Draining       *bool   `json:"draining"`
		ConnectionHint *string `json:"connection_hint"`
	}
	if err := decode(r, &body); err != nil {
		writeErr(w, r, http.StatusBadRequest, codeInvalid, "invalid body", nil)
		return
	}
	node, err := s.ctrl.UpdateNode(r.Context(), store.NodeID(r.PathValue("id")), reconciler.NodeUpdateInput{
		Draining:       body.Draining,
		ConnectionHint: body.ConnectionHint,
	})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, node)
}

func (s *Server) deleteNode(w http.ResponseWriter, r *http.Request) {
	if err := s.ctrl.DeleteNode(r.Context(), store.NodeID(r.PathValue("id"))); err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func (s *Server) createNodeEnrollmentKey(w http.ResponseWriter, r *http.Request) {
	var body struct {
		TTLSeconds int `json:"ttl_seconds"`
	}
	if r.Body != nil {
		if err := decode(r, &body); err != nil && !errors.Is(err, io.EOF) {
			writeErr(w, r, http.StatusBadRequest, codeInvalid, "invalid body", nil)
			return
		}
	}
	ttl := time.Duration(body.TTLSeconds) * time.Second
	if ttl <= 0 {
		ttl = time.Hour
	}
	key, command, rec, err := s.ctrl.CreateNodeEnrollmentKey(r.Context(), ttl)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"id":             rec.ID,
		"prefix":         rec.Prefix,
		"expires_at":     rec.ExpiresAt,
		"key":            key,
		"command":        command,
		"enrollment_key": rec,
	})
}
