package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/flotilla-paas/flotilla-core/internal/reconciler"
	"github.com/flotilla-paas/flotilla-core/internal/store"
)

type Server struct {
	ctrl *reconciler.Controller
	mux  *http.ServeMux
}

func New(ctrl *reconciler.Controller) *Server {
	s := &Server{ctrl: ctrl, mux: http.NewServeMux()}
	s.routes()
	return s
}

func (s *Server) Handler() http.Handler { return logMiddleware(s.mux) }

func (s *Server) routes() {
	m := s.mux
	m.HandleFunc("GET /api/v0/health", s.health)
	m.HandleFunc("GET /api/v0/version", s.version)

	m.HandleFunc("POST /api/v0/projects", s.createProject)
	m.HandleFunc("GET /api/v0/projects", s.listProjects)
	m.HandleFunc("GET /api/v0/projects/{id}", s.getProject)
	m.HandleFunc("GET /api/v0/projects/{id}/services", s.listServices)
	m.HandleFunc("POST /api/v0/projects/{id}/services", s.createService)

	m.HandleFunc("GET /api/v0/services/{id}", s.getService)
	m.HandleFunc("PATCH /api/v0/services/{id}", s.patchService)
	m.HandleFunc("DELETE /api/v0/services/{id}", s.deleteService)
	m.HandleFunc("POST /api/v0/services/{id}/deploy", s.deploy)
	m.HandleFunc("POST /api/v0/services/{id}/scale", s.scale)
	m.HandleFunc("POST /api/v0/services/{id}/rollback", s.rollback)
	m.HandleFunc("GET /api/v0/services/{id}/releases", s.listReleases)
	m.HandleFunc("GET /api/v0/services/{id}/events", s.listEvents)
	m.HandleFunc("GET /api/v0/services/{id}/domains", s.listDomains)
	m.HandleFunc("GET /api/v0/services/{id}/metrics", s.metrics)
	m.HandleFunc("GET /api/v0/services/{id}/logs", s.logs)
	m.HandleFunc("GET /api/v0/services/{id}/metrics/stream", s.metricsStream)

	m.HandleFunc("GET /api/v0/services/{id}/env", s.listEnv)
	m.HandleFunc("PUT /api/v0/services/{id}/env", s.setEnv)
	m.HandleFunc("POST /api/v0/services/{id}/env/import", s.importEnv)
	m.HandleFunc("DELETE /api/v0/services/{id}/env/{key}", s.deleteEnv)

	m.HandleFunc("POST /api/v0/services/{id}/attach", s.attach)
	m.HandleFunc("GET /api/v0/services/{id}/attachments", s.listAttachments)
	m.HandleFunc("DELETE /api/v0/services/{id}/attach/{attachment_id}", s.detach)

	m.HandleFunc("GET /api/v0/releases/{id}/buildlog", s.buildLog)
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		return
	}
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}

func errStatus(err error) int {
	if errors.Is(err, reconciler.ErrValidation) {
		return 400
	}
	if errors.Is(err, store.ErrNotFound) {
		return 404
	}
	return 500
}

func decode(r *http.Request, v any) (err error) {
	defer func() {
		if closeErr := r.Body.Close(); closeErr != nil && err == nil {
			err = closeErr
		}
	}()
	return json.NewDecoder(r.Body).Decode(v)
}

func logMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r)
	})
}

func (s *Server) health(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, map[string]any{"status": "ok", "time": time.Now().UTC()})
}

func (s *Server) version(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, map[string]string{"name": "flotilla", "api": "v0"})
}

func (s *Server) createProject(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name string `json:"name"`
	}
	if err := decode(r, &body); err != nil {
		writeErr(w, 400, "invalid body")
		return
	}
	p, err := s.ctrl.CreateProject(r.Context(), body.Name)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	writeJSON(w, 201, p)
}

func (s *Server) listProjects(w http.ResponseWriter, r *http.Request) {
	ps, err := s.ctrl.Store().ListProjects(r.Context())
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"projects": ps})
}

func (s *Server) getProject(w http.ResponseWriter, r *http.Request) {
	p, err := s.ctrl.Store().GetProject(r.Context(), store.ProjectID(r.PathValue("id")))
	if err != nil {
		writeErr(w, 404, "project not found")
		return
	}
	writeJSON(w, 200, p)
}

func (s *Server) listServices(w http.ResponseWriter, r *http.Request) {
	svcs, err := s.ctrl.Store().ListServices(r.Context(), store.ProjectID(r.PathValue("id")))
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"services": svcs})
}

func (s *Server) createService(w http.ResponseWriter, r *http.Request) {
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
		writeErr(w, 400, "invalid body")
		return
	}
	in := reconciler.CreateServiceInput{
		ProjectID:     store.ProjectID(r.PathValue("id")),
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
		writeErr(w, errStatus(err), err.Error())
		return
	}
	writeJSON(w, 201, sv)
}

func (s *Server) getService(w http.ResponseWriter, r *http.Request) {
	sv, err := s.ctrl.Store().GetService(r.Context(), store.ServiceID(r.PathValue("id")))
	if err != nil {
		writeErr(w, 404, "service not found")
		return
	}
	writeJSON(w, 200, sv)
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
		writeErr(w, 400, "invalid body")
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
		writeErr(w, errStatus(err), err.Error())
		return
	}
	writeJSON(w, 200, sv)
}

func (s *Server) deleteService(w http.ResponseWriter, r *http.Request) {
	if err := s.ctrl.Destroy(r.Context(), store.ServiceID(r.PathValue("id"))); err != nil {
		writeErr(w, errStatus(err), err.Error())
		return
	}
	writeJSON(w, 200, map[string]string{"status": "destroyed"})
}

func (s *Server) deploy(w http.ResponseWriter, r *http.Request) {
	rel, err := s.ctrl.Deploy(r.Context(), store.ServiceID(r.PathValue("id")))
	if err != nil {
		if errors.Is(err, reconciler.ErrValidation) || errors.Is(err, store.ErrNotFound) {
			writeErr(w, errStatus(err), err.Error())
			return
		}
		writeJSON(w, 502, map[string]any{"error": err.Error(), "release": rel})
		return
	}
	writeJSON(w, 201, rel)
}

func (s *Server) scale(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Replicas int `json:"replicas"`
	}
	if err := decode(r, &body); err != nil {
		writeErr(w, 400, "invalid body")
		return
	}
	if err := s.ctrl.Scale(r.Context(), store.ServiceID(r.PathValue("id")), body.Replicas); err != nil {
		writeErr(w, errStatus(err), err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"status": "scaled", "replicas": body.Replicas})
}

func (s *Server) rollback(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ReleaseID store.ReleaseID `json:"release_id"`
	}
	if err := decode(r, &body); err != nil {
		writeErr(w, 400, "invalid body")
		return
	}
	if err := s.ctrl.Rollback(r.Context(), store.ServiceID(r.PathValue("id")), body.ReleaseID); err != nil {
		writeErr(w, errStatus(err), err.Error())
		return
	}
	writeJSON(w, 200, map[string]string{"status": "rolledback", "release_id": string(body.ReleaseID)})
}

func (s *Server) listReleases(w http.ResponseWriter, r *http.Request) {
	rels, err := s.ctrl.Store().ListReleases(r.Context(), store.ServiceID(r.PathValue("id")))
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"releases": rels})
}

func (s *Server) listEvents(w http.ResponseWriter, r *http.Request) {
	limit, err := strconv.Atoi(r.URL.Query().Get("limit"))
	if err != nil {
		limit = 0
	}
	evs, err := s.ctrl.Store().ListEvents(r.Context(), store.ServiceID(r.PathValue("id")), limit)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"events": evs})
}

func (s *Server) listDomains(w http.ResponseWriter, r *http.Request) {
	ds, err := s.ctrl.Store().ListDomains(r.Context(), store.ServiceID(r.PathValue("id")))
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"domains": ds})
}

func (s *Server) metrics(w http.ResponseWriter, r *http.Request) {
	st, err := s.ctrl.Backend().Metrics(r.Context(), store.ServiceID(r.PathValue("id")))
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, st)
}

func (s *Server) listEnv(w http.ResponseWriter, r *http.Request) {
	vars, err := s.ctrl.Store().ListEnvVars(r.Context(), store.ServiceID(r.PathValue("id")))
	if err != nil {
		writeErr(w, 500, err.Error())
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
	writeJSON(w, 200, map[string]any{"env": out})
}

func (s *Server) setEnv(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Key     string `json:"key"`
		Value   string `json:"value"`
		Secret  bool   `json:"secret"`
		Restart bool   `json:"restart"`
	}
	if err := decode(r, &body); err != nil || body.Key == "" {
		writeErr(w, 400, "key and value required")
		return
	}
	if err := s.ctrl.SetEnv(r.Context(), store.ServiceID(r.PathValue("id")), body.Key, body.Value, body.Secret); err != nil {
		writeErr(w, errStatus(err), err.Error())
		return
	}
	resp := map[string]any{"status": "set", "key": body.Key}
	if body.Restart {
		if err := s.ctrl.RestartForConfig(r.Context(), store.ServiceID(r.PathValue("id"))); err != nil {
			resp["restart_error"] = err.Error()
		} else {
			resp["restarted"] = true
		}
	}
	writeJSON(w, 200, resp)
}

func (s *Server) importEnv(w http.ResponseWriter, r *http.Request) {
	var body struct {
		DotEnv  string `json:"dotenv"`
		Secret  bool   `json:"secret"`
		Restart bool   `json:"restart"`
	}
	if err := decode(r, &body); err != nil {
		writeErr(w, 400, "invalid body")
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
			writeErr(w, errStatus(err), err.Error())
			return
		}
		count++
	}
	resp := map[string]any{"status": "imported", "count": count}
	if body.Restart && count > 0 {
		if err := s.ctrl.RestartForConfig(r.Context(), store.ServiceID(r.PathValue("id"))); err != nil {
			resp["restart_error"] = err.Error()
		} else {
			resp["restarted"] = true
		}
	}
	writeJSON(w, 200, resp)
}

func (s *Server) deleteEnv(w http.ResponseWriter, r *http.Request) {
	restart := r.URL.Query().Get("restart") == "true"
	if err := s.ctrl.DeleteEnv(r.Context(), store.ServiceID(r.PathValue("id")), r.PathValue("key"), restart); err != nil {
		writeErr(w, errStatus(err), err.Error())
		return
	}
	resp := map[string]any{"status": "deleted"}
	if restart {
		resp["restarted"] = true
	}
	writeJSON(w, 200, resp)
}

func (s *Server) attach(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ProviderID store.ServiceID `json:"provider_id"`
		EnvKey     string          `json:"env_key"`
	}
	if err := decode(r, &body); err != nil || body.ProviderID == "" {
		writeErr(w, 400, "provider_id required")
		return
	}
	if body.EnvKey == "" {
		body.EnvKey = "DATABASE_URL"
	}
	if err := s.ctrl.Attach(r.Context(), store.ServiceID(r.PathValue("id")), body.ProviderID, body.EnvKey); err != nil {
		writeErr(w, errStatus(err), err.Error())
		return
	}
	writeJSON(w, 201, map[string]string{"status": "attached", "env_key": body.EnvKey})
}

func (s *Server) listAttachments(w http.ResponseWriter, r *http.Request) {
	atts, err := s.ctrl.ListAttachments(r.Context(), store.ServiceID(r.PathValue("id")))
	if err != nil {
		writeErr(w, errStatus(err), err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"attachments": atts})
}

func (s *Server) detach(w http.ResponseWriter, r *http.Request) {
	if err := s.ctrl.Detach(r.Context(), store.ServiceID(r.PathValue("id")), store.AttachmentID(r.PathValue("attachment_id"))); err != nil {
		writeErr(w, errStatus(err), err.Error())
		return
	}
	writeJSON(w, 200, map[string]string{"status": "detached"})
}
