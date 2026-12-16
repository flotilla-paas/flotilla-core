// Package reconciler contains the control loop and the controller that
// orchestrates the store, build service, execution backend and router.
package reconciler

import (
        "context"
        "crypto/rand"
        "encoding/hex"
        "encoding/json"
        "fmt"
        "sort"
        "strings"
        "sync"
        "time"

        "github.com/flotilla/flotilla/internal/backend"
        "github.com/flotilla/flotilla/internal/build"
        "github.com/flotilla/flotilla/internal/crypto"
        "github.com/flotilla/flotilla/internal/router"
        "github.com/flotilla/flotilla/internal/store"
)

// Controller is the application service: it mutates intent and drives the backend.
type Controller struct {
        st      store.Store
        be      backend.Backend
        bld     *build.Builder
        sealer  *crypto.Sealer
        ng      *router.NginxManager
        ingress *router.Ingress
        logf    func(string, ...any)

        buildLogs *LogBus // per-release build log fan-out
}

// NewController wires the controller.
func NewController(st store.Store, be backend.Backend, bld *build.Builder, sealer *crypto.Sealer, ng *router.NginxManager, ingress *router.Ingress, logf func(string, ...any)) *Controller {
        c := &Controller{st: st, be: be, bld: bld, sealer: sealer, ng: ng, ingress: ingress, logf: logf, buildLogs: NewLogBus()}
        return c
}

// NewID returns a short random id with the given prefix.
func NewID(prefix string) string {
        b := make([]byte, 8)
        _, _ = rand.Read(b)
        return prefix + "_" + hex.EncodeToString(b)
}

// Slugify converts a name into a dns-safe slug.
func Slugify(name string) string {
        var b strings.Builder
        prevDash := false
        for _, r := range strings.ToLower(strings.TrimSpace(name)) {
                switch {
                case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'):
                        b.WriteRune(r)
                        prevDash = false
                default:
                        if !prevDash {
                                b.WriteByte('-')
                                prevDash = true
                        }
                }
        }
        return strings.Trim(b.String(), "-")
}

// ---- Projects ----

func (c *Controller) CreateProject(ctx context.Context, name string) (*store.Project, error) {
        slug := Slugify(name)
        if slug == "" {
                return nil, fmt.Errorf("invalid project name")
        }
        p := &store.Project{
                ID:        NewID("prj"),
                Name:      name,
                Slug:      slug,
                Network:   "flotilla-" + slug,
                CreatedAt: time.Now().UTC(),
        }
        if err := c.st.CreateProject(ctx, p); err != nil {
                return nil, err
        }
        return p, nil
}

// ---- Services ----

// CreateServiceInput captures a new service request.
type CreateServiceInput struct {
        ProjectID     string
        Name          string
        Type          store.ServiceType
        Source        store.SourceType
        Image         string
        RepoURL       string
        GitRef        string
        BuildPath     string
        StartCmd      string
        ContainerPort int
        HealthPath    string
        Replicas      int
        Engine        string
}

func (c *Controller) CreateService(ctx context.Context, in CreateServiceInput) (*store.Service, error) {
        if _, err := c.st.GetProject(ctx, in.ProjectID); err != nil {
                return nil, fmt.Errorf("project: %w", err)
        }
        slug := Slugify(in.Name)
        if slug == "" {
                return nil, fmt.Errorf("invalid service name")
        }
        if in.Type == "" {
                in.Type = store.TypeWeb
        }
        if in.ContainerPort == 0 {
                in.ContainerPort = 80
        }
        if in.HealthPath == "" {
                in.HealthPath = "/"
        }
        if in.Replicas <= 0 {
                in.Replicas = 1
        }
        now := time.Now().UTC()
        sv := &store.Service{
                ID:            NewID("svc"),
                ProjectID:     in.ProjectID,
                Name:          in.Name,
                Slug:          slug,
                Type:          in.Type,
                Source:        in.Source,
                Image:         in.Image,
                RepoURL:       in.RepoURL,
                GitRef:        in.GitRef,
                BuildPath:     in.BuildPath,
                StartCmd:      in.StartCmd,
                ContainerPort: in.ContainerPort,
                HealthPath:    in.HealthPath,
                Replicas:      in.Replicas,
                Engine:        in.Engine,
                CreatedAt:     now,
                UpdatedAt:     now,
        }
        if err := c.st.CreateService(ctx, sv); err != nil {
                return nil, err
        }
        return sv, nil
}

// subdomainFor builds a stable, unique subdomain label for a web service.
func subdomainFor(p *store.Project, s *store.Service) string {
        base := s.Slug + "-" + p.Slug
        // append a short service-id suffix for uniqueness across the fleet.
        suffix := strings.TrimPrefix(s.ID, "svc_")
        if len(suffix) > 6 {
                suffix = suffix[:6]
        }
        label := base + "-" + suffix
        if len(label) > 50 {
                label = label[:50]
        }
        return strings.Trim(label, "-")
}

// UpdateSpecInput carries mutable service-spec fields. Nil pointers are unchanged.
type UpdateSpecInput struct {
        Image         *string
        RepoURL       *string
        GitRef        *string
        BuildPath     *string
        StartCmd      *string
        ContainerPort *int
        HealthPath    *string
}

// UpdateServiceSpec mutates a service's source/spec. A subsequent Deploy picks
// up the new spec as a new immutable release.
func (c *Controller) UpdateServiceSpec(ctx context.Context, serviceID string, in UpdateSpecInput) (*store.Service, error) {
        sv, err := c.st.GetService(ctx, serviceID)
        if err != nil {
                return nil, err
        }
        if in.Image != nil {
                sv.Image = *in.Image
        }
        if in.RepoURL != nil {
                sv.RepoURL = *in.RepoURL
        }
        if in.GitRef != nil {
                sv.GitRef = *in.GitRef
        }
        if in.BuildPath != nil {
                sv.BuildPath = *in.BuildPath
        }
        if in.StartCmd != nil {
                sv.StartCmd = *in.StartCmd
        }
        if in.ContainerPort != nil {
                sv.ContainerPort = *in.ContainerPort
        }
        if in.HealthPath != nil {
                sv.HealthPath = *in.HealthPath
        }
        if err := c.st.UpdateService(ctx, sv); err != nil {
                return nil, err
        }
        return sv, nil
}

// EnsureDomain allocates a managed subdomain for a web service if it has none.
func (c *Controller) EnsureDomain(ctx context.Context, s *store.Service) (*store.Domain, error) {
        domains, err := c.st.ListDomains(ctx, s.ID)
        if err != nil {
                return nil, err
        }
        for _, d := range domains {
                if d.Managed {
                        return d, nil
                }
        }
        p, err := c.st.GetProject(ctx, s.ProjectID)
        if err != nil {
                return nil, err
        }
        sub := subdomainFor(p, s)
        var host string
        if c.ingress != nil {
                host, err = c.ingress.AllocateHostname(ctx, sub)
                if err != nil {
                        return nil, fmt.Errorf("allocate hostname: %w", err)
                }
        } else {
                host = sub + ".abacusai.cloud"
        }
        d := &store.Domain{
                ID:        NewID("dom"),
                ServiceID: s.ID,
                Hostname:  host,
                Managed:   true,
                CreatedAt: time.Now().UTC(),
        }
        if err := c.st.CreateDomain(ctx, d); err != nil {
                return nil, err
        }
        return d, nil
}

func (c *Controller) hostnames(ctx context.Context, serviceID string) ([]string, error) {
        domains, err := c.st.ListDomains(ctx, serviceID)
        if err != nil {
                return nil, err
        }
        var hs []string
        for _, d := range domains {
                hs = append(hs, d.Hostname)
        }
        return hs, nil
}

// ---- Env vars ----

func (c *Controller) SetEnv(ctx context.Context, serviceID, key, value string, secret bool) error {
        sealed, err := c.sealer.Seal(value)
        if err != nil {
                return err
        }
        return c.st.UpsertEnvVar(ctx, &store.EnvVar{
                ID:        NewID("env"),
                ServiceID: serviceID,
                Key:       key,
                Sealed:    sealed,
                Secret:    secret,
                UpdatedAt: time.Now().UTC(),
        })
}

// envMap returns decrypted env for injection (never logged).
func (c *Controller) envMap(ctx context.Context, serviceID string) (map[string]string, error) {
        vars, err := c.st.ListEnvVars(ctx, serviceID)
        if err != nil {
                return nil, err
        }
        m := make(map[string]string, len(vars))
        for _, v := range vars {
                pt, err := c.sealer.Open(v.Sealed)
                if err != nil {
                        return nil, fmt.Errorf("decrypt env %s: %w", v.Key, err)
                }
                m[v.Key] = pt
        }
        return m, nil
}

// ---- Deploy ----

// Deploy creates a new immutable release and reconciles it (building if git).
func (c *Controller) Deploy(ctx context.Context, serviceID string) (*store.Release, error) {
        sv, err := c.st.GetService(ctx, serviceID)
        if err != nil {
                return nil, err
        }
        rel := &store.Release{
                ID:        NewID("rel"),
                ServiceID: serviceID,
                Source:    sv.Source,
                Status:    store.ReleasePending,
                CreatedAt: time.Now().UTC(),
        }
        // Resolve the image.
        switch sv.Source {
        case store.SourceImage:
                rel.Image = sv.Image
                rel.Status = store.ReleaseBuilt
        case store.SourceGit:
                rel.Image = fmt.Sprintf("flotilla/%s:%s", sv.Slug, rel.ID)
                rel.Status = store.ReleaseBuilding
        default:
                return nil, fmt.Errorf("unknown source %q", sv.Source)
        }
        if err := c.st.CreateRelease(ctx, rel); err != nil {
                return nil, err
        }
        c.event(ctx, serviceID, rel.ID, "deploy", "started", "release created")

        if sv.Source == store.SourceGit {
                logw := c.buildLogs.Writer(rel.ID)
                res, berr := c.bld.Build(ctx, build.Request{
                        RepoURL:   sv.RepoURL,
                        GitRef:    sv.GitRef,
                        BuildPath: sv.BuildPath,
                        Image:     rel.Image,
                        StartCmd:  sv.StartCmd,
                }, logw)
                if berr != nil {
                        rel.Status = store.ReleaseFailed
                        rel.Message = berr.Error()
                        _ = c.st.UpdateRelease(ctx, rel)
                        c.event(ctx, serviceID, rel.ID, "deploy", "failed", "build failed: "+berr.Error())
                        c.buildLogs.Close(rel.ID)
                        return rel, berr
                }
                rel.GitCommit = res.GitCommit
                rel.Status = store.ReleaseBuilt
                _ = c.st.UpdateRelease(ctx, rel)
                c.buildLogs.Close(rel.ID)
        }

        // Snapshot env (sealed) for config immutability.
        if snap, err := c.sealedEnvSnapshot(ctx, serviceID); err == nil {
                rel.EnvSnapshot = snap
                _ = c.st.UpdateRelease(ctx, rel)
        }

        // Point desired release at this one and reconcile.
        sv.DesiredReleaseID = rel.ID
        if err := c.st.UpdateService(ctx, sv); err != nil {
                return rel, err
        }
        if err := c.reconcileService(ctx, sv, rel); err != nil {
                rel.Status = store.ReleaseFailed
                rel.Message = err.Error()
                _ = c.st.UpdateRelease(ctx, rel)
                // Keep last-good serving: point desired back at the active release so the
                // self-heal loop does not keep retrying the broken release forever.
                if sv.ActiveReleaseID != "" && sv.DesiredReleaseID != sv.ActiveReleaseID {
                        sv.DesiredReleaseID = sv.ActiveReleaseID
                        _ = c.st.UpdateService(ctx, sv)
                }
                c.event(ctx, serviceID, rel.ID, "deploy", "failed", err.Error())
                return rel, err
        }
        return rel, nil
}

func (c *Controller) sealedEnvSnapshot(ctx context.Context, serviceID string) (string, error) {
        m, err := c.envMap(ctx, serviceID)
        if err != nil {
                return "", err
        }
        raw, _ := json.Marshal(m)
        return c.sealer.Seal(string(raw))
}

func (c *Controller) envFromSnapshot(snap string) (map[string]string, error) {
        if snap == "" {
                return map[string]string{}, nil
        }
        pt, err := c.sealer.Open(snap)
        if err != nil {
                return nil, err
        }
        m := map[string]string{}
        _ = json.Unmarshal([]byte(pt), &m)
        return m, nil
}

// buildIntent assembles the backend Intent for a service+release.
func (c *Controller) buildIntent(ctx context.Context, sv *store.Service, rel *store.Release, env map[string]string) (backend.Intent, error) {
        p, err := c.st.GetProject(ctx, sv.ProjectID)
        if err != nil {
                return backend.Intent{}, err
        }
        hosts, err := c.hostnames(ctx, sv.ID)
        if err != nil {
                return backend.Intent{}, err
        }
        var cmd []string
        if sv.StartCmd != "" && sv.Source == store.SourceImage {
                cmd = []string{"sh", "-c", sv.StartCmd}
        }
        return backend.Intent{
                ServiceID:     sv.ID,
                ProjectID:     sv.ProjectID,
                ServiceSlug:   sv.Slug,
                ProjectSlug:   p.Slug,
                ReleaseID:     rel.ID,
                Image:         rel.Image,
                Replicas:      sv.Replicas,
                Env:           env,
                Network:       p.Network,
                ContainerPort: sv.ContainerPort,
                HealthPath:    sv.HealthPath,
                Command:       cmd,
                Hostnames:     hosts,
        }, nil
}

// reconcileService ensures a domain exists (for web), builds intent and reconciles.
func (c *Controller) reconcileService(ctx context.Context, sv *store.Service, rel *store.Release) error {
        if sv.Type == store.TypeWeb {
                if _, err := c.EnsureDomain(ctx, sv); err != nil {
                        return err
                }
        }
        env, err := c.envMap(ctx, sv.ID)
        if err != nil {
                return err
        }
        // Auto-populate attachment connection strings.
        if err := c.applyAttachments(ctx, sv, env); err != nil {
                return err
        }
        intent, err := c.buildIntent(ctx, sv, rel, env)
        if err != nil {
                return err
        }
        state, err := c.be.Reconcile(ctx, intent)
        if err != nil {
                return err
        }
        c.promoteRelease(ctx, sv, rel)
        c.event(ctx, sv.ID, rel.ID, "deploy", "succeeded", state.Message)
        return nil
}

// promoteRelease marks rel as the active release for sv (and the previous active
// release inactive), persisting both. Idempotent: a no-op when rel is already the
// active release and carries active status. Shared by the synchronous deploy path
// and the self-heal reconcile loop so both converge the intent store identically.
func (c *Controller) promoteRelease(ctx context.Context, sv *store.Service, rel *store.Release) {
        changed := false
        if rel.Status != store.ReleaseActive {
                rel.Status = store.ReleaseActive
                rel.Message = ""
                _ = c.st.UpdateRelease(ctx, rel)
        }
        if sv.ActiveReleaseID != "" && sv.ActiveReleaseID != rel.ID {
                if prev, err := c.st.GetRelease(ctx, sv.ActiveReleaseID); err == nil {
                        prev.Status = store.ReleaseInactive
                        _ = c.st.UpdateRelease(ctx, prev)
                }
        }
        if sv.ActiveReleaseID != rel.ID {
                sv.ActiveReleaseID = rel.ID
                changed = true
        }
        if sv.DesiredReleaseID != rel.ID {
                sv.DesiredReleaseID = rel.ID
                changed = true
        }
        if changed {
                _ = c.st.UpdateService(ctx, sv)
        }
}

// applyAttachments injects connection-string env vars for attached providers.
func (c *Controller) applyAttachments(ctx context.Context, sv *store.Service, env map[string]string) error {
        atts, err := c.st.ListAttachments(ctx, sv.ID)
        if err != nil {
                return err
        }
        for _, a := range atts {
                provider, err := c.st.GetService(ctx, a.ProviderID)
                if err != nil {
                        continue
                }
                conn, err := c.connectionString(ctx, provider)
                if err != nil {
                        continue
                }
                env[a.EnvKey] = conn
        }
        return nil
}

// connectionString derives a service-to-service connection URL. Services reach
// each other by container name over the project's bridge network. For databases
// we compose a scheme-specific URL from the provider's env (user/pass/db).
func (c *Controller) connectionString(ctx context.Context, provider *store.Service) (string, error) {
        host := provider.Slug // nginx-independent: resolvable via container alias is not guaranteed;
        // provider replicas share the project network; use the first replica's DNS name.
        // Docker assigns container names; we expose a stable alias via the service slug below.
        penv, _ := c.envMap(ctx, provider.ID)
        switch strings.ToLower(provider.Engine) {
        case "postgres", "postgresql":
                user := orDef(penv["POSTGRES_USER"], "postgres")
                pass := penv["POSTGRES_PASSWORD"]
                db := orDef(penv["POSTGRES_DB"], user)
                return fmt.Sprintf("postgres://%s:%s@%s:%d/%s?sslmode=disable", user, pass, host, provider.ContainerPort, db), nil
        case "redis":
                return fmt.Sprintf("redis://%s:%d", host, provider.ContainerPort), nil
        case "mysql":
                user := orDef(penv["MYSQL_USER"], "root")
                pass := orDef(penv["MYSQL_PASSWORD"], penv["MYSQL_ROOT_PASSWORD"])
                db := penv["MYSQL_DATABASE"]
                return fmt.Sprintf("mysql://%s:%s@%s:%d/%s", user, pass, host, provider.ContainerPort, db), nil
        default:
                return fmt.Sprintf("http://%s:%d", host, provider.ContainerPort), nil
        }
}

func orDef(v, d string) string {
        if v == "" {
                return d
        }
        return v
}

// Attach links a consumer service to a provider (e.g. a database) and
// auto-populates a connection-string env var on the next reconcile.
func (c *Controller) Attach(ctx context.Context, serviceID, providerID, envKey string) error {
        if _, err := c.st.GetService(ctx, serviceID); err != nil {
                return fmt.Errorf("service: %w", err)
        }
        if _, err := c.st.GetService(ctx, providerID); err != nil {
                return fmt.Errorf("provider: %w", err)
        }
        if err := c.st.CreateAttachment(ctx, &store.Attachment{
                ID:         NewID("att"),
                ServiceID:  serviceID,
                ProviderID: providerID,
                EnvKey:     envKey,
                CreatedAt:  time.Now().UTC(),
        }); err != nil {
                return err
        }
        // If the consumer is already deployed, trigger a safe rolling restart so the
        // connection string is injected immediately.
        sv, _ := c.st.GetService(ctx, serviceID)
        if sv != nil && sv.DesiredReleaseID != "" {
                return c.RestartForConfig(ctx, serviceID)
        }
        return nil
}

// RestartForConfig performs a safe rolling restart after an env change by
// reconciling the current active release with the new env (new confighash).
func (c *Controller) RestartForConfig(ctx context.Context, serviceID string) error {
        sv, err := c.st.GetService(ctx, serviceID)
        if err != nil {
                return err
        }
        if sv.DesiredReleaseID == "" {
                return nil // nothing deployed yet
        }
        rel, err := c.st.GetRelease(ctx, sv.DesiredReleaseID)
        if err != nil {
                return err
        }
        c.event(ctx, serviceID, rel.ID, "restart", "started", "config change")
        if err := c.reconcileService(ctx, sv, rel); err != nil {
                c.event(ctx, serviceID, rel.ID, "restart", "failed", err.Error())
                return err
        }
        return nil
}

// Scale changes replica count and persists it.
func (c *Controller) Scale(ctx context.Context, serviceID string, replicas int) error {
        sv, err := c.st.GetService(ctx, serviceID)
        if err != nil {
                return err
        }
        sv.Replicas = replicas
        if err := c.st.UpdateService(ctx, sv); err != nil {
                return err
        }
        c.event(ctx, serviceID, sv.ActiveReleaseID, "scale", "started", fmt.Sprintf("to %d replicas", replicas))
        if err := c.be.Scale(ctx, serviceID, replicas); err != nil {
                c.event(ctx, serviceID, sv.ActiveReleaseID, "scale", "failed", err.Error())
                return err
        }
        c.event(ctx, serviceID, sv.ActiveReleaseID, "scale", "succeeded", fmt.Sprintf("now %d replicas", replicas))
        return nil
}

// Rollback re-points a service to a prior release's already-built image.
func (c *Controller) Rollback(ctx context.Context, serviceID, releaseID string) error {
        sv, err := c.st.GetService(ctx, serviceID)
        if err != nil {
                return err
        }
        rel, err := c.st.GetRelease(ctx, releaseID)
        if err != nil {
                return err
        }
        if rel.ServiceID != serviceID {
                return fmt.Errorf("release %s does not belong to service %s", releaseID, serviceID)
        }
        c.event(ctx, serviceID, releaseID, "rollback", "started", "rolling back")
        // Restore the exact prior CONFIGURATION too (spec §5.4): rewrite the live env
        // from the release's sealed snapshot so both this reconcile and the ongoing
        // reconcile loop converge to the rolled-back state.
        if err := c.restoreEnvFromSnapshot(ctx, serviceID, rel.EnvSnapshot); err != nil {
                c.event(ctx, serviceID, releaseID, "rollback", "failed", "restore env: "+err.Error())
                return err
        }
        sv.DesiredReleaseID = releaseID
        if err := c.st.UpdateService(ctx, sv); err != nil {
                return err
        }
        if err := c.reconcileService(ctx, sv, rel); err != nil {
                c.event(ctx, serviceID, releaseID, "rollback", "failed", err.Error())
                return err
        }
        c.event(ctx, serviceID, releaseID, "rollback", "succeeded", "rolled back")
        return nil
}

// restoreEnvFromSnapshot replaces a service's live env vars with the values from
// a sealed release snapshot, preserving the secret flag for keys that still exist.
func (c *Controller) restoreEnvFromSnapshot(ctx context.Context, serviceID, snapshot string) error {
        snap, err := c.envFromSnapshot(snapshot)
        if err != nil {
                return err
        }
        // Record current secret flags to preserve classification.
        curSecret := map[string]bool{}
        if cur, err := c.st.ListEnvVars(ctx, serviceID); err == nil {
                for _, v := range cur {
                        curSecret[v.Key] = v.Secret
                        // Delete keys not present in the snapshot.
                        if _, ok := snap[v.Key]; !ok {
                                _ = c.st.DeleteEnvVar(ctx, serviceID, v.Key)
                        }
                }
        }
        for k, v := range snap {
                if err := c.SetEnv(ctx, serviceID, k, v, curSecret[k]); err != nil {
                        return err
                }
        }
        return nil
}

// ResolveIntent satisfies backend.IntentResolver: builds the Intent for a prior
// release using its env snapshot (config immutability).
func (c *Controller) ResolveIntent(ctx context.Context, serviceID, releaseID string) (backend.Intent, error) {
        sv, err := c.st.GetService(ctx, serviceID)
        if err != nil {
                return backend.Intent{}, err
        }
        rel, err := c.st.GetRelease(ctx, releaseID)
        if err != nil {
                return backend.Intent{}, err
        }
        env, err := c.envFromSnapshot(rel.EnvSnapshot)
        if err != nil {
                return backend.Intent{}, err
        }
        return c.buildIntent(ctx, sv, rel, env)
}

// Destroy removes a service's containers and routing, then deletes intent.
func (c *Controller) Destroy(ctx context.Context, serviceID string) error {
        if err := c.be.Destroy(ctx, serviceID); err != nil {
                c.logf("destroy backend: %v", err)
        }
        return c.st.DeleteService(ctx, serviceID)
}

func (c *Controller) event(ctx context.Context, serviceID, releaseID, kind, status, msg string) {
        _ = c.st.CreateEvent(ctx, &store.DeployEvent{
                ID:        NewID("evt"),
                ServiceID: serviceID,
                ReleaseID: releaseID,
                Kind:      kind,
                Status:    status,
                Message:   msg,
                CreatedAt: time.Now().UTC(),
        })
}

// BuildLogs exposes the build log bus for SSE streaming.
func (c *Controller) BuildLogs() *LogBus { return c.buildLogs }

// Store exposes the underlying store for read endpoints.
func (c *Controller) Store() store.Store { return c.st }

// Backend exposes the backend for logs/metrics endpoints.
func (c *Controller) Backend() backend.Backend { return c.be }

// Reconcile loop ----------------------------------------------------------

// Loop periodically re-asserts desired state (self-heal of routing/containers).
type Loop struct {
        c        *Controller
        interval time.Duration
        stop     chan struct{}
        once     sync.Once
}

// NewLoop builds the reconcile loop.
func NewLoop(c *Controller, interval time.Duration) *Loop {
        return &Loop{c: c, interval: interval, stop: make(chan struct{})}
}

// Start runs the loop until Stop.
func (l *Loop) Start(ctx context.Context) {
        go func() {
                t := time.NewTicker(l.interval)
                defer t.Stop()
                for {
                        select {
                        case <-ctx.Done():
                                return
                        case <-l.stop:
                                return
                        case <-t.C:
                                l.tick(ctx)
                        }
                }
        }()
}

// Stop halts the loop.
func (l *Loop) Stop() { l.once.Do(func() { close(l.stop) }) }

// tick re-asserts routing for all active services (converges drift, e.g. after
// container restart changed an IP, or nginx config lost after a VM image update).
func (l *Loop) tick(ctx context.Context) {
        svcs, err := l.c.st.ListAllServices(ctx)
        if err != nil {
                return
        }
        // Deterministic order.
        sort.Slice(svcs, func(i, j int) bool { return svcs[i].ID < svcs[j].ID })
        for _, sv := range svcs {
                if sv.DesiredReleaseID == "" || sv.Type != store.TypeWeb {
                        continue
                }
                rel, err := l.c.st.GetRelease(ctx, sv.DesiredReleaseID)
                if err != nil {
                        continue
                }
                env, err := l.c.envMap(ctx, sv.ID)
                if err != nil {
                        continue
                }
                _ = l.c.applyAttachments(ctx, sv, env)
                intent, err := l.c.buildIntent(ctx, sv, rel, env)
                if err != nil {
                        continue
                }
                // Reconcile is idempotent: fast-path no-op if already converged.
                if _, err := l.c.be.Reconcile(ctx, intent); err != nil {
                        l.c.logf("reconcile loop: service %s: %v", sv.ID, err)
                        continue
                }
                // A successful converge means the desired release is actually serving;
                // promote it so the intent store matches reality (e.g. finalize a deploy
                // whose synchronous reconcile was interrupted, or self-heal after drift).
                if sv.ActiveReleaseID != rel.ID || rel.Status != store.ReleaseActive {
                        l.c.promoteRelease(ctx, sv, rel)
                }
        }
}
