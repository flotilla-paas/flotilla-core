// Package api exposes the versioned REST + SSE control-plane HTTP surface.
package api

import (
        "encoding/json"
        "fmt"
        "net/http"
        "strconv"
        "strings"
        "time"

        "github.com/flotilla/flotilla/internal/reconciler"
        "github.com/flotilla/flotilla/internal/store"
)

// Server wraps the controller with an HTTP mux.
type Server struct {
        ctrl *reconciler.Controller
        mux  *http.ServeMux
}

// New builds the API server and routes.
func New(ctrl *reconciler.Controller) *Server {
        s := &Server{ctrl: ctrl, mux: http.NewServeMux()}
        s.routes()
        return s
}

// Handler returns the root handler.
func (s *Server) Handler() http.Handler { return logMiddleware(s.mux) }

func (s *Server) routes() {
        m := s.mux
        m.HandleFunc("GET /api/v0/health", s.health)
        m.HandleFunc("GET /api/v0/version", s.version)

        // Projects
        m.HandleFunc("POST /api/v0/projects", s.createProject)
        m.HandleFunc("GET /api/v0/projects", s.listProjects)
        m.HandleFunc("GET /api/v0/projects/{id}", s.getProject)
        m.HandleFunc("GET /api/v0/projects/{id}/services", s.listServices)
        m.HandleFunc("POST /api/v0/projects/{id}/services", s.createService)

        // Services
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
        m.HandleFunc("GET /api/v0/services/{id}/logs", s.logs)             // SSE
        m.HandleFunc("GET /api/v0/services/{id}/metrics/stream", s.metricsStream) // SSE

        // Env vars
        m.HandleFunc("GET /api/v0/services/{id}/env", s.listEnv)
        m.HandleFunc("PUT /api/v0/services/{id}/env", s.setEnv)
        m.HandleFunc("POST /api/v0/services/{id}/env/import", s.importEnv)
        m.HandleFunc("DELETE /api/v0/services/{id}/env/{key}", s.deleteEnv)

        // Attachments
        m.HandleFunc("POST /api/v0/services/{id}/attach", s.attach)

        // Releases (build log stream)
        m.HandleFunc("GET /api/v0/releases/{id}/buildlog", s.buildLog) // SSE
}

// ---- helpers ----

func writeJSON(w http.ResponseWriter, code int, v any) {
        w.Header().Set("Content-Type", "application/json")
        w.WriteHeader(code)
        _ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, msg string) {
        writeJSON(w, code, map[string]string{"error": msg})
}

func decode(r *http.Request, v any) error {
        defer r.Body.Close()
        return json.NewDecoder(r.Body).Decode(v)
}

func logMiddleware(next http.Handler) http.Handler {
        return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
                next.ServeHTTP(w, r)
        })
}

// ---- meta ----

func (s *Server) health(w http.ResponseWriter, r *http.Request) {
        writeJSON(w, 200, map[string]any{"status": "ok", "time": time.Now().UTC()})
}

func (s *Server) version(w http.ResponseWriter, r *http.Request) {
        writeJSON(w, 200, map[string]string{"name": "flotilla", "api": "v0"})
}

// ---- projects ----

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
        p, err := s.ctrl.Store().GetProject(r.Context(), r.PathValue("id"))
        if err != nil {
                writeErr(w, 404, "project not found")
                return
        }
        writeJSON(w, 200, p)
}

func (s *Server) listServices(w http.ResponseWriter, r *http.Request) {
        svcs, err := s.ctrl.Store().ListServices(r.Context(), r.PathValue("id"))
        if err != nil {
                writeErr(w, 500, err.Error())
                return
        }
        writeJSON(w, 200, map[string]any{"services": svcs})
}

// ---- services ----

func (s *Server) createService(w http.ResponseWriter, r *http.Request) {
        var body struct {
                Name          string `json:"name"`
                Type          string `json:"type"`
                Source        string `json:"source"`
                Image         string `json:"image"`
                RepoURL       string `json:"repo_url"`
                GitRef        string `json:"git_ref"`
                BuildPath     string `json:"build_path"`
                StartCmd      string `json:"start_cmd"`
                ContainerPort int    `json:"container_port"`
                HealthPath    string `json:"health_path"`
                Replicas      int    `json:"replicas"`
                Engine        string `json:"engine"`
        }
        if err := decode(r, &body); err != nil {
                writeErr(w, 400, "invalid body")
                return
        }
        in := reconciler.CreateServiceInput{
                ProjectID:     r.PathValue("id"),
                Name:          body.Name,
                Type:          store.ServiceType(body.Type),
                Source:        store.SourceType(body.Source),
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
                writeErr(w, 400, err.Error())
                return
        }
        writeJSON(w, 201, sv)
}

func (s *Server) getService(w http.ResponseWriter, r *http.Request) {
        sv, err := s.ctrl.Store().GetService(r.Context(), r.PathValue("id"))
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
        sv, err := s.ctrl.UpdateServiceSpec(r.Context(), r.PathValue("id"), reconciler.UpdateSpecInput{
                Image:         body.Image,
                RepoURL:       body.RepoURL,
                GitRef:        body.GitRef,
                BuildPath:     body.BuildPath,
                StartCmd:      body.StartCmd,
                ContainerPort: body.ContainerPort,
                HealthPath:    body.HealthPath,
        })
        if err != nil {
                writeErr(w, 400, err.Error())
                return
        }
        writeJSON(w, 200, sv)
}

func (s *Server) deleteService(w http.ResponseWriter, r *http.Request) {
        if err := s.ctrl.Destroy(r.Context(), r.PathValue("id")); err != nil {
                writeErr(w, 500, err.Error())
                return
        }
        writeJSON(w, 200, map[string]string{"status": "destroyed"})
}

func (s *Server) deploy(w http.ResponseWriter, r *http.Request) {
        rel, err := s.ctrl.Deploy(r.Context(), r.PathValue("id"))
        if err != nil {
                // Surface the failed release so callers get the release id + message.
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
        if err := s.ctrl.Scale(r.Context(), r.PathValue("id"), body.Replicas); err != nil {
                writeErr(w, 500, err.Error())
                return
        }
        writeJSON(w, 200, map[string]any{"status": "scaled", "replicas": body.Replicas})
}

func (s *Server) rollback(w http.ResponseWriter, r *http.Request) {
        var body struct {
                ReleaseID string `json:"release_id"`
        }
        if err := decode(r, &body); err != nil {
                writeErr(w, 400, "invalid body")
                return
        }
        if err := s.ctrl.Rollback(r.Context(), r.PathValue("id"), body.ReleaseID); err != nil {
                writeErr(w, 500, err.Error())
                return
        }
        writeJSON(w, 200, map[string]string{"status": "rolledback", "release_id": body.ReleaseID})
}

func (s *Server) listReleases(w http.ResponseWriter, r *http.Request) {
        rels, err := s.ctrl.Store().ListReleases(r.Context(), r.PathValue("id"))
        if err != nil {
                writeErr(w, 500, err.Error())
                return
        }
        writeJSON(w, 200, map[string]any{"releases": rels})
}

func (s *Server) listEvents(w http.ResponseWriter, r *http.Request) {
        limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
        evs, err := s.ctrl.Store().ListEvents(r.Context(), r.PathValue("id"), limit)
        if err != nil {
                writeErr(w, 500, err.Error())
                return
        }
        writeJSON(w, 200, map[string]any{"events": evs})
}

func (s *Server) listDomains(w http.ResponseWriter, r *http.Request) {
        ds, err := s.ctrl.Store().ListDomains(r.Context(), r.PathValue("id"))
        if err != nil {
                writeErr(w, 500, err.Error())
                return
        }
        writeJSON(w, 200, map[string]any{"domains": ds})
}

func (s *Server) metrics(w http.ResponseWriter, r *http.Request) {
        st, err := s.ctrl.Backend().Metrics(r.Context(), r.PathValue("id"))
        if err != nil {
                writeErr(w, 500, err.Error())
                return
        }
        writeJSON(w, 200, st)
}

// ---- env ----

func (s *Server) listEnv(w http.ResponseWriter, r *http.Request) {
        vars, err := s.ctrl.Store().ListEnvVars(r.Context(), r.PathValue("id"))
        if err != nil {
                writeErr(w, 500, err.Error())
                return
        }
        // NEVER return secret values in list responses. Secrets are masked; plain
        // (non-secret) values are not stored in the clear either, so we mask all.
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
        if err := s.ctrl.SetEnv(r.Context(), r.PathValue("id"), body.Key, body.Value, body.Secret); err != nil {
                writeErr(w, 500, err.Error())
                return
        }
        resp := map[string]any{"status": "set", "key": body.Key}
        if body.Restart {
                if err := s.ctrl.RestartForConfig(r.Context(), r.PathValue("id")); err != nil {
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
                if err := s.ctrl.SetEnv(r.Context(), r.PathValue("id"), key, val, body.Secret); err != nil {
                        writeErr(w, 500, err.Error())
                        return
                }
                count++
        }
        resp := map[string]any{"status": "imported", "count": count}
        if body.Restart && count > 0 {
                if err := s.ctrl.RestartForConfig(r.Context(), r.PathValue("id")); err != nil {
                        resp["restart_error"] = err.Error()
                } else {
                        resp["restarted"] = true
                }
        }
        writeJSON(w, 200, resp)
}

func (s *Server) deleteEnv(w http.ResponseWriter, r *http.Request) {
        if err := s.ctrl.Store().DeleteEnvVar(r.Context(), r.PathValue("id"), r.PathValue("key")); err != nil {
                writeErr(w, 500, err.Error())
                return
        }
        writeJSON(w, 200, map[string]string{"status": "deleted"})
}

func (s *Server) attach(w http.ResponseWriter, r *http.Request) {
        var body struct {
                ProviderID string `json:"provider_id"`
                EnvKey     string `json:"env_key"`
        }
        if err := decode(r, &body); err != nil || body.ProviderID == "" {
                writeErr(w, 400, "provider_id required")
                return
        }
        if body.EnvKey == "" {
                body.EnvKey = "DATABASE_URL"
        }
        if err := s.ctrl.Attach(r.Context(), r.PathValue("id"), body.ProviderID, body.EnvKey); err != nil {
                writeErr(w, 500, err.Error())
                return
        }
        writeJSON(w, 201, map[string]string{"status": "attached", "env_key": body.EnvKey})
}

func (s *Server) fmtErr(err error) string { return fmt.Sprintf("%v", err) }
