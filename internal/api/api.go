package api

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/flotilla-paas/flotilla-core/internal/auth"
	"github.com/flotilla-paas/flotilla-core/internal/reconciler"
	"github.com/flotilla-paas/flotilla-core/internal/store"
)

const (
	defaultPageLimit = 50
	maxPageLimit     = 200

	codeInvalid          = "invalid_request"
	codeValidation       = "validation_failed"
	codeNotFound         = "not_found"
	codeMethodNotAllowed = "method_not_allowed"
	codeConflict         = "conflict"
	codeInternal         = "internal_error"
)

type Server struct {
	ctrl           *reconciler.Controller
	mux            *http.ServeMux
	auth           *auth.Service
	allowedOrigins map[string]struct{}
}

type apiErrorBody struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Details any    `json:"details,omitempty"`
}

type apiErrorEnvelope struct {
	Error   apiErrorBody `json:"error"`
	Request string       `json:"request_id"`
}

func New(ctrl *reconciler.Controller, authConfig ...auth.Config) *Server {
	cfg := auth.DefaultConfig()
	if len(authConfig) > 0 {
		cfg = authConfig[0]
	}
	origins := make(map[string]struct{}, len(cfg.AllowedOrigins)+1)
	for _, origin := range cfg.AllowedOrigins {
		origin = strings.TrimRight(strings.TrimSpace(origin), "/")
		if origin != "" {
			origins[origin] = struct{}{}
		}
	}
	if console := strings.TrimRight(strings.TrimSpace(cfg.ConsoleOrigin), "/"); console != "" {
		origins[console] = struct{}{}
	}
	s := &Server{ctrl: ctrl, mux: http.NewServeMux(), auth: auth.New(ctrl.Store(), cfg), allowedOrigins: origins}
	s.routes()
	return s
}

func (s *Server) Auth() *auth.Service {
	return s.auth
}

func (s *Server) Handler() http.Handler {
	return requestIDMiddleware(s.corsMiddleware(s.authMiddleware(envelopeMiddleware(logMiddleware(s.mux)))))
}

func (s *Server) routes() {
	m := s.mux
	m.HandleFunc("GET /api/v1/health", s.health)
	m.HandleFunc("GET /api/v1/version", s.version)

	m.HandleFunc("POST /api/v1/setup", s.setup)
	m.HandleFunc("POST /api/v1/auth/login", s.login)
	m.HandleFunc("POST /api/v1/auth/logout", s.logout)
	m.HandleFunc("POST /api/v1/auth/logout-all", s.logoutAll)
	m.HandleFunc("GET /api/v1/auth/session", s.sessionInfo)
	m.HandleFunc("POST /api/v1/auth/password", s.changePassword)
	m.HandleFunc("POST /api/v1/auth/change-password", s.changePassword)
	m.HandleFunc("POST /api/v1/auth/tokens", s.createToken)
	m.HandleFunc("GET /api/v1/auth/tokens", s.listTokens)
	m.HandleFunc("DELETE /api/v1/auth/tokens/{id}", s.revokeToken)
	m.HandleFunc("POST /api/v1/auth/tokens/{id}/revoke", s.revokeToken)
	m.HandleFunc("POST /api/v1/tokens", s.createToken)
	m.HandleFunc("GET /api/v1/tokens", s.listTokens)
	m.HandleFunc("DELETE /api/v1/tokens/{id}", s.revokeToken)

	m.HandleFunc("GET /login", s.loginPage)
	m.HandleFunc("POST /login", s.loginForm)

	m.HandleFunc("POST /api/v1/projects", s.createProject)
	m.HandleFunc("GET /api/v1/projects", s.listProjects)
	m.HandleFunc("GET /api/v1/projects/{project}", s.getProject)
	m.HandleFunc("PATCH /api/v1/projects/{project}", s.patchProject)
	m.HandleFunc("DELETE /api/v1/projects/{project}", s.deleteProject)
	m.HandleFunc("GET /api/v1/projects/{project}/environments", s.listEnvironments)
	m.HandleFunc("POST /api/v1/projects/{project}/environments", s.createEnvironment)

	m.HandleFunc("GET /api/v1/environments/{env}", s.getEnvironment)
	m.HandleFunc("PATCH /api/v1/environments/{env}", s.patchEnvironment)
	m.HandleFunc("DELETE /api/v1/environments/{env}", s.deleteEnvironment)
	m.HandleFunc("GET /api/v1/environments/{env}/services", s.listServices)
	m.HandleFunc("POST /api/v1/environments/{env}/services", s.createService)

	m.HandleFunc("GET /api/v1/services/{id}", s.getService)
	m.HandleFunc("PATCH /api/v1/services/{id}", s.patchService)
	m.HandleFunc("DELETE /api/v1/services/{id}", s.deleteService)
	m.HandleFunc("POST /api/v1/services/{id}/deploy", s.deploy)
	m.HandleFunc("POST /api/v1/services/{id}/scale", s.scale)
	m.HandleFunc("POST /api/v1/services/{id}/rollback", s.rollback)
	m.HandleFunc("GET /api/v1/services/{id}/releases", s.listReleases)
	m.HandleFunc("GET /api/v1/services/{id}/events", s.listEvents)
	m.HandleFunc("GET /api/v1/services/{id}/domains", s.listDomains)
	m.HandleFunc("GET /api/v1/services/{id}/metrics", s.metrics)
	m.HandleFunc("GET /api/v1/services/{id}/logs", s.logs)
	m.HandleFunc("GET /api/v1/services/{id}/metrics/stream", s.metricsStream)

	m.HandleFunc("GET /api/v1/services/{id}/env", s.listEnv)
	m.HandleFunc("PUT /api/v1/services/{id}/env", s.setEnv)
	m.HandleFunc("POST /api/v1/services/{id}/env/import", s.importEnv)
	m.HandleFunc("DELETE /api/v1/services/{id}/env/{key}", s.deleteEnv)

	m.HandleFunc("POST /api/v1/services/{id}/attach", s.attach)
	m.HandleFunc("GET /api/v1/services/{id}/attachments", s.listAttachments)
	m.HandleFunc("DELETE /api/v1/services/{id}/attach/{attachment_id}", s.detach)

	m.HandleFunc("GET /api/v1/releases/{id}/buildlog", s.buildLog)
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		return
	}
}

func writeErr(w http.ResponseWriter, r *http.Request, code int, errCode, msg string, details any) {
	writeJSON(w, code, apiErrorEnvelope{
		Error:   apiErrorBody{Code: errCode, Message: msg, Details: details},
		Request: requestID(r),
	})
}

func (s *Server) fail(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, reconciler.ErrValidation):
		writeErr(w, r, http.StatusBadRequest, codeValidation, trimErr(err, "validation: "), nil)
	case errors.Is(err, store.ErrEnvironmentMismatch):
		writeErr(w, r, http.StatusBadRequest, codeValidation, "attachment crosses environments", nil)
	case errors.Is(err, store.ErrConflict):
		writeErr(w, r, http.StatusConflict, codeConflict, trimErr(err, "conflict: "), nil)
	case errors.Is(err, store.ErrNotFound):
		writeErr(w, r, http.StatusNotFound, codeNotFound, "resource not found", nil)
	default:
		writeErr(w, r, http.StatusInternalServerError, codeInternal, "internal server error", nil)
	}
}

func trimErr(err error, prefix string) string {
	return strings.TrimSpace(strings.TrimPrefix(err.Error(), prefix))
}

func decode(r *http.Request, v any) (err error) {
	defer func() {
		if closeErr := r.Body.Close(); closeErr != nil && err == nil {
			err = closeErr
		}
	}()
	return json.NewDecoder(r.Body).Decode(v)
}

func newRequestID() string {
	b := make([]byte, 12)
	if _, err := rand.Read(b); err != nil {
		return "req_" + strconv.FormatInt(time.Now().UnixNano(), 16)
	}
	return "req_" + hex.EncodeToString(b)
}

func validRequestID(raw string) bool {
	if raw == "" || len(raw) > 128 {
		return false
	}
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_' || c == '.' {
			continue
		}
		return false
	}
	return true
}

type requestIDContextKey struct{}

func requestID(r *http.Request) string {
	if id, ok := r.Context().Value(requestIDContextKey{}).(string); ok && validRequestID(id) {
		return id
	}
	if raw := r.Header.Get("X-Request-Id"); validRequestID(raw) {
		return raw
	}
	return newRequestID()
}

func requestIDMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := r.Header.Get("X-Request-Id")
		if !validRequestID(id) {
			id = newRequestID()
		}
		r.Header.Set("X-Request-Id", id)
		w.Header().Set("X-Request-Id", id)
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), requestIDContextKey{}, id)))
	})
}

type responseStatusWriter struct {
	http.ResponseWriter
	status    int
	intercept bool
}

func (w *responseStatusWriter) WriteHeader(code int) {
	if (code == http.StatusNotFound || code == http.StatusMethodNotAllowed) && !strings.HasPrefix(w.Header().Get("Content-Type"), "application/json") {
		w.status = code
		w.intercept = true
		return
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *responseStatusWriter) Write(b []byte) (int, error) {
	if w.intercept {
		return len(b), nil
	}
	return w.ResponseWriter.Write(b)
}

func (w *responseStatusWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func envelopeMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rw := &responseStatusWriter{ResponseWriter: w}
		next.ServeHTTP(rw, r)
		if !rw.intercept {
			return
		}
		if rw.status == http.StatusMethodNotAllowed {
			writeErr(w, r, rw.status, codeMethodNotAllowed, "method not allowed", nil)
			return
		}
		writeErr(w, r, http.StatusNotFound, codeNotFound, "resource not found", nil)
	})
}

func logMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r)
	})
}

func pageLimit(r *http.Request) int {
	n, err := strconv.Atoi(r.URL.Query().Get("limit"))
	if err != nil || n < 1 {
		return defaultPageLimit
	}
	if n > maxPageLimit {
		return maxPageLimit
	}
	return n
}

type cursorToken string

type pageCursorValue struct {
	Offset        int         `json:"offset"`
	LastID        cursorToken `json:"last_id,omitempty"`
	LastCreatedAt time.Time   `json:"last_created_at,omitempty"`
}

func encodePageCursor(c pageCursorValue) string {
	b, err := json.Marshal(c)
	if err != nil {
		return ""
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

func pageCursor(r *http.Request) (pageCursorValue, error) {
	raw := r.URL.Query().Get("cursor")
	if raw == "" {
		return pageCursorValue{}, nil
	}
	b, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return pageCursorValue{}, err
	}
	var c pageCursorValue
	if err := json.Unmarshal(b, &c); err != nil {
		return pageCursorValue{}, err
	}
	if c.Offset < 0 {
		return pageCursorValue{}, errors.New("invalid cursor")
	}
	if (c.LastID == "") != c.LastCreatedAt.IsZero() {
		return pageCursorValue{}, errors.New("invalid cursor")
	}
	return c, nil
}

type pageItem interface {
	PageID() string
	PageCreatedAt() time.Time
}

type pagedModel[T any] struct {
	item      T
	key       cursorToken
	createdAt time.Time
}

func (p pagedModel[T]) PageID() string           { return string(p.key) }
func (p pagedModel[T]) PageCreatedAt() time.Time { return p.createdAt }
func (p pagedModel[T]) MarshalJSON() ([]byte, error) {
	return json.Marshal(p.item)
}

func pageModels[T any](items []T, key func(T) (string, time.Time)) []pagedModel[T] {
	out := make([]pagedModel[T], 0, len(items))
	for _, item := range items {
		id, created := key(item)
		out = append(out, pagedModel[T]{item: item, key: cursorToken(id), createdAt: created})
	}
	return out
}

func resumeIndex[T pageItem](items []T, cursor pageCursorValue, descending bool) int {
	if cursor.LastID == "" {
		return cursor.Offset
	}
	for i := range items {
		if items[i].PageID() == string(cursor.LastID) {
			return i + 1
		}
	}
	if cursor.LastCreatedAt.IsZero() {
		return cursor.Offset
	}
	for i := range items {
		created := items[i].PageCreatedAt()
		if descending {
			if created.Before(cursor.LastCreatedAt) || (created.Equal(cursor.LastCreatedAt) && items[i].PageID() < string(cursor.LastID)) {
				return i
			}
		} else if created.After(cursor.LastCreatedAt) || (created.Equal(cursor.LastCreatedAt) && items[i].PageID() > string(cursor.LastID)) {
			return i
		}
	}
	return len(items)
}

func pageWindow[T pageItem](items []T, limit int) ([]T, string) {
	if len(items) <= limit {
		return items, ""
	}
	page := items[:limit]
	last := page[len(page)-1]
	next := encodePageCursor(pageCursorValue{
		Offset:        len(page),
		LastID:        cursorToken(last.PageID()),
		LastCreatedAt: last.PageCreatedAt(),
	})
	return page, next
}

func pageSlice[T pageItem](items []T, cursor pageCursorValue, limit int, descending bool) ([]T, string) {
	start := resumeIndex(items, cursor, descending)
	if start < 0 {
		start = 0
	}
	if start >= len(items) {
		return []T{}, ""
	}
	return pageWindow(items[start:], limit)
}

func writePageResult[T any](w http.ResponseWriter, r *http.Request, key string, page []T, limit int, next string) {
	out := map[string]any{key: page, "limit": limit}
	if next != "" {
		out["next_cursor"] = next
	}
	writeJSON(w, http.StatusOK, out)
}

func writePage[T pageItem](w http.ResponseWriter, r *http.Request, key string, items []T, descending bool) {
	cursor, err := pageCursor(r)
	if err != nil {
		writeErr(w, r, http.StatusBadRequest, codeInvalid, "invalid cursor", nil)
		return
	}
	limit := pageLimit(r)
	page, next := pageSlice(items, cursor, limit, descending)
	writePageResult(w, r, key, page, limit, next)
}

func (s *Server) health(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "time": time.Now().UTC()})
}

func (s *Server) version(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"name": "flotilla", "api": "v1"})
}

func (s *Server) projectByRef(r *http.Request, ref string) (*store.Project, error) {
	p, err := s.ctrl.Store().GetProject(r.Context(), store.ProjectID(ref))
	if err == nil {
		return p, nil
	}
	if !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	return s.ctrl.Store().GetProjectBySlug(r.Context(), ref)
}

func (s *Server) createProject(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name string `json:"name"`
	}
	if err := decode(r, &body); err != nil || strings.TrimSpace(body.Name) == "" {
		writeErr(w, r, http.StatusBadRequest, codeInvalid, "name is required", nil)
		return
	}
	p, err := s.ctrl.CreateProject(r.Context(), body.Name)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, p)
}

func (s *Server) listProjects(w http.ResponseWriter, r *http.Request) {
	ps, err := s.ctrl.Store().ListProjects(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writePage(w, r, "projects", pageModels(ps, func(p *store.Project) (string, time.Time) { return string(p.ID), p.CreatedAt }), false)
}

func (s *Server) getProject(w http.ResponseWriter, r *http.Request) {
	p, err := s.projectByRef(r, r.PathValue("project"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, p)
}

func (s *Server) patchProject(w http.ResponseWriter, r *http.Request) {
	p, err := s.projectByRef(r, r.PathValue("project"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var body struct {
		Name *string `json:"name"`
	}
	if err := decode(r, &body); err != nil {
		writeErr(w, r, http.StatusBadRequest, codeInvalid, "invalid body", nil)
		return
	}
	name := p.Name
	if body.Name != nil {
		name = *body.Name
	}
	updated, err := s.ctrl.UpdateProject(r.Context(), p.ID, name)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) deleteProject(w http.ResponseWriter, r *http.Request) {
	p, err := s.projectByRef(r, r.PathValue("project"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if err := s.ctrl.DeleteProject(r.Context(), p.ID); err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func (s *Server) listEnvironments(w http.ResponseWriter, r *http.Request) {
	p, err := s.projectByRef(r, r.PathValue("project"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	envs, err := s.ctrl.Store().ListEnvironments(r.Context(), p.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writePage(w, r, "environments", pageModels(envs, func(e *store.Environment) (string, time.Time) { return string(e.ID), e.CreatedAt }), false)
}

func (s *Server) createEnvironment(w http.ResponseWriter, r *http.Request) {
	p, err := s.projectByRef(r, r.PathValue("project"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var body struct {
		Name string `json:"name"`
	}
	if err := decode(r, &body); err != nil || strings.TrimSpace(body.Name) == "" {
		writeErr(w, r, http.StatusBadRequest, codeInvalid, "name is required", nil)
		return
	}
	env, err := s.ctrl.CreateEnvironment(r.Context(), p.ID, body.Name)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, env)
}

func (s *Server) environmentByRef(r *http.Request) (*store.Environment, error) {
	return s.ctrl.Store().GetEnvironment(r.Context(), store.EnvironmentID(r.PathValue("env")))
}

func (s *Server) getEnvironment(w http.ResponseWriter, r *http.Request) {
	env, err := s.environmentByRef(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, env)
}

func (s *Server) patchEnvironment(w http.ResponseWriter, r *http.Request) {
	env, err := s.environmentByRef(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var body struct {
		Name *string `json:"name"`
	}
	if err := decode(r, &body); err != nil {
		writeErr(w, r, http.StatusBadRequest, codeInvalid, "invalid body", nil)
		return
	}
	name := env.Name
	if body.Name != nil {
		name = *body.Name
	}
	updated, err := s.ctrl.UpdateEnvironment(r.Context(), env.ID, name)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) deleteEnvironment(w http.ResponseWriter, r *http.Request) {
	if err := s.ctrl.DeleteEnvironment(r.Context(), store.EnvironmentID(r.PathValue("env"))); err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func (s *Server) listServices(w http.ResponseWriter, r *http.Request) {
	env, err := s.environmentByRef(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	svcs, err := s.ctrl.Store().ListServicesByEnvironment(r.Context(), env.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writePage(w, r, "services", pageModels(svcs, func(s *store.Service) (string, time.Time) { return string(s.ID), s.CreatedAt }), false)
}

func (s *Server) createService(w http.ResponseWriter, r *http.Request) {
	env, err := s.environmentByRef(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var body struct {
		Name          string            `json:"name"`
		Type          store.ServiceType `json:"type"`
		Source        store.SourceType  `json:"source"`
		Image         string            `json:"image"`
		RepoURL       string            `json:"repo_url"`
		GitRef        string            `json:"git_ref"`
		BuildPath     string            `json:"build_path"`
		StartCmd      string            `json:"start_cmd"`
		ContainerPort int               `json:"container_port"`
		HealthPath    string            `json:"health_path"`
		Replicas      int               `json:"replicas"`
		Engine        store.EngineType  `json:"engine"`
	}
	if err := decode(r, &body); err != nil {
		writeErr(w, r, http.StatusBadRequest, codeInvalid, "invalid body", nil)
		return
	}
	in := reconciler.CreateServiceInput{
		ProjectID:     env.ProjectID,
		EnvironmentID: env.ID,
		Name:          body.Name,
		Type:          body.Type,
		Source:        body.Source,
		Image:         body.Image,
		RepoURL:       body.RepoURL,
		GitRef:        body.GitRef,
		BuildPath:     body.BuildPath,
		StartCmd:      body.StartCmd,
		ContainerPort: body.ContainerPort,
		HealthPath:    body.HealthPath,
		Replicas:      body.Replicas,
		Engine:        body.Engine,
	}
	sv, err := s.ctrl.CreateService(r.Context(), in)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, sv)
}

func (s *Server) getService(w http.ResponseWriter, r *http.Request) {
	sv, err := s.ctrl.Store().GetService(r.Context(), store.ServiceID(r.PathValue("id")))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, sv)
}

func (s *Server) patchService(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Image         *string `json:"image"`
		RepoURL       *string `json:"repo_url"`
		GitRef        *string `json:"git_ref"`
		BuildPath     *string `json:"build_path"`
		StartCmd      *string `json:"start_cmd"`
		ContainerPort *int    `json:"container_port"`
		HealthPath    *string `json:"health_path"`
	}
	if err := decode(r, &body); err != nil {
		writeErr(w, r, http.StatusBadRequest, codeInvalid, "invalid body", nil)
		return
	}
	sv, err := s.ctrl.UpdateServiceSpec(r.Context(), store.ServiceID(r.PathValue("id")), reconciler.UpdateSpecInput{
		Image:         body.Image,
		RepoURL:       body.RepoURL,
		GitRef:        body.GitRef,
		BuildPath:     body.BuildPath,
		StartCmd:      body.StartCmd,
		ContainerPort: body.ContainerPort,
		HealthPath:    body.HealthPath,
	})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, sv)
}

func (s *Server) deleteService(w http.ResponseWriter, r *http.Request) {
	if err := s.ctrl.Destroy(r.Context(), store.ServiceID(r.PathValue("id"))); err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "destroyed"})
}

func (s *Server) deploy(w http.ResponseWriter, r *http.Request) {
	rel, err := s.ctrl.Deploy(r.Context(), store.ServiceID(r.PathValue("id")))
	if err != nil {
		if errors.Is(err, reconciler.ErrValidation) || errors.Is(err, store.ErrNotFound) {
			s.fail(w, r, err)
			return
		}
		s.ctrl.Logf("deploy service %s failed: %v", r.PathValue("id"), err)
		writeErr(w, r, http.StatusBadGateway, "deploy_failed", "deploy failed", map[string]any{"release": rel})
		return
	}
	writeJSON(w, http.StatusCreated, rel)
}

func (s *Server) scale(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Replicas int `json:"replicas"`
	}
	if err := decode(r, &body); err != nil {
		writeErr(w, r, http.StatusBadRequest, codeInvalid, "invalid body", nil)
		return
	}
	if err := s.ctrl.Scale(r.Context(), store.ServiceID(r.PathValue("id")), body.Replicas); err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "scaled", "replicas": body.Replicas})
}

func (s *Server) rollback(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ReleaseID store.ReleaseID `json:"release_id"`
	}
	if err := decode(r, &body); err != nil {
		writeErr(w, r, http.StatusBadRequest, codeInvalid, "invalid body", nil)
		return
	}
	if err := s.ctrl.Rollback(r.Context(), store.ServiceID(r.PathValue("id")), body.ReleaseID); err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "rolledback", "release_id": string(body.ReleaseID)})
}

func (s *Server) listReleases(w http.ResponseWriter, r *http.Request) {
	rels, err := s.ctrl.Store().ListReleases(r.Context(), store.ServiceID(r.PathValue("id")))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writePage(w, r, "releases", pageModels(rels, func(rel *store.Release) (string, time.Time) { return string(rel.ID), rel.CreatedAt }), true)
}

func (s *Server) listEvents(w http.ResponseWriter, r *http.Request) {
	cursor, err := pageCursor(r)
	if err != nil {
		writeErr(w, r, http.StatusBadRequest, codeInvalid, "invalid cursor", nil)
		return
	}
	limit := pageLimit(r)
	evs, err := s.ctrl.Store().ListEventsPage(r.Context(), store.ServiceID(r.PathValue("id")), cursor.LastCreatedAt, store.EventID(cursor.LastID), limit+1)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	page, next := pageWindow(pageModels(evs, func(e *store.DeployEvent) (string, time.Time) { return string(e.ID), e.CreatedAt }), limit)
	writePageResult(w, r, "events", page, limit, next)
}

func (s *Server) listDomains(w http.ResponseWriter, r *http.Request) {
	ds, err := s.ctrl.Store().ListDomains(r.Context(), store.ServiceID(r.PathValue("id")))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writePage(w, r, "domains", pageModels(ds, func(d *store.Domain) (string, time.Time) { return string(d.ID), d.CreatedAt }), false)
}

func (s *Server) metrics(w http.ResponseWriter, r *http.Request) {
	st, err := s.ctrl.Backend().Metrics(r.Context(), store.ServiceID(r.PathValue("id")))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) listEnv(w http.ResponseWriter, r *http.Request) {
	vars, err := s.ctrl.Store().ListEnvVars(r.Context(), store.ServiceID(r.PathValue("id")))
	if err != nil {
		s.fail(w, r, err)
		return
	}

	type envOut struct {
		Key       string    `json:"key"`
		Secret    bool      `json:"secret"`
		Masked    string    `json:"value"`
		UpdatedAt time.Time `json:"updated_at"`
	}
	out := make([]envOut, 0, len(vars))
	for _, v := range vars {
		out = append(out, envOut{Key: v.Key, Secret: v.Secret, Masked: "••••••", UpdatedAt: v.UpdatedAt})
	}
	writeJSON(w, http.StatusOK, map[string]any{"env": out})
}

func (s *Server) setEnv(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Key     string `json:"key"`
		Value   string `json:"value"`
		Secret  bool   `json:"secret"`
		Restart bool   `json:"restart"`
	}
	if err := decode(r, &body); err != nil || body.Key == "" {
		writeErr(w, r, http.StatusBadRequest, codeInvalid, "key and value required", nil)
		return
	}
	if err := s.ctrl.SetEnv(r.Context(), store.ServiceID(r.PathValue("id")), body.Key, body.Value, body.Secret); err != nil {
		s.fail(w, r, err)
		return
	}
	resp := map[string]any{"status": "set", "key": body.Key}
	if body.Restart {
		if err := s.ctrl.RestartForConfig(r.Context(), store.ServiceID(r.PathValue("id"))); err != nil {
			s.ctrl.Logf("restart service %s after env set failed: %v", r.PathValue("id"), err)
			resp["restart_error"] = "restart failed"
		} else {
			resp["restarted"] = true
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) importEnv(w http.ResponseWriter, r *http.Request) {
	var body struct {
		DotEnv  string `json:"dotenv"`
		Secret  bool   `json:"secret"`
		Restart bool   `json:"restart"`
	}
	if err := decode(r, &body); err != nil {
		writeErr(w, r, http.StatusBadRequest, codeInvalid, "invalid body", nil)
		return
	}
	count := 0
	for _, line := range strings.Split(body.DotEnv, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimPrefix(line, "export ")
		kv := strings.SplitN(line, "=", 2)
		if len(kv) != 2 {
			continue
		}
		key := strings.TrimSpace(kv[0])
		val := strings.TrimSpace(kv[1])
		val = strings.Trim(val, `"'`)
		if key == "" {
			continue
		}
		if err := s.ctrl.SetEnv(r.Context(), store.ServiceID(r.PathValue("id")), key, val, body.Secret); err != nil {
			s.fail(w, r, err)
			return
		}
		count++
	}
	resp := map[string]any{"status": "imported", "count": count}
	if body.Restart && count > 0 {
		if err := s.ctrl.RestartForConfig(r.Context(), store.ServiceID(r.PathValue("id"))); err != nil {
			s.ctrl.Logf("restart service %s after env import failed: %v", r.PathValue("id"), err)
			resp["restart_error"] = "restart failed"
		} else {
			resp["restarted"] = true
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) deleteEnv(w http.ResponseWriter, r *http.Request) {
	restart := r.URL.Query().Get("restart") == "true"
	if err := s.ctrl.DeleteEnv(r.Context(), store.ServiceID(r.PathValue("id")), r.PathValue("key"), restart); err != nil {
		s.fail(w, r, err)
		return
	}
	resp := map[string]any{"status": "deleted"}
	if restart {
		resp["restarted"] = true
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) attach(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ProviderID store.ServiceID `json:"provider_id"`
		EnvKey     string          `json:"env_key"`
	}
	if err := decode(r, &body); err != nil || body.ProviderID == "" {
		writeErr(w, r, http.StatusBadRequest, codeInvalid, "provider_id required", nil)
		return
	}
	if body.EnvKey == "" {
		body.EnvKey = "DATABASE_URL"
	}
	if err := s.ctrl.Attach(r.Context(), store.ServiceID(r.PathValue("id")), body.ProviderID, body.EnvKey); err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]string{"status": "attached", "env_key": body.EnvKey})
}

func (s *Server) listAttachments(w http.ResponseWriter, r *http.Request) {
	atts, err := s.ctrl.ListAttachments(r.Context(), store.ServiceID(r.PathValue("id")))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writePage(w, r, "attachments", pageModels(atts, func(a *store.Attachment) (string, time.Time) { return string(a.ID), a.CreatedAt }), false)
}

func (s *Server) detach(w http.ResponseWriter, r *http.Request) {
	if err := s.ctrl.Detach(r.Context(), store.ServiceID(r.PathValue("id")), store.AttachmentID(r.PathValue("attachment_id"))); err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "detached"})
}
