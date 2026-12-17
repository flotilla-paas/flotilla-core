// Package reconciler contains the control loop and the controller that
// orchestrates the store, build service, execution backend and router.
package reconciler

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/flotilla-paas/flotilla-core/internal/backend"
	"github.com/flotilla-paas/flotilla-core/internal/build"
	"github.com/flotilla-paas/flotilla-core/internal/crypto"
	"github.com/flotilla-paas/flotilla-core/internal/router"
	"github.com/flotilla-paas/flotilla-core/internal/store"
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

	locksMu      sync.Mutex
	serviceLocks map[string]*sync.Mutex
	publicSuffix string
}

var ErrValidation = errors.New("validation")

func NewController(st store.Store, be backend.Backend, bld *build.Builder, sealer *crypto.Sealer, ng *router.NginxManager, ingress *router.Ingress, logf func(string, ...any)) *Controller {
	c := &Controller{st: st, be: be, bld: bld, sealer: sealer, ng: ng, ingress: ingress, logf: logf, buildLogs: NewLogBus(), serviceLocks: map[string]*sync.Mutex{}, publicSuffix: "flotilla.local"}
	return c
}

func (c *Controller) SetPublicSuffix(suffix string) { c.publicSuffix = suffix }

func (c *Controller) lockService(sid string) func() {
	c.locksMu.Lock()
	m := c.serviceLocks[sid]
	if m == nil {
		m = &sync.Mutex{}
		c.serviceLocks[sid] = m
	}
	c.locksMu.Unlock()
	m.Lock()
	return m.Unlock
}

func (c *Controller) tryLockService(sid string) (func(), bool) {
	c.locksMu.Lock()
	m := c.serviceLocks[sid]
	if m == nil {
		m = &sync.Mutex{}
		c.serviceLocks[sid] = m
	}
	c.locksMu.Unlock()
	if !m.TryLock() {
		return nil, false
	}
	return m.Unlock, true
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
	if slug == "" || len(slug) > 63 {
		return nil, fmt.Errorf("%w: invalid service name", ErrValidation)
	}
	if in.Type == "" {
		in.Type = store.TypeWeb
	}
	if in.Source == "" && in.Image != "" {
		in.Source = store.SourceImage
	}
	if in.ContainerPort == 0 {
		in.ContainerPort = 80
	}
	if in.HealthPath == "" {
		in.HealthPath = "/"
	}
	if in.Replicas < 0 {
		return nil, fmt.Errorf("%w: replicas must be >= 1", ErrValidation)
	}
	if in.Replicas == 0 {
		in.Replicas = 1
	}
	if err := validateServiceFields(in.Type, in.Source, in.Image, in.RepoURL, in.ContainerPort, in.HealthPath, in.Replicas); err != nil {
		return nil, err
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

func validateServiceFields(kind store.ServiceType, src store.SourceType, image, repoURL string, port int, healthPath string, replicas int) error {
	switch kind {
	case store.TypeWeb, store.TypeDatabase:
	default:
		return fmt.Errorf("%w: unsupported service type %q", ErrValidation, kind)
	}
	switch src {
	case store.SourceImage:
		if strings.TrimSpace(image) == "" {
			return fmt.Errorf("%w: image is required for image source", ErrValidation)
		}
		if strings.ContainsAny(image, " \t\r\n") {
			return fmt.Errorf("%w: invalid image reference", ErrValidation)
		}
	case store.SourceGit:
		if strings.TrimSpace(repoURL) == "" {
			return fmt.Errorf("%w: repo_url is required for git source", ErrValidation)
		}
		if strings.ContainsAny(repoURL, " \t\r\n") {
			return fmt.Errorf("%w: invalid repo_url", ErrValidation)
		}
	default:
		return fmt.Errorf("%w: unsupported source %q", ErrValidation, src)
	}
	if port < 1 || port > 65535 {
		return fmt.Errorf("%w: container_port must be between 1 and 65535", ErrValidation)
	}
	if !strings.HasPrefix(healthPath, "/") {
		return fmt.Errorf("%w: health_path must start with /", ErrValidation)
	}
	if replicas < 1 {
		return fmt.Errorf("%w: replicas must be >= 1", ErrValidation)
	}
	return nil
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
	unlock := c.lockService(serviceID)
	defer unlock()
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
	if err := validateServiceFields(sv.Type, sv.Source, sv.Image, sv.RepoURL, sv.ContainerPort, sv.HealthPath, sv.Replicas); err != nil {
		return nil, err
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
		host = sub + "." + c.publicSuffix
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
	unlock := c.lockService(serviceID)
	defer unlock()
	return c.setEnvLocked(ctx, serviceID, key, value, secret)
}

func (c *Controller) setEnvLocked(ctx context.Context, sid, key, value string, secret bool) error {
	if _, err := c.st.GetService(ctx, sid); err != nil {
		return err
	}
	if strings.TrimSpace(key) == "" || strings.ContainsAny(key, "= \t\r\n") {
		return fmt.Errorf("%w: invalid env key", ErrValidation)
	}
	sealed, err := c.sealer.Seal(value)
	if err != nil {
		return err
	}
	return c.st.UpsertEnvVar(ctx, &store.EnvVar{
		ID:        NewID("env"),
		ServiceID: sid,
		Key:       key,
		Sealed:    sealed,
		Secret:    secret,
		UpdatedAt: time.Now().UTC(),
	})
}

func (c *Controller) DeleteEnv(ctx context.Context, sid, key string, restart bool) error {
	unlock := c.lockService(sid)
	defer unlock()
	if _, err := c.st.GetService(ctx, sid); err != nil {
		return err
	}
	if err := c.st.DeleteEnvVar(ctx, sid, key); err != nil {
		return err
	}
	if restart {
		return c.restartForConfigLocked(ctx, sid)
	}
	return nil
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
	unlock := c.lockService(serviceID)
	defer unlock()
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
	switch sv.Source {
	case store.SourceImage:
		rel.Image = sv.Image
		rel.Status = store.ReleaseBuilt
	case store.SourceGit:
		rel.Image = fmt.Sprintf("flotilla/%s:%s", sv.Slug, rel.ID)
		rel.Status = store.ReleaseBuilding
	default:
		return nil, fmt.Errorf("%w: unknown source %q", ErrValidation, sv.Source)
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
			bctx := context.WithoutCancel(ctx)
			if uerr := c.st.UpdateRelease(bctx, rel); uerr != nil {
				c.logf("mark build failure %s: %v", rel.ID, uerr)
			}
			c.event(bctx, serviceID, rel.ID, "deploy", "failed", "build failed: "+berr.Error())
			c.buildLogs.Close(rel.ID)
			return rel, berr
		}
		rel.GitCommit = res.GitCommit
		rel.Status = store.ReleaseBuilt
		if uerr := c.st.UpdateRelease(ctx, rel); uerr != nil {
			c.buildLogs.Close(rel.ID)
			c.event(context.WithoutCancel(ctx), serviceID, rel.ID, "deploy", "failed", uerr.Error())
			return rel, uerr
		}
		c.buildLogs.Close(rel.ID)
	}

	snap, err := c.sealedEnvSnapshot(ctx, serviceID)
	if err != nil {
		bctx := context.WithoutCancel(ctx)
		rel.Status = store.ReleaseFailed
		rel.Message = err.Error()
		if uerr := c.st.UpdateRelease(bctx, rel); uerr != nil {
			c.logf("mark snapshot failure %s: %v", rel.ID, uerr)
		}
		c.event(bctx, serviceID, rel.ID, "deploy", "failed", err.Error())
		return rel, err
	}
	rel.EnvSnapshot = snap
	if err := c.st.UpdateRelease(ctx, rel); err != nil {
		c.event(context.WithoutCancel(ctx), serviceID, rel.ID, "deploy", "failed", err.Error())
		return rel, err
	}

	sv.DesiredReleaseID = rel.ID
	if err := c.st.SetDesiredRelease(ctx, sv, rel); err != nil {
		return rel, err
	}
	if rerr := c.reconcileService(ctx, sv, rel); rerr != nil {
		bctx := context.WithoutCancel(ctx)
		rel.Message = rerr.Error()
		failed, ferr := c.st.MarkReleaseFailed(bctx, rel)
		if ferr != nil {
			c.logf("mark release %s failed: %v", rel.ID, ferr)
			c.event(bctx, serviceID, rel.ID, "deploy", "failed", rerr.Error())
			return rel, fmt.Errorf("%w (mark release failed: %v)", rerr, ferr)
		}
		if failed {
			rel.Status = store.ReleaseFailed
			c.clearFailedRelease(bctx, sv, rel)
		} else if cur, gerr := c.st.GetRelease(bctx, rel.ID); gerr == nil {
			rel = cur
		}
		c.event(bctx, serviceID, rel.ID, "deploy", "failed", rerr.Error())
		return rel, rerr
	}
	c.event(ctx, serviceID, rel.ID, "deploy", "succeeded", "reconciled")
	return rel, nil
}

func (c *Controller) clearFailedRelease(ctx context.Context, sv *store.Service, rel *store.Release) {
	ctx = context.WithoutCancel(ctx)
	if err := c.st.ClearFailedRelease(ctx, sv, rel); err != nil {
		c.logf("clear failed release %s from service %s: %v", rel.ID, sv.ID, err)
	}
}

func (c *Controller) sealedEnvSnapshot(ctx context.Context, serviceID string) (string, error) {
	m, err := c.envMap(ctx, serviceID)
	if err != nil {
		return "", err
	}
	raw, err := json.Marshal(m)
	if err != nil {
		return "", err
	}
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
	if err := json.Unmarshal([]byte(pt), &m); err != nil {
		return nil, err
	}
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

func (c *Controller) convergeRelease(ctx context.Context, sv *store.Service, rel *store.Release, env map[string]string) (backend.ServiceState, error) {
	if sv.Type == store.TypeWeb {
		if _, err := c.EnsureDomain(ctx, sv); err != nil {
			return backend.ServiceState{}, err
		}
	}
	envCopy := make(map[string]string, len(env))
	for k, v := range env {
		envCopy[k] = v
	}
	if err := c.applyAttachments(ctx, sv, envCopy); err != nil {
		return backend.ServiceState{}, err
	}
	intent, err := c.buildIntent(ctx, sv, rel, envCopy)
	if err != nil {
		return backend.ServiceState{}, err
	}
	return c.be.Reconcile(ctx, intent)
}

// reconcileService ensures a domain exists (for web), builds intent and reconciles.
func (c *Controller) reconcileService(ctx context.Context, sv *store.Service, rel *store.Release) error {
	if rel.Status == store.ReleaseFailed || rel.Status == store.ReleasePending || rel.Status == store.ReleaseBuilding {
		return fmt.Errorf("%w: release %s is not deployable", ErrValidation, rel.ID)
	}
	env, err := c.envMap(ctx, sv.ID)
	if err != nil {
		return err
	}
	if _, err := c.convergeRelease(ctx, sv, rel, env); err != nil {
		return err
	}
	return c.promoteRelease(ctx, sv, rel)
}

// promoteRelease marks rel as the active release for sv (and the previous active
// release inactive), persisting both. Idempotent: a no-op when rel is already the
// active release and carries active status. Shared by the synchronous deploy path
// and the self-heal reconcile loop so both converge the intent store identically.
func (c *Controller) promoteRelease(ctx context.Context, sv *store.Service, rel *store.Release) error {
	if rel.Status == store.ReleaseFailed || rel.Status == store.ReleasePending || rel.Status == store.ReleaseBuilding {
		return fmt.Errorf("%w: release %s is not deployable", ErrValidation, rel.ID)
	}
	if rel.Status != store.ReleaseActive {
		rel.Status = store.ReleaseActive
		rel.Message = ""
		if err := c.st.UpdateRelease(ctx, rel); err != nil {
			return err
		}
	}
	cur, err := c.st.GetService(ctx, sv.ID)
	if err != nil {
		return err
	}
	if cur.ActiveReleaseID != "" && cur.ActiveReleaseID != rel.ID {
		prev, perr := c.st.GetRelease(ctx, cur.ActiveReleaseID)
		if perr != nil && !errors.Is(perr, store.ErrNotFound) {
			return perr
		}
		if prev != nil && prev.Status != store.ReleaseInactive {
			prev.Status = store.ReleaseInactive
			if err := c.st.UpdateRelease(ctx, prev); err != nil {
				return err
			}
		}
	}
	cur.ActiveReleaseID = rel.ID
	cur.DesiredReleaseID = rel.ID
	if err := c.st.UpdateService(ctx, cur); err != nil {
		return err
	}
	sv.ActiveReleaseID = cur.ActiveReleaseID
	sv.DesiredReleaseID = cur.DesiredReleaseID
	return nil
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
			return fmt.Errorf("attachment %s provider: %w", a.ID, err)
		}
		conn, err := c.connectionString(ctx, provider)
		if err != nil {
			return fmt.Errorf("attachment %s connection string: %w", a.ID, err)
		}
		env[a.EnvKey] = conn
	}
	return nil
}

// connectionString derives a service-to-service connection URL. Services reach
// each other by container name over the project's bridge network. For databases
// we compose a scheme-specific URL from the provider's env (user/pass/db).
func (c *Controller) connectionString(ctx context.Context, provider *store.Service) (string, error) {
	host := provider.Slug
	penv, err := c.envMap(ctx, provider.ID)
	if err != nil {
		return "", err
	}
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

func (c *Controller) Attach(ctx context.Context, serviceID, providerID, envKey string) error {
	unlock := c.lockService(serviceID)
	defer unlock()
	if serviceID == providerID {
		return fmt.Errorf("%w: service cannot attach to itself", ErrValidation)
	}
	if _, err := c.st.GetService(ctx, serviceID); err != nil {
		return fmt.Errorf("service: %w", err)
	}
	if _, err := c.st.GetService(ctx, providerID); err != nil {
		return fmt.Errorf("provider: %w", err)
	}
	if strings.TrimSpace(envKey) == "" || strings.ContainsAny(envKey, "= \t\r\n") {
		return fmt.Errorf("%w: invalid env_key", ErrValidation)
	}
	existing, err := c.st.ListAttachments(ctx, serviceID)
	if err != nil {
		return err
	}
	for _, a := range existing {
		if a.ProviderID == providerID && a.EnvKey == envKey {
			return fmt.Errorf("%w: attachment already exists", ErrValidation)
		}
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
	return c.restartIfDeployedLocked(ctx, serviceID)
}

func (c *Controller) Detach(ctx context.Context, sid, aid string) error {
	unlock := c.lockService(sid)
	defer unlock()
	if _, err := c.st.GetService(ctx, sid); err != nil {
		return err
	}
	atts, err := c.st.ListAttachments(ctx, sid)
	if err != nil {
		return err
	}
	found := false
	for _, a := range atts {
		if a.ID == aid {
			found = true
			break
		}
	}
	if !found {
		return store.ErrNotFound
	}
	if err := c.st.DeleteAttachment(ctx, aid); err != nil {
		return err
	}
	return c.restartIfDeployedLocked(ctx, sid)
}

func (c *Controller) ListAttachments(ctx context.Context, sid string) ([]*store.Attachment, error) {
	if _, err := c.st.GetService(ctx, sid); err != nil {
		return nil, err
	}
	atts, err := c.st.ListAttachments(ctx, sid)
	if err != nil {
		return nil, err
	}
	if atts == nil {
		atts = []*store.Attachment{}
	}
	return atts, nil
}

func (c *Controller) RestartForConfig(ctx context.Context, serviceID string) error {
	unlock := c.lockService(serviceID)
	defer unlock()
	return c.restartForConfigLocked(ctx, serviceID)
}

func (c *Controller) restartIfDeployedLocked(ctx context.Context, sid string) error {
	sv, err := c.st.GetService(ctx, sid)
	if err != nil {
		return err
	}
	if sv.DesiredReleaseID == "" && sv.ActiveReleaseID == "" {
		return nil
	}
	return c.restartForConfigLocked(ctx, sid)
}

func (c *Controller) restartForConfigLocked(ctx context.Context, sid string) error {
	sv, err := c.st.GetService(ctx, sid)
	if err != nil {
		return err
	}
	var rel *store.Release
	for _, rid := range []string{sv.DesiredReleaseID, sv.ActiveReleaseID} {
		if rid == "" {
			continue
		}
		candidate, rerr := c.st.GetRelease(ctx, rid)
		if rerr != nil {
			return rerr
		}
		if candidate.Status != store.ReleaseFailed && candidate.Status != store.ReleasePending && candidate.Status != store.ReleaseBuilding {
			rel = candidate
			break
		}
	}
	if rel == nil {
		return nil
	}
	c.event(ctx, sid, rel.ID, "restart", "started", "config change")
	if err := c.reconcileService(ctx, sv, rel); err != nil {
		c.event(ctx, sid, rel.ID, "restart", "failed", err.Error())
		return err
	}
	c.event(ctx, sid, rel.ID, "restart", "succeeded", "config applied")
	return nil
}

func (c *Controller) Scale(ctx context.Context, serviceID string, replicas int) error {
	unlock := c.lockService(serviceID)
	defer unlock()
	if replicas < 1 {
		return fmt.Errorf("%w: replicas must be >= 1", ErrValidation)
	}
	sv, err := c.st.GetService(ctx, serviceID)
	if err != nil {
		return err
	}
	relID := sv.DesiredReleaseID
	if relID == "" {
		relID = sv.ActiveReleaseID
	}
	if relID == "" {
		return fmt.Errorf("%w: service has no deployed release", ErrValidation)
	}
	rel, err := c.st.GetRelease(ctx, relID)
	if err != nil {
		return err
	}
	if rel.Status == store.ReleaseFailed || rel.Status == store.ReleasePending || rel.Status == store.ReleaseBuilding {
		return fmt.Errorf("%w: release %s is not deployable", ErrValidation, rel.ID)
	}
	if sv.Type == store.TypeWeb {
		if _, err := c.EnsureDomain(ctx, sv); err != nil {
			return err
		}
	}
	env, err := c.envMap(ctx, serviceID)
	if err != nil {
		return err
	}
	if err := c.applyAttachments(ctx, sv, env); err != nil {
		return err
	}
	intent, err := c.buildIntent(ctx, sv, rel, env)
	if err != nil {
		return err
	}
	intent.Replicas = replicas
	c.event(ctx, serviceID, rel.ID, "scale", "started", fmt.Sprintf("to %d replicas", replicas))
	if err := c.be.Scale(ctx, intent); err != nil {
		c.event(ctx, serviceID, rel.ID, "scale", "failed", err.Error())
		return err
	}
	oldReplicas := sv.Replicas
	sv.Replicas = replicas
	if err := c.st.UpdateService(ctx, sv); err != nil {
		intent.Replicas = oldReplicas
		if rerr := c.be.Scale(ctx, intent); rerr != nil {
			c.logf("restore replicas for %s: %v", serviceID, rerr)
		}
		c.event(ctx, serviceID, rel.ID, "scale", "failed", err.Error())
		return err
	}
	c.event(ctx, serviceID, rel.ID, "scale", "succeeded", fmt.Sprintf("now %d replicas", replicas))
	return nil
}

func (c *Controller) Rollback(ctx context.Context, serviceID, releaseID string) error {
	unlock := c.lockService(serviceID)
	defer unlock()
	sv, err := c.st.GetService(ctx, serviceID)
	if err != nil {
		return err
	}
	rel, err := c.st.GetRelease(ctx, releaseID)
	if err != nil {
		return err
	}
	if rel.ServiceID != serviceID {
		return fmt.Errorf("%w: release %s does not belong to service %s", ErrValidation, releaseID, serviceID)
	}
	switch rel.Status {
	case store.ReleaseFailed, store.ReleasePending, store.ReleaseBuilding:
		return fmt.Errorf("%w: release %s is not deployable", ErrValidation, rel.ID)
	case store.ReleaseBuilt, store.ReleaseActive, store.ReleaseInactive:
	default:
		return fmt.Errorf("%w: release %s has unknown status", ErrValidation, rel.ID)
	}
	if rel.EnvSnapshot == "" {
		return fmt.Errorf("%w: release %s has no env snapshot", ErrValidation, rel.ID)
	}
	snapEnv, err := c.envFromSnapshot(rel.EnvSnapshot)
	if err != nil {
		return fmt.Errorf("%w: release %s has unusable env snapshot: %v", ErrValidation, rel.ID, err)
	}
	c.event(ctx, serviceID, releaseID, "rollback", "started", "rolling back")
	if _, err := c.convergeRelease(ctx, sv, rel, snapEnv); err != nil {
		c.event(ctx, serviceID, releaseID, "rollback", "failed", err.Error())
		return err
	}
	vars, err := c.envVarsFromSnapshot(ctx, serviceID, rel.EnvSnapshot)
	if err != nil {
		c.event(ctx, serviceID, releaseID, "rollback", "failed", "prepare env: "+err.Error())
		return err
	}
	if err := c.st.CommitRollback(ctx, sv, rel, vars); err != nil {
		c.event(ctx, serviceID, releaseID, "rollback", "failed", "commit: "+err.Error())
		if sv.ActiveReleaseID != "" && sv.ActiveReleaseID != rel.ID {
			if prev, gerr := c.st.GetRelease(ctx, sv.ActiveReleaseID); gerr == nil {
				if prevEnv, perr := c.envMap(ctx, sv.ID); perr == nil {
					if _, rerr := c.convergeRelease(ctx, sv, prev, prevEnv); rerr != nil {
						c.logf("restore previous release %s: %v", prev.ID, rerr)
					}
				}
			}
		}
		return err
	}
	sv.DesiredReleaseID = rel.ID
	sv.ActiveReleaseID = rel.ID
	rel.Status = store.ReleaseActive
	rel.Message = ""
	c.event(ctx, serviceID, releaseID, "rollback", "succeeded", "rolled back")
	return nil
}

func (c *Controller) envVarsFromSnapshot(ctx context.Context, sid, snapshot string) ([]*store.EnvVar, error) {
	snap, err := c.envFromSnapshot(snapshot)
	if err != nil {
		return nil, err
	}
	cur, err := c.st.ListEnvVars(ctx, sid)
	if err != nil {
		return nil, err
	}
	secretFlags := map[string]bool{}
	for _, v := range cur {
		secretFlags[v.Key] = v.Secret
	}
	keys := make([]string, 0, len(snap))
	for k := range snap {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	now := time.Now().UTC()
	vars := make([]*store.EnvVar, 0, len(keys))
	for _, k := range keys {
		sealed, err := c.sealer.Seal(snap[k])
		if err != nil {
			return nil, err
		}
		vars = append(vars, &store.EnvVar{
			ID:        NewID("env"),
			ServiceID: sid,
			Key:       k,
			Sealed:    sealed,
			Secret:    secretFlags[k],
			UpdatedAt: now,
		})
	}
	return vars, nil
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
	if rel.ServiceID != serviceID {
		return backend.Intent{}, fmt.Errorf("%w: release does not belong to service", ErrValidation)
	}
	if rel.Status == store.ReleaseFailed || rel.Status == store.ReleasePending || rel.Status == store.ReleaseBuilding {
		return backend.Intent{}, fmt.Errorf("%w: release %s is not deployable", ErrValidation, rel.ID)
	}
	env, err := c.envFromSnapshot(rel.EnvSnapshot)
	if err != nil {
		return backend.Intent{}, err
	}
	if err := c.applyAttachments(ctx, sv, env); err != nil {
		return backend.Intent{}, err
	}
	return c.buildIntent(ctx, sv, rel, env)
}

// Destroy removes a service's containers and routing, then deletes intent.
func (c *Controller) Destroy(ctx context.Context, serviceID string) error {
	unlock := c.lockService(serviceID)
	defer unlock()
	if _, err := c.st.GetService(ctx, serviceID); err != nil {
		return err
	}
	c.event(ctx, serviceID, "", "destroy", "started", "destroying service")
	if err := c.be.Destroy(ctx, serviceID); err != nil {
		c.logf("destroy backend: %v", err)
		c.event(ctx, serviceID, "", "destroy", "failed", err.Error())
		return err
	}
	if err := c.st.DeleteService(ctx, serviceID); err != nil {
		c.event(ctx, serviceID, "", "destroy", "failed", err.Error())
		return err
	}
	return nil
}

func (c *Controller) RecoverInterrupted(ctx context.Context) error {
	svcs, err := c.st.ListAllServices(ctx)
	if err != nil {
		return err
	}
	for _, snap := range svcs {
		unlock := c.lockService(snap.ID)
		releases, lerr := c.st.ListReleases(ctx, snap.ID)
		if lerr != nil {
			unlock()
			return lerr
		}
		for _, rel := range releases {
			if rel.Status != store.ReleasePending && rel.Status != store.ReleaseBuilding {
				continue
			}
			rel.Message = "interrupted by control plane restart"
			if _, merr := c.st.MarkReleaseFailed(ctx, rel); merr != nil {
				unlock()
				return merr
			}
		}
		sv, gerr := c.st.GetService(ctx, snap.ID)
		if gerr != nil {
			unlock()
			if errors.Is(gerr, store.ErrNotFound) {
				continue
			}
			return gerr
		}
		if sv.DesiredReleaseID != "" {
			if rel, rerr := c.st.GetRelease(ctx, sv.DesiredReleaseID); rerr == nil && rel.Status == store.ReleaseFailed {
				c.clearFailedRelease(ctx, sv, rel)
			}
		}
		unlock()
	}
	return nil
}

func (c *Controller) event(ctx context.Context, serviceID, releaseID, kind, status, msg string) {
	if err := c.st.CreateEvent(ctx, &store.DeployEvent{
		ID:        NewID("evt"),
		ServiceID: serviceID,
		ReleaseID: releaseID,
		Kind:      kind,
		Status:    status,
		Message:   msg,
		CreatedAt: time.Now().UTC(),
	}); err != nil {
		c.logf("create event %s/%s: %v", kind, status, err)
	}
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

func (l *Loop) tick(ctx context.Context) {
	svcs, err := l.c.st.ListAllServices(ctx)
	if err != nil {
		return
	}
	sort.Slice(svcs, func(i, j int) bool { return svcs[i].ID < svcs[j].ID })
	for _, snap := range svcs {
		unlock, ok := l.c.tryLockService(snap.ID)
		if !ok {
			continue
		}
		sv, gerr := l.c.st.GetService(ctx, snap.ID)
		if gerr != nil {
			unlock()
			continue
		}
		target := sv.DesiredReleaseID
		if target == "" {
			target = sv.ActiveReleaseID
		}
		if target == "" {
			unlock()
			continue
		}
		rel, rerr := l.c.st.GetRelease(ctx, target)
		if rerr != nil {
			unlock()
			continue
		}
		if rel.Status == store.ReleaseFailed {
			l.c.clearFailedRelease(ctx, sv, rel)
			unlock()
			continue
		}
		if err := l.c.reconcileService(ctx, sv, rel); err != nil {
			l.c.logf("reconcile loop: service %s: %v", sv.ID, err)
		}
		unlock()
	}
}
