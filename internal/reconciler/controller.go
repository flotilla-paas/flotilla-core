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

type Controller struct {
	st      store.Store
	be      backend.Backend
	bld     *build.Builder
	sealer  *crypto.Sealer
	ng      *router.NginxManager
	ingress *router.Ingress
	logf    func(string, ...any)

	buildLogs *LogBus

	locksMu          sync.Mutex
	serviceLocks     map[store.ServiceID]*sync.Mutex
	projectLocks     map[store.ProjectID]*keyedLock
	environmentLocks map[store.EnvironmentID]*keyedLock
	publicSuffix     string
}

type keyedLock struct {
	mu   sync.Mutex
	refs int
}

var ErrValidation = errors.New("validation")

var ErrConflict = store.ErrConflict

func NewController(st store.Store, be backend.Backend, bld *build.Builder, sealer *crypto.Sealer, ng *router.NginxManager, ingress *router.Ingress, logf func(string, ...any)) *Controller {
	c := &Controller{st: st, be: be, bld: bld, sealer: sealer, ng: ng, ingress: ingress, logf: logf, buildLogs: NewLogBus(), serviceLocks: map[store.ServiceID]*sync.Mutex{}, projectLocks: map[store.ProjectID]*keyedLock{}, environmentLocks: map[store.EnvironmentID]*keyedLock{}, publicSuffix: "flotilla.local"}
	return c
}

func (c *Controller) SetPublicSuffix(suffix string) { c.publicSuffix = suffix }

func (c *Controller) lockService(sid store.ServiceID) func() {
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

func (c *Controller) lockProject(pid store.ProjectID) func() {
	c.locksMu.Lock()
	l := c.projectLocks[pid]
	if l == nil {
		l = &keyedLock{}
		c.projectLocks[pid] = l
	}
	l.refs++
	c.locksMu.Unlock()
	l.mu.Lock()
	return func() {
		l.mu.Unlock()
		c.locksMu.Lock()
		l.refs--
		if l.refs == 0 {
			delete(c.projectLocks, pid)
		}
		c.locksMu.Unlock()
	}
}

func (c *Controller) lockEnvironment(eid store.EnvironmentID) func() {
	c.locksMu.Lock()
	l := c.environmentLocks[eid]
	if l == nil {
		l = &keyedLock{}
		c.environmentLocks[eid] = l
	}
	l.refs++
	c.locksMu.Unlock()
	l.mu.Lock()
	return func() {
		l.mu.Unlock()
		c.locksMu.Lock()
		l.refs--
		if l.refs == 0 {
			delete(c.environmentLocks, eid)
		}
		c.locksMu.Unlock()
	}
}

func (c *Controller) Logf(format string, args ...any) {
	c.logf(format, args...)
}

func (c *Controller) tryLockService(sid store.ServiceID) (func(), bool) {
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

func NewID(prefix string) string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return prefix + "_" + hex.EncodeToString(b)
}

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

func validateSlug(slug string) error {
	if slug == "" || len(slug) > 63 {
		return fmt.Errorf("%w: slug must be between 1 and 63 characters", ErrValidation)
	}
	if slug[0] == '-' || slug[len(slug)-1] == '-' {
		return fmt.Errorf("%w: slug must not start or end with a hyphen", ErrValidation)
	}
	for _, r := range slug {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' {
			continue
		}
		return fmt.Errorf("%w: slug must be lowercase DNS-safe", ErrValidation)
	}
	return nil
}

func environmentNetwork(projectSlug, envSlug string, id store.EnvironmentID) string {
	suffix := strings.TrimPrefix(string(id), "env_")
	if len(suffix) > 8 {
		suffix = suffix[:8]
	}
	base := "flotilla-" + projectSlug + "-" + envSlug
	if len(base) > 54 {
		base = base[:54]
	}
	return strings.Trim(base, "-") + "-" + suffix
}

func (c *Controller) CreateProject(ctx context.Context, name string) (*store.Project, error) {
	slug := Slugify(name)
	if err := validateSlug(slug); err != nil {
		return nil, fmt.Errorf("%w: invalid project name", ErrValidation)
	}
	p := &store.Project{
		ID:        store.ProjectID(NewID("prj")),
		Name:      name,
		Slug:      slug,
		Network:   "flotilla-" + slug,
		CreatedAt: time.Now().UTC(),
	}
	if err := c.st.CreateProject(ctx, p); err != nil {
		return nil, err
	}
	if _, err := c.createEnvironment(ctx, p, "Production", "production"); err != nil {
		if derr := c.st.DeleteProject(ctx, p.ID); derr != nil {
			c.logf("rollback project %s: %v", p.ID, derr)
		}
		return nil, err
	}
	return p, nil
}

func (c *Controller) UpdateProject(ctx context.Context, id store.ProjectID, name string) (*store.Project, error) {
	if strings.TrimSpace(name) == "" {
		return nil, fmt.Errorf("%w: project name is required", ErrValidation)
	}
	p, err := c.st.GetProject(ctx, id)
	if err != nil {
		return nil, err
	}
	p.Name = name
	if err := c.st.UpdateProject(ctx, p); err != nil {
		return nil, err
	}
	return p, nil
}

func (c *Controller) createEnvironment(ctx context.Context, p *store.Project, name, slug string) (*store.Environment, error) {
	if err := validateSlug(slug); err != nil {
		return nil, fmt.Errorf("%w: invalid environment name", ErrValidation)
	}
	id := store.EnvironmentID(NewID("env"))
	network := environmentNetwork(p.Slug, slug, id)
	if slug == "production" {
		network = p.Network
	}
	e := &store.Environment{
		ID:        id,
		ProjectID: p.ID,
		Name:      name,
		Slug:      slug,
		Network:   network,
		CreatedAt: time.Now().UTC(),
	}
	if err := c.st.CreateEnvironment(ctx, e); err != nil {
		return nil, err
	}
	return e, nil
}

func (c *Controller) CreateEnvironment(ctx context.Context, projectID store.ProjectID, name string) (*store.Environment, error) {
	unlock := c.lockProject(projectID)
	defer unlock()
	p, err := c.st.GetProject(ctx, projectID)
	if err != nil {
		return nil, err
	}
	slug := Slugify(name)
	if slug == "production" {
		return nil, fmt.Errorf("%w: production environment already exists", ErrConflict)
	}
	return c.createEnvironment(ctx, p, name, slug)
}

func (c *Controller) UpdateEnvironment(ctx context.Context, id store.EnvironmentID, name string) (*store.Environment, error) {
	if strings.TrimSpace(name) == "" {
		return nil, fmt.Errorf("%w: environment name is required", ErrValidation)
	}
	e, err := c.st.GetEnvironment(ctx, id)
	if err != nil {
		return nil, err
	}
	e.Name = name
	if err := c.st.UpdateEnvironment(ctx, e); err != nil {
		return nil, err
	}
	return e, nil
}

func (c *Controller) DeleteEnvironment(ctx context.Context, id store.EnvironmentID) error {
	unlock := c.lockEnvironment(id)
	defer unlock()
	e, err := c.st.GetEnvironment(ctx, id)
	if err != nil {
		return err
	}
	if e.Slug == "production" {
		return fmt.Errorf("%w: production environment cannot be deleted", ErrValidation)
	}
	return c.deleteEnvironmentLocked(ctx, e)
}

func (c *Controller) DeleteProject(ctx context.Context, id store.ProjectID) error {
	unlock := c.lockProject(id)
	defer unlock()
	p, err := c.st.GetProject(ctx, id)
	if err != nil {
		return err
	}
	envs, err := c.st.ListEnvironments(ctx, p.ID)
	if err != nil {
		return err
	}
	for _, e := range envs {
		if err := c.deleteEnvironment(ctx, e); err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
	}
	return c.st.DeleteProject(ctx, p.ID)
}

func (c *Controller) deleteEnvironment(ctx context.Context, e *store.Environment) error {
	unlock := c.lockEnvironment(e.ID)
	defer unlock()
	fresh, err := c.st.GetEnvironment(ctx, e.ID)
	if err != nil {
		return err
	}
	return c.deleteEnvironmentLocked(ctx, fresh)
}

func (c *Controller) deleteEnvironmentLocked(ctx context.Context, e *store.Environment) error {
	services, err := c.st.ListServicesByEnvironment(ctx, e.ID)
	if err != nil {
		return err
	}
	for _, sv := range services {
		if err := c.Destroy(ctx, sv.ID); err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
	}
	if e.Network != "" {
		if err := c.be.RemoveNetwork(ctx, e.Network); err != nil {
			return fmt.Errorf("remove environment network: %w", err)
		}
	}
	return c.st.DeleteEnvironment(ctx, e.ID)
}

type CreateServiceInput struct {
	ProjectID     store.ProjectID
	EnvironmentID store.EnvironmentID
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
	Engine        store.EngineType
}

func (c *Controller) CreateService(ctx context.Context, in CreateServiceInput) (*store.Service, error) {
	var env *store.Environment
	var err error
	if in.EnvironmentID == "" {
		if in.ProjectID == "" {
			return nil, fmt.Errorf("%w: environment is required", ErrValidation)
		}
		found, err := c.st.GetEnvironmentBySlug(ctx, in.ProjectID, "production")
		if err != nil {
			return nil, fmt.Errorf("environment: %w", err)
		}
		env = found
		in.EnvironmentID = env.ID
	} else {
		found, err := c.st.GetEnvironment(ctx, in.EnvironmentID)
		if err != nil {
			return nil, fmt.Errorf("environment: %w", err)
		}
		env = found
	}
	unlockProject := c.lockProject(env.ProjectID)
	defer unlockProject()
	unlock := c.lockEnvironment(env.ID)
	defer unlock()
	env, err = c.st.GetEnvironment(ctx, env.ID)
	if err != nil {
		return nil, fmt.Errorf("environment: %w", err)
	}
	if in.ProjectID == "" {
		in.ProjectID = env.ProjectID
	}
	if env.ProjectID != in.ProjectID {
		return nil, fmt.Errorf("%w: environment does not belong to project", ErrValidation)
	}
	if _, err := c.st.GetProject(ctx, in.ProjectID); err != nil {
		return nil, fmt.Errorf("project: %w", err)
	}
	slug := Slugify(in.Name)
	if err := validateSlug(slug); err != nil {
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
		ID:            store.ServiceID(NewID("svc")),
		ProjectID:     in.ProjectID,
		EnvironmentID: in.EnvironmentID,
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

func subdomainFor(p *store.Project, s *store.Service) string {
	base := s.Slug + "-" + p.Slug

	suffix := strings.TrimPrefix(string(s.ID), "svc_")
	if len(suffix) > 6 {
		suffix = suffix[:6]
	}
	label := base + "-" + suffix
	if len(label) > 50 {
		label = label[:50]
	}
	return strings.Trim(label, "-")
}

type UpdateSpecInput struct {
	Image         *string
	RepoURL       *string
	GitRef        *string
	BuildPath     *string
	StartCmd      *string
	ContainerPort *int
	HealthPath    *string
}

func (c *Controller) UpdateServiceSpec(ctx context.Context, serviceID store.ServiceID, in UpdateSpecInput) (*store.Service, error) {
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
		ID:        store.DomainID(NewID("dom")),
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

func (c *Controller) hostnames(ctx context.Context, serviceID store.ServiceID) ([]string, error) {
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

func (c *Controller) SetEnv(ctx context.Context, serviceID store.ServiceID, key, value string, secret bool) error {
	unlock := c.lockService(serviceID)
	defer unlock()
	return c.setEnvLocked(ctx, serviceID, key, value, secret)
}

func (c *Controller) setEnvLocked(ctx context.Context, sid store.ServiceID, key, value string, secret bool) error {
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
		ID:        store.EnvVarID(NewID("evv")),
		ServiceID: sid,
		Key:       key,
		Sealed:    sealed,
		Secret:    secret,
		UpdatedAt: time.Now().UTC(),
	})
}

func (c *Controller) DeleteEnv(ctx context.Context, sid store.ServiceID, key string, restart bool) error {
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

func (c *Controller) envMap(ctx context.Context, serviceID store.ServiceID) (map[string]string, error) {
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

func (c *Controller) Deploy(ctx context.Context, serviceID store.ServiceID) (*store.Release, error) {
	unlock := c.lockService(serviceID)
	defer unlock()
	sv, err := c.st.GetService(ctx, serviceID)
	if err != nil {
		return nil, err
	}
	rel := &store.Release{
		ID:        store.ReleaseID(NewID("rel")),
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
		logw := c.buildLogs.Writer(string(rel.ID))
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
			c.buildLogs.Close(string(rel.ID))
			return rel, berr
		}
		rel.GitCommit = res.GitCommit
		rel.Status = store.ReleaseBuilt
		if uerr := c.st.UpdateRelease(ctx, rel); uerr != nil {
			c.buildLogs.Close(string(rel.ID))
			c.event(context.WithoutCancel(ctx), serviceID, rel.ID, "deploy", "failed", uerr.Error())
			return rel, uerr
		}
		c.buildLogs.Close(string(rel.ID))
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

func (c *Controller) sealedEnvSnapshot(ctx context.Context, serviceID store.ServiceID) (string, error) {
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

func (c *Controller) buildIntent(ctx context.Context, sv *store.Service, rel *store.Release, env map[string]string) (backend.Intent, error) {
	p, err := c.st.GetProject(ctx, sv.ProjectID)
	if err != nil {
		return backend.Intent{}, err
	}
	environment, err := c.st.GetEnvironment(ctx, sv.EnvironmentID)
	if err != nil {
		return backend.Intent{}, err
	}
	if environment.ProjectID != sv.ProjectID {
		return backend.Intent{}, fmt.Errorf("%w: environment does not belong to project", ErrValidation)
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
		ServiceID:       sv.ID,
		ProjectID:       sv.ProjectID,
		EnvironmentID:   sv.EnvironmentID,
		ServiceSlug:     sv.Slug,
		ProjectSlug:     p.Slug,
		EnvironmentSlug: environment.Slug,
		ReleaseID:       rel.ID,
		Image:           rel.Image,
		Replicas:        sv.Replicas,
		Env:             env,
		Network:         environment.Network,
		ContainerPort:   sv.ContainerPort,
		HealthPath:      sv.HealthPath,
		Command:         cmd,
		Hostnames:       hosts,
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
		if provider.EnvironmentID != sv.EnvironmentID {
			return fmt.Errorf("%w: attachment %s crosses environments", ErrValidation, a.ID)
		}
		conn, err := c.connectionString(ctx, provider)
		if err != nil {
			return fmt.Errorf("attachment %s connection string: %w", a.ID, err)
		}
		env[a.EnvKey] = conn
	}
	return nil
}

func (c *Controller) connectionString(ctx context.Context, provider *store.Service) (string, error) {
	host := provider.Slug
	penv, err := c.envMap(ctx, provider.ID)
	if err != nil {
		return "", err
	}
	switch provider.Engine {
	case store.EnginePostgres, store.EnginePostgresql:
		user := orDef(penv["POSTGRES_USER"], "postgres")
		pass := penv["POSTGRES_PASSWORD"]
		db := orDef(penv["POSTGRES_DB"], user)
		return fmt.Sprintf("postgres://%s:%s@%s:%d/%s?sslmode=disable", user, pass, host, provider.ContainerPort, db), nil
	case store.EngineRedis:
		return fmt.Sprintf("redis://%s:%d", host, provider.ContainerPort), nil
	case store.EngineMySQL:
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

func (c *Controller) Attach(ctx context.Context, serviceID store.ServiceID, providerID store.ServiceID, envKey string) error {
	unlock := c.lockService(serviceID)
	defer unlock()
	if serviceID == providerID {
		return fmt.Errorf("%w: service cannot attach to itself", ErrValidation)
	}
	sv, err := c.st.GetService(ctx, serviceID)
	if err != nil {
		return fmt.Errorf("service: %w", err)
	}
	provider, err := c.st.GetService(ctx, providerID)
	if err != nil {
		return fmt.Errorf("provider: %w", err)
	}
	if sv.EnvironmentID != provider.EnvironmentID {
		return fmt.Errorf("%w: attachment must stay within an environment", ErrValidation)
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
		ID:         store.AttachmentID(NewID("att")),
		ServiceID:  serviceID,
		ProviderID: providerID,
		EnvKey:     envKey,
		CreatedAt:  time.Now().UTC(),
	}); err != nil {
		return err
	}
	return c.restartIfDeployedLocked(ctx, serviceID)
}

func (c *Controller) Detach(ctx context.Context, sid store.ServiceID, aid store.AttachmentID) error {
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

func (c *Controller) ListAttachments(ctx context.Context, sid store.ServiceID) ([]*store.Attachment, error) {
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

func (c *Controller) RestartForConfig(ctx context.Context, serviceID store.ServiceID) error {
	unlock := c.lockService(serviceID)
	defer unlock()
	return c.restartForConfigLocked(ctx, serviceID)
}

func (c *Controller) restartIfDeployedLocked(ctx context.Context, sid store.ServiceID) error {
	sv, err := c.st.GetService(ctx, sid)
	if err != nil {
		return err
	}
	if sv.DesiredReleaseID == "" && sv.ActiveReleaseID == "" {
		return nil
	}
	return c.restartForConfigLocked(ctx, sid)
}

func (c *Controller) restartForConfigLocked(ctx context.Context, sid store.ServiceID) error {
	sv, err := c.st.GetService(ctx, sid)
	if err != nil {
		return err
	}
	var rel *store.Release
	for _, rid := range []store.ReleaseID{sv.DesiredReleaseID, sv.ActiveReleaseID} {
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

func (c *Controller) Scale(ctx context.Context, serviceID store.ServiceID, replicas int) error {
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

func (c *Controller) Rollback(ctx context.Context, serviceID store.ServiceID, releaseID store.ReleaseID) error {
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

func (c *Controller) envVarsFromSnapshot(ctx context.Context, sid store.ServiceID, snapshot string) ([]*store.EnvVar, error) {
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
			ID:        store.EnvVarID(NewID("evv")),
			ServiceID: sid,
			Key:       k,
			Sealed:    sealed,
			Secret:    secretFlags[k],
			UpdatedAt: now,
		})
	}
	return vars, nil
}

func (c *Controller) ResolveIntent(ctx context.Context, serviceID store.ServiceID, releaseID store.ReleaseID) (backend.Intent, error) {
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

func (c *Controller) Destroy(ctx context.Context, serviceID store.ServiceID) error {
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

func (c *Controller) event(ctx context.Context, serviceID store.ServiceID, releaseID store.ReleaseID, kind store.EventKind, status store.EventStatus, msg string) {
	if err := c.st.CreateEvent(ctx, &store.DeployEvent{
		ID:        store.EventID(NewID("evt")),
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

func (c *Controller) BuildLogs() *LogBus { return c.buildLogs }

func (c *Controller) Store() store.Store { return c.st }

func (c *Controller) Backend() backend.Backend { return c.be }

type Loop struct {
	c        *Controller
	interval time.Duration
	stop     chan struct{}
	once     sync.Once
}

func NewLoop(c *Controller, interval time.Duration) *Loop {
	return &Loop{c: c, interval: interval, stop: make(chan struct{})}
}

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
