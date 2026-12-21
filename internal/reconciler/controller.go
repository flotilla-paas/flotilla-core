package reconciler

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/flotilla-paas/flotilla-core/internal/backend"
	"github.com/flotilla-paas/flotilla-core/internal/build"
	"github.com/flotilla-paas/flotilla-core/internal/certmanager"
	"github.com/flotilla-paas/flotilla-core/internal/crypto"
	"github.com/flotilla-paas/flotilla-core/internal/fleet"
	"github.com/flotilla-paas/flotilla-core/internal/lifecycle"
	"github.com/flotilla-paas/flotilla-core/internal/persistence"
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

	locksMu             sync.Mutex
	serviceLocks        map[store.ServiceID]*sync.Mutex
	projectLocks        map[store.ProjectID]*keyedLock
	environmentLocks    map[store.EnvironmentID]*keyedLock
	publicSuffix        string
	backupsDir          string
	publicAddress       string
	publicDomain        string
	certs               *certmanager.Manager
	localTest           bool
	localTLSCert        string
	localTLSKey         string
	systemCertMu        sync.Mutex
	systemCertRetry     map[string]systemCertRetryState
	systemRouteDirty    bool
	systemRouteAttempts int
	systemRouteNext     time.Time
	fleet               *fleet.ControlPlane
	nodeMu              sync.Mutex
}

type systemCertRetryState struct {
	attempts int
	next     time.Time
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

func (c *Controller) SetFleet(cp *fleet.ControlPlane) { c.fleet = cp }

type NodeUpdateInput struct {
	Draining       *bool
	ConnectionHint *string
}

func (c *Controller) ListNodes(ctx context.Context) ([]*store.Node, error) {
	nodes, err := c.st.ListNodes(ctx)
	if err != nil {
		return nil, err
	}
	if nodes == nil {
		nodes = []*store.Node{}
	}
	return nodes, nil
}

func (c *Controller) GetNode(ctx context.Context, id store.NodeID) (*store.Node, error) {
	return c.st.GetNode(ctx, id)
}

func validConnectionHint(hint string) error {
	if hint == "" {
		return nil
	}
	if len(hint) > 255 || strings.HasPrefix(hint, "-") || strings.ContainsAny(hint, "\r\n\t ") {
		return fmt.Errorf("%w: connection hint must be user@host[:port]", ErrValidation)
	}
	at := strings.LastIndex(hint, "@")
	if at <= 0 || at == len(hint)-1 {
		return fmt.Errorf("%w: connection hint must be user@host[:port]", ErrValidation)
	}
	user := hint[:at]
	hostport := hint[at+1:]
	if strings.HasPrefix(user, "-") || strings.HasPrefix(hostport, "-") {
		return fmt.Errorf("%w: connection hint must not begin with a hyphen", ErrValidation)
	}
	host := hostport
	if strings.Contains(hostport, ":") {
		h, p, err := net.SplitHostPort(hostport)
		if err != nil || h == "" || p == "" {
			return fmt.Errorf("%w: connection hint must be user@host[:port]", ErrValidation)
		}
		port, err := strconv.Atoi(p)
		if err != nil || port < 1 || port > 65535 {
			return fmt.Errorf("%w: connection hint port is invalid", ErrValidation)
		}
		host = h
	}
	if host == "" || strings.HasPrefix(host, "-") {
		return fmt.Errorf("%w: connection hint host is invalid", ErrValidation)
	}
	for i := 0; i < len(host); i++ {
		ch := host[i]
		if (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '.' || ch == '-' || ch == ':' || ch == '[' || ch == ']' {
			continue
		}
		return fmt.Errorf("%w: connection hint host is invalid", ErrValidation)
	}
	return nil
}

func (c *Controller) UpdateNode(ctx context.Context, id store.NodeID, in NodeUpdateInput) (*store.Node, error) {
	c.nodeMu.Lock()
	defer c.nodeMu.Unlock()
	node, err := c.st.GetNode(ctx, id)
	if err != nil {
		return nil, err
	}
	if in.Draining != nil {
		if node.IsLocal && *in.Draining {
			return nil, fmt.Errorf("%w: local control-plane node cannot be drained", ErrValidation)
		}
		node.Draining = *in.Draining
	}
	if in.ConnectionHint != nil {
		hint := strings.TrimSpace(*in.ConnectionHint)
		if err := validConnectionHint(hint); err != nil {
			return nil, err
		}
		node.ConnectionHint = hint
	}
	if err := c.st.UpdateNodeSettings(ctx, id, node.Draining, node.ConnectionHint); err != nil {
		return nil, err
	}
	return node, nil
}

func (c *Controller) DeleteNode(ctx context.Context, id store.NodeID) error {
	c.nodeMu.Lock()
	defer c.nodeMu.Unlock()
	node, err := c.st.GetNode(ctx, id)
	if err != nil {
		return err
	}
	if node.IsLocal {
		return fmt.Errorf("%w: local control-plane node cannot be removed", ErrValidation)
	}
	services, err := c.st.ListAllServices(ctx)
	if err != nil {
		return err
	}
	for _, sv := range services {
		if sv.NodeID == id {
			return fmt.Errorf("%w: node %s still hosts service %s", ErrConflict, id, sv.ID)
		}
	}
	if c.fleet != nil {
		c.fleet.Hub().Disconnect(id)
	}
	return c.st.DeleteNode(ctx, id)
}

func (c *Controller) CreateNodeEnrollmentKey(ctx context.Context, ttl time.Duration) (string, string, *store.NodeEnrollmentKey, error) {
	if c.fleet == nil {
		return "", "", nil, fmt.Errorf("%w: agent listener is not configured", ErrValidation)
	}
	key, rec, err := c.fleet.NewEnrollmentKey(ctx, ttl)
	if err != nil {
		return "", "", nil, err
	}
	return key, c.fleet.EnrollmentCommand(key), rec, nil
}

func (c *Controller) placeNode(ctx context.Context, explicit store.NodeID) (store.NodeID, error) {
	c.nodeMu.Lock()
	defer c.nodeMu.Unlock()
	return c.placeNodeLocked(ctx, explicit)
}

func (c *Controller) placeNodeLocked(ctx context.Context, explicit store.NodeID) (store.NodeID, error) {
	if explicit != "" {
		node, err := c.st.GetNode(ctx, explicit)
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				return "", fmt.Errorf("%w: node %s not found", ErrValidation, explicit)
			}
			return "", err
		}
		if node.Draining {
			return "", fmt.Errorf("%w: node %s is draining", ErrValidation, explicit)
		}
		if node.Status != store.NodeStatusOnline {
			return "", fmt.Errorf("%w: node %s is not online", ErrValidation, explicit)
		}
		return node.ID, nil
	}
	nodes, err := c.st.ListNodes(ctx)
	if err != nil {
		return "", err
	}
	services, err := c.st.ListAllServices(ctx)
	if err != nil {
		return "", err
	}
	counts := map[store.NodeID]int{}
	for _, sv := range services {
		counts[sv.NodeID]++
	}
	var candidates []*store.Node
	for _, node := range nodes {
		if node.Status != store.NodeStatusOnline || node.Draining {
			continue
		}
		candidates = append(candidates, node)
	}
	if len(candidates) == 0 {
		return "", fmt.Errorf("%w: no eligible online nodes", ErrValidation)
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		ci, cj := counts[candidates[i].ID], counts[candidates[j].ID]
		if ci != cj {
			return ci < cj
		}
		if candidates[i].IsLocal != candidates[j].IsLocal {
			return !candidates[i].IsLocal
		}
		if !candidates[i].CreatedAt.Equal(candidates[j].CreatedAt) {
			return candidates[i].CreatedAt.Before(candidates[j].CreatedAt)
		}
		return candidates[i].ID < candidates[j].ID
	})
	return candidates[0].ID, nil
}

func (c *Controller) SetBackupsDir(dir string) { c.backupsDir = dir }

func (c *Controller) BackupsDir() string { return c.backupsDir }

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
		if err := c.destroyForDeletion(ctx, sv); err != nil && !errors.Is(err, store.ErrNotFound) {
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

func (c *Controller) destroyForDeletion(ctx context.Context, sv *store.Service) error {
	op, err := c.StartDestroy(ctx, sv.ID, sv.Type == store.TypeDatabase)
	if err != nil {
		return err
	}
	_, err = c.WaitOperation(context.Background(), op.ID)
	return err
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
	DataPath      string
	NodeID        store.NodeID
}

func (c *Controller) CreateService(ctx context.Context, in CreateServiceInput) (*store.Service, error) {
	sv, _, err := c.CreateServiceWithSecret(ctx, in)
	return sv, err
}

func (c *Controller) CreateServiceWithSecret(ctx context.Context, in CreateServiceInput) (*store.Service, string, error) {
	var env *store.Environment
	var err error
	if in.EnvironmentID == "" {
		if in.ProjectID == "" {
			return nil, "", fmt.Errorf("%w: environment is required", ErrValidation)
		}
		found, err := c.st.GetEnvironmentBySlug(ctx, in.ProjectID, "production")
		if err != nil {
			return nil, "", fmt.Errorf("environment: %w", err)
		}
		env = found
		in.EnvironmentID = env.ID
	} else {
		found, err := c.st.GetEnvironment(ctx, in.EnvironmentID)
		if err != nil {
			return nil, "", fmt.Errorf("environment: %w", err)
		}
		env = found
	}
	unlockProject := c.lockProject(env.ProjectID)
	defer unlockProject()
	unlock := c.lockEnvironment(env.ID)
	defer unlock()
	env, err = c.st.GetEnvironment(ctx, env.ID)
	if err != nil {
		return nil, "", fmt.Errorf("environment: %w", err)
	}
	if in.ProjectID == "" {
		in.ProjectID = env.ProjectID
	}
	if env.ProjectID != in.ProjectID {
		return nil, "", fmt.Errorf("%w: environment does not belong to project", ErrValidation)
	}
	if _, err := c.st.GetProject(ctx, in.ProjectID); err != nil {
		return nil, "", fmt.Errorf("project: %w", err)
	}
	slug := Slugify(in.Name)
	if err := validateSlug(slug); err != nil {
		return nil, "", fmt.Errorf("%w: invalid service name", ErrValidation)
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
		return nil, "", fmt.Errorf("%w: replicas must be >= 1", ErrValidation)
	}
	if in.Replicas == 0 {
		in.Replicas = 1
	}
	if err := validateServiceFields(in.Type, in.Source, in.Image, in.RepoURL, in.ContainerPort, in.HealthPath, in.Replicas); err != nil {
		return nil, "", err
	}
	if err := validatePersistence(in.Engine, &in.DataPath); err != nil {
		return nil, "", err
	}
	if in.Source == store.SourceGit {
		if in.NodeID != "" && in.NodeID != store.LocalNodeID {
			return nil, "", fmt.Errorf("%w: git-source builds are only supported on the control-plane node in v1.1", ErrValidation)
		}
		in.NodeID = store.LocalNodeID
	}
	c.nodeMu.Lock()
	nodeID, err := c.placeNodeLocked(ctx, in.NodeID)
	if err != nil {
		c.nodeMu.Unlock()
		return nil, "", err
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
		DataPath:      in.DataPath,
		NodeID:        nodeID,
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	if err := c.st.CreateService(ctx, sv); err != nil {
		c.nodeMu.Unlock()
		return nil, "", err
	}
	c.nodeMu.Unlock()
	if _, err := c.EnsureDomain(ctx, sv); err != nil {
		if derr := c.st.DeleteService(ctx, sv.ID); derr != nil {
			c.logf("rollback service %s: %v", sv.ID, derr)
		}
		return nil, "", err
	}
	secret := ""
	if c.sealer != nil {
		var err error
		_, secret, err = c.createWebhookConfigLocked(ctx, sv, desiredWebhookRef(sv.GitRef, nil))
		if err != nil {
			if derr := c.st.DeleteService(ctx, sv.ID); derr != nil {
				c.logf("rollback service %s: %v", sv.ID, derr)
			}
			return nil, "", err
		}
	}
	return sv, secret, nil
}

func validatePersistence(engine store.EngineType, dataPath *string) error {
	if !persistence.ValidEngine(engine) {
		return fmt.Errorf("%w: unsupported engine %q", ErrValidation, engine)
	}
	if dataPath != nil {
		normalized, err := persistence.NormalizeDataPath(*dataPath)
		if err != nil {
			return fmt.Errorf("%w: %v", ErrValidation, err)
		}
		*dataPath = normalized
	}
	return nil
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

type UpdateSpecInput struct {
	Image         *string
	RepoURL       *string
	GitRef        *string
	BuildPath     *string
	StartCmd      *string
	ContainerPort *int
	HealthPath    *string
	Engine        *store.EngineType
	DataPath      *string
	NodeID        *store.NodeID
}

func (c *Controller) ensureNoActiveOperation(ctx context.Context, serviceID store.ServiceID) error {
	ops, err := c.st.ListOperations(ctx, store.OperationFilter{ServiceID: serviceID})
	if err != nil {
		return err
	}
	for _, op := range ops {
		if operationStatusActive(op.Status) {
			return lifecycle.ErrOperationInProgress
		}
	}
	return nil
}

func (c *Controller) validateAttachmentLocality(ctx context.Context, sv *store.Service, target store.NodeID) error {
	services, err := c.st.ListAllServices(ctx)
	if err != nil {
		return err
	}
	byID := map[store.ServiceID]*store.Service{}
	for _, candidate := range services {
		byID[candidate.ID] = candidate
	}
	for _, candidate := range services {
		atts, err := c.st.ListAttachments(ctx, candidate.ID)
		if err != nil {
			return err
		}
		for _, att := range atts {
			if att.ServiceID != sv.ID && att.ProviderID != sv.ID {
				continue
			}
			consumer := byID[att.ServiceID]
			provider := byID[att.ProviderID]
			if consumer == nil || provider == nil {
				continue
			}
			consumerNode := consumer.NodeID
			if consumer.ID == sv.ID {
				consumerNode = target
			}
			providerNode := provider.NodeID
			if provider.ID == sv.ID {
				providerNode = target
			}
			if consumerNode != providerNode {
				return fmt.Errorf("%w: attachment %s requires both services on the same node", ErrValidation, att.ID)
			}
		}
	}
	return nil
}

func (c *Controller) UpdateServiceSpec(ctx context.Context, serviceID store.ServiceID, in UpdateSpecInput) (*store.Service, error) {
	unlock := c.lockService(serviceID)
	sv, err := c.st.GetService(ctx, serviceID)
	if err != nil {
		unlock()
		return nil, err
	}
	if sv.ActiveReleaseID != "" {
		if err := c.ensureNoActiveOperation(ctx, serviceID); err != nil {
			unlock()
			return nil, err
		}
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
	if in.Engine != nil {
		sv.Engine = *in.Engine
	}
	if in.DataPath != nil {
		sv.DataPath = *in.DataPath
	}
	if in.NodeID != nil {
		target := *in.NodeID
		if sv.Source == store.SourceGit && target != "" && target != store.LocalNodeID {
			unlock()
			return nil, fmt.Errorf("%w: git-source builds are only supported on the control-plane node in v1.1", ErrValidation)
		}
		nodeID, err := c.placeNode(ctx, target)
		if err != nil {
			unlock()
			return nil, err
		}
		if nodeID != sv.NodeID {
			if sv.ActiveReleaseID != "" {
				current, gerr := c.st.GetNode(ctx, sv.NodeID)
				if gerr != nil {
					unlock()
					return nil, gerr
				}
				if current.Status != store.NodeStatusOffline {
					unlock()
					return nil, fmt.Errorf("%w: cannot change placement of a service with an active release unless the current node is offline", ErrValidation)
				}
			}
			if err := c.validateAttachmentLocality(ctx, sv, nodeID); err != nil {
				unlock()
				return nil, err
			}
			sv.NodeID = nodeID
		}
	}
	if err := validateServiceFields(sv.Type, sv.Source, sv.Image, sv.RepoURL, sv.ContainerPort, sv.HealthPath, sv.Replicas); err != nil {
		unlock()
		return nil, err
	}
	if err := validatePersistence(sv.Engine, &sv.DataPath); err != nil {
		unlock()
		return nil, err
	}
	if in.GitRef != nil {
		if err := c.st.UpdateServiceWithWebhookRef(ctx, sv, configuredWebhookRef(sv.GitRef)); err != nil {
			unlock()
			return nil, err
		}
	} else if err := c.st.UpdateService(ctx, sv); err != nil {
		unlock()
		return nil, err
	}
	if sv.ActiveReleaseID != "" {
		op, oerr := c.startRestartLocked(ctx, sv)
		unlock()
		if oerr != nil {
			return nil, oerr
		}
		if werr := c.waitConfigOperation(ctx, op); werr != nil {
			return nil, werr
		}
		return c.st.GetService(ctx, serviceID)
	}
	unlock()
	return sv, nil
}

func (c *Controller) EnsureDomain(ctx context.Context, s *store.Service) (*store.Domain, error) {
	domains, err := c.st.ListDomains(ctx, s.ID)
	if err != nil {
		return nil, err
	}
	p, err := c.st.GetProject(ctx, s.ProjectID)
	if err != nil {
		return nil, err
	}
	e, err := c.st.GetEnvironment(ctx, s.EnvironmentID)
	if err != nil {
		return nil, err
	}
	expectedHost := c.managedHostname(s, e, p)
	for _, d := range domains {
		if isManagedDomain(d) {
			oldHost := d.Hostname
			changed := d.Type != store.DomainManaged || !d.Managed || d.Status != store.DomainActive || d.UpdatedAt.IsZero()
			if !strings.EqualFold(oldHost, expectedHost) {
				d.Hostname = expectedHost
				changed = true
			}
			targetBefore, instructionsBefore := d.DNSVerificationTarget, d.DNSInstructions
			c.applyDNSTarget(d)
			if d.DNSVerificationTarget != targetBefore || d.DNSInstructions != instructionsBefore {
				changed = true
			}
			if changed {
				d.Managed = true
				d.Type = store.DomainManaged
				d.Status = store.DomainActive
				if d.CertificateStatus == "" {
					d.CertificateStatus = store.CertificatePending
				}
				if d.UpdatedAt.IsZero() {
					d.UpdatedAt = time.Now().UTC()
				}
				if err := c.st.UpdateDomain(ctx, d); err != nil {
					return nil, err
				}
				if !strings.EqualFold(oldHost, expectedHost) && c.certs != nil {
					if err := c.certs.Remove(oldHost); err != nil {
						return nil, err
					}
				}
			}
			return d, nil
		}
	}
	host := expectedHost
	if c.ingress != nil {
		sub := host
		if strings.HasSuffix(host, "."+c.publicSuffix) {
			sub = strings.TrimSuffix(host, "."+c.publicSuffix)
		}
		allocated, err := c.ingress.AllocateHostname(ctx, sub)
		if err != nil {
			return nil, fmt.Errorf("allocate hostname: %w", err)
		}
		host = allocated
	}
	now := time.Now().UTC()
	d := &store.Domain{
		ID:                store.DomainID(NewID("dom")),
		ServiceID:         s.ID,
		Hostname:          host,
		Managed:           true,
		Type:              store.DomainManaged,
		Status:            store.DomainActive,
		CertificateStatus: store.CertificatePending,
		CreatedAt:         now,
		UpdatedAt:         now,
	}
	c.applyDNSTarget(d)
	if err := c.st.CreateDomain(ctx, d); err != nil {
		return nil, err
	}
	return d, nil
}

func (c *Controller) managedHostname(s *store.Service, e *store.Environment, p *store.Project) string {
	return ManagedHostname(s.Slug, e.Slug, p.Slug, c.publicSuffix)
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
	return c.SetEnvValues(ctx, serviceID, []EnvValue{{Key: key, Value: value, Secret: secret}})
}

type EnvValue struct {
	Key    string
	Value  string
	Secret bool
}

func (c *Controller) SetEnvValues(ctx context.Context, serviceID store.ServiceID, entries []EnvValue) error {
	unlock := c.lockService(serviceID)
	if _, err := c.st.GetService(ctx, serviceID); err != nil {
		unlock()
		return err
	}
	prepared := make([]*store.EnvVar, 0, len(entries))
	for _, entry := range entries {
		if strings.TrimSpace(entry.Key) == "" || strings.ContainsAny(entry.Key, "= \t\r\n") {
			unlock()
			return fmt.Errorf("%w: invalid env key", ErrValidation)
		}
		sealed, err := c.sealer.Seal(entry.Value)
		if err != nil {
			unlock()
			return err
		}
		prepared = append(prepared, &store.EnvVar{
			ID:        store.EnvVarID(NewID("evv")),
			ServiceID: serviceID,
			Key:       entry.Key,
			Sealed:    sealed,
			Secret:    entry.Secret,
			UpdatedAt: time.Now().UTC(),
		})
	}
	if err := c.ensureNoActiveOperation(ctx, serviceID); err != nil {
		unlock()
		return err
	}
	for _, ev := range prepared {
		if err := c.st.UpsertEnvVar(ctx, ev); err != nil {
			unlock()
			return err
		}
	}
	sv, err := c.st.GetService(ctx, serviceID)
	if err != nil {
		unlock()
		return err
	}
	op, err := c.startRestartLocked(ctx, sv)
	unlock()
	if err != nil {
		return err
	}
	return c.waitConfigOperation(ctx, op)
}

func (c *Controller) DeleteEnv(ctx context.Context, sid store.ServiceID, key string, restart bool) error {
	unlock := c.lockService(sid)
	if _, err := c.st.GetService(ctx, sid); err != nil {
		unlock()
		return err
	}
	if err := c.ensureNoActiveOperation(ctx, sid); err != nil {
		unlock()
		return err
	}
	if err := c.st.DeleteEnvVar(ctx, sid, key); err != nil {
		unlock()
		return err
	}
	sv, err := c.st.GetService(ctx, sid)
	if err != nil {
		unlock()
		return err
	}
	op, err := c.startRestartLocked(ctx, sv)
	unlock()
	if err != nil {
		return err
	}
	return c.waitConfigOperation(ctx, op)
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
	op, rel, err := c.StartDeploy(ctx, serviceID, "")
	if err != nil {
		return rel, err
	}
	final, werr := c.WaitOperation(context.Background(), op.ID)
	if rel != nil {
		if cur, gerr := c.st.GetRelease(context.Background(), rel.ID); gerr == nil {
			rel = cur
		}
	}
	if werr != nil {
		return rel, werr
	}
	if final.Status != lifecycle.OperationSucceeded {
		return rel, fmt.Errorf("deploy %s", final.Status)
	}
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
	return c.sealJSON(m)
}

func (c *Controller) sealJSON(v any) (string, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	return c.sealer.Seal(string(raw))
}

func (c *Controller) openJSON(snap string, v any) error {
	if snap == "" {
		return nil
	}
	pt, err := c.sealer.Open(snap)
	if err != nil {
		return err
	}
	return json.Unmarshal([]byte(pt), v)
}

func (c *Controller) envFromSnapshot(snap string) (map[string]string, error) {
	if snap == "" {
		return map[string]string{}, nil
	}
	m := map[string]string{}
	if err := c.openJSON(snap, &m); err != nil {
		return nil, err
	}
	return m, nil
}

type snapshotAttachment struct {
	ID         store.AttachmentID `json:"id,omitempty"`
	ProviderID store.ServiceID    `json:"provider_id"`
	EnvKey     string             `json:"env_key"`
	Value      string             `json:"value"`
}

func (c *Controller) snapshotAttachments(ctx context.Context, sv *store.Service) (string, []store.ReleaseAttachment, error) {
	atts, err := c.st.ListAttachments(ctx, sv.ID)
	if err != nil {
		return "", nil, err
	}
	snaps := make([]snapshotAttachment, 0, len(atts))
	meta := make([]store.ReleaseAttachment, 0, len(atts))
	for _, a := range atts {
		provider, err := c.st.GetService(ctx, a.ProviderID)
		if err != nil {
			return "", nil, fmt.Errorf("attachment %s provider: %w", a.ID, err)
		}
		if provider.EnvironmentID != sv.EnvironmentID {
			return "", nil, fmt.Errorf("%w: attachment %s crosses environments", ErrValidation, a.ID)
		}
		conn, err := c.connectionString(ctx, provider)
		if err != nil {
			return "", nil, fmt.Errorf("attachment %s connection string: %w", a.ID, err)
		}
		snaps = append(snaps, snapshotAttachment{ID: a.ID, ProviderID: a.ProviderID, EnvKey: a.EnvKey, Value: conn})
		meta = append(meta, store.ReleaseAttachment{ID: a.ID, ProviderID: a.ProviderID, EnvKey: a.EnvKey})
	}
	sealed, err := c.sealJSON(snaps)
	if err != nil {
		return "", nil, err
	}
	return sealed, meta, nil
}

func (c *Controller) attachmentSnapshotList(rel *store.Release) ([]snapshotAttachment, error) {
	var snaps []snapshotAttachment
	if rel.AttachmentsSnapshot == "" {
		return nil, nil
	}
	if err := c.openJSON(rel.AttachmentsSnapshot, &snaps); err != nil {
		return nil, err
	}
	return snaps, nil
}

func (c *Controller) applySnapshotAttachments(ctx context.Context, sv *store.Service, rel *store.Release, env map[string]string) error {
	if rel.AttachmentsSnapshot == "" {
		return c.applyAttachments(ctx, sv, env)
	}
	snaps, err := c.attachmentSnapshotList(rel)
	if err != nil {
		return err
	}
	for _, a := range snaps {
		env[a.EnvKey] = a.Value
	}
	return nil
}

func (c *Controller) resolveImageDigest(ctx context.Context, rel *store.Release) {
	if rel.ImageDigest != "" || rel.Source != store.SourceImage || rel.Image == "" || c.be == nil {
		return
	}
	type imageDigester interface {
		ImageDigest(context.Context, string) (string, error)
	}
	if resolver, ok := c.be.(imageDigester); ok {
		if digest, err := resolver.ImageDigest(ctx, rel.Image); err == nil {
			rel.ImageDigest = digest
		}
	}
}

func (c *Controller) captureReleaseSnapshot(ctx context.Context, sv *store.Service, rel *store.Release) error {
	rel.RepoURL = sv.RepoURL
	rel.GitRef = sv.GitRef
	rel.BuildPath = sv.BuildPath
	rel.StartCmd = sv.StartCmd
	rel.ContainerPort = sv.ContainerPort
	rel.HealthPath = sv.HealthPath
	rel.Replicas = sv.Replicas
	rel.Engine = sv.Engine
	rel.DataPath = sv.DataPath
	if rel.Source == "" {
		rel.Source = sv.Source
	}
	if rel.Image == "" {
		rel.Image = sv.Image
	}
	sealedEnv, err := c.sealedEnvSnapshot(ctx, sv.ID)
	if err != nil {
		return err
	}
	sealedAtts, meta, err := c.snapshotAttachments(ctx, sv)
	if err != nil {
		return err
	}
	rel.EnvSnapshot = sealedEnv
	rel.AttachmentsSnapshot = sealedAtts
	rel.Attachments = meta
	c.resolveImageDigest(ctx, rel)
	return nil
}

func (c *Controller) copyRelease(base *store.Release) *store.Release {
	next := *base
	next.ID = store.ReleaseID(NewID("rel"))
	next.Status = store.ReleaseBuilt
	next.Message = ""
	next.RollbackOf = ""
	next.CreatedAt = time.Now().UTC()
	if base.Attachments != nil {
		next.Attachments = append([]store.ReleaseAttachment(nil), base.Attachments...)
	}
	return &next
}

func (c *Controller) prepareConfigRelease(ctx context.Context, sv *store.Service, base *store.Release) (*store.Release, error) {
	rel := &store.Release{
		ID:          store.ReleaseID(NewID("rel")),
		ServiceID:   sv.ID,
		Image:       base.Image,
		ImageDigest: base.ImageDigest,
		Source:      base.Source,
		GitCommit:   base.GitCommit,
		Status:      store.ReleaseBuilt,
		CreatedAt:   time.Now().UTC(),
	}
	if sv.Source == store.SourceImage && sv.Image != "" {
		if sv.Image != base.Image {
			rel.ImageDigest = ""
		}
		rel.Image = sv.Image
		rel.Source = store.SourceImage
	}
	if err := c.captureReleaseSnapshot(ctx, sv, rel); err != nil {
		return nil, err
	}
	return rel, nil
}

func (c *Controller) startRestartLocked(ctx context.Context, sv *store.Service) (*store.Operation, error) {
	if sv.ActiveReleaseID == "" {
		return nil, nil
	}
	base, err := c.st.GetRelease(ctx, sv.ActiveReleaseID)
	if err != nil {
		return nil, err
	}
	rel, err := c.prepareConfigRelease(ctx, sv, base)
	if err != nil {
		return nil, err
	}
	state, err := c.lifecycleState(ctx, sv, nil)
	if err != nil {
		return nil, err
	}
	opID := lifecycle.OperationID(NewID("op"))
	event := lifecycle.Event{
		Kind:        lifecycle.EventRestart,
		OperationID: opID,
		Stage:       lifecycle.StageQueued,
		Release:     lifecycle.ReleaseID(rel.ID),
		Replicas:    sv.Replicas,
	}
	next, _, err := lifecycle.Transition(state, event)
	if err != nil {
		return nil, err
	}
	if err := c.st.CreateRelease(ctx, rel); err != nil {
		return nil, err
	}
	op, err := c.createOperationFromState(ctx, sv, next.Operation, OperationOptions{}, lifecycle.EventRestart, "config change queued")
	if err != nil {
		return nil, err
	}
	if err := c.st.SetDesiredRelease(ctx, sv, rel); err != nil {
		c.Logf("set desired release %s failed: %v", rel.ID, err)
	}
	go c.executeOperation(op.ID)
	return op, nil
}

func (c *Controller) waitConfigOperation(ctx context.Context, op *store.Operation) error {
	if op == nil {
		return nil
	}
	_, err := c.WaitOperation(ctx, op.ID)
	return err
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
	startCmd := sv.StartCmd
	if rel.StartCmd != "" || rel.ContainerPort > 0 {
		startCmd = rel.StartCmd
	}
	port := sv.ContainerPort
	if rel.ContainerPort > 0 {
		port = rel.ContainerPort
	}
	healthPath := sv.HealthPath
	if rel.HealthPath != "" {
		healthPath = rel.HealthPath
	}
	replicas := sv.Replicas
	if rel.Replicas > 0 {
		replicas = rel.Replicas
	}
	image := rel.Image
	if image == "" {
		image = sv.Image
	}
	var cmd []string
	if startCmd != "" && rel.Source == store.SourceImage {
		parsed, err := parseImageStartCmd(startCmd)
		if err != nil {
			return backend.Intent{}, fmt.Errorf("%w: start_cmd: %v", ErrValidation, err)
		}
		cmd = parsed
	}
	engine := rel.Engine
	if engine == "" {
		engine = sv.Engine
	}
	dataPath := rel.DataPath
	if dataPath == "" {
		dataPath = sv.DataPath
	}
	resolvedDataPath, err := persistence.ResolveDataPath(sv.Type, engine, image, dataPath)
	if err != nil {
		return backend.Intent{}, fmt.Errorf("%w: %v", ErrValidation, err)
	}
	return backend.Intent{
		ServiceID:       sv.ID,
		ProjectID:       sv.ProjectID,
		EnvironmentID:   sv.EnvironmentID,
		NodeID:          sv.NodeID,
		ServiceSlug:     sv.Slug,
		ProjectSlug:     p.Slug,
		EnvironmentSlug: environment.Slug,
		ReleaseID:       rel.ID,
		Image:           image,
		ImageDigest:     rel.ImageDigest,
		Replicas:        replicas,
		Env:             env,
		Network:         environment.Network,
		ContainerPort:   port,
		HealthPath:      healthPath,
		DataPath:        resolvedDataPath,
		Command:         cmd,
		Hostnames:       hosts,
	}, nil
}

func (c *Controller) convergeRelease(ctx context.Context, sv *store.Service, rel *store.Release, env map[string]string) (backend.ServiceState, error) {
	if _, err := c.EnsureDomain(ctx, sv); err != nil {
		return backend.ServiceState{}, err
	}
	envCopy := make(map[string]string, len(env))
	for k, v := range env {
		envCopy[k] = v
	}
	if err := c.applySnapshotAttachments(ctx, sv, rel, envCopy); err != nil {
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
	env, err := c.envFromSnapshot(rel.EnvSnapshot)
	if err != nil {
		return err
	}
	if rel.EnvSnapshot == "" {
		env, err = c.envMap(ctx, sv.ID)
		if err != nil {
			return err
		}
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
	case store.EngineMySQL, store.EngineMariaDB:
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
	if serviceID == providerID {
		unlock()
		return fmt.Errorf("%w: service cannot attach to itself", ErrValidation)
	}
	sv, err := c.st.GetService(ctx, serviceID)
	if err != nil {
		unlock()
		return fmt.Errorf("service: %w", err)
	}
	provider, err := c.st.GetService(ctx, providerID)
	if err != nil {
		unlock()
		return fmt.Errorf("provider: %w", err)
	}
	if sv.EnvironmentID != provider.EnvironmentID {
		unlock()
		return fmt.Errorf("%w: attachment must stay within an environment", ErrValidation)
	}
	if sv.NodeID != provider.NodeID {
		unlock()
		return fmt.Errorf("%w: attachment requires services on the same node", ErrValidation)
	}
	if strings.TrimSpace(envKey) == "" || strings.ContainsAny(envKey, "= \t\r\n") {
		unlock()
		return fmt.Errorf("%w: invalid env_key", ErrValidation)
	}
	existing, err := c.st.ListAttachments(ctx, serviceID)
	if err != nil {
		unlock()
		return err
	}
	for _, a := range existing {
		if a.ProviderID == providerID && a.EnvKey == envKey {
			unlock()
			return fmt.Errorf("%w: attachment already exists", ErrValidation)
		}
	}
	if err := c.ensureNoActiveOperation(ctx, serviceID); err != nil {
		unlock()
		return err
	}
	if err := c.st.CreateAttachment(ctx, &store.Attachment{
		ID:         store.AttachmentID(NewID("att")),
		ServiceID:  serviceID,
		ProviderID: providerID,
		EnvKey:     envKey,
		CreatedAt:  time.Now().UTC(),
	}); err != nil {
		unlock()
		return err
	}
	op, err := c.startRestartLocked(ctx, sv)
	unlock()
	if err != nil {
		return err
	}
	return c.waitConfigOperation(ctx, op)
}

func (c *Controller) Detach(ctx context.Context, sid store.ServiceID, aid store.AttachmentID) error {
	unlock := c.lockService(sid)
	sv, err := c.st.GetService(ctx, sid)
	if err != nil {
		unlock()
		return err
	}
	atts, err := c.st.ListAttachments(ctx, sid)
	if err != nil {
		unlock()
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
		unlock()
		return store.ErrNotFound
	}
	if err := c.ensureNoActiveOperation(ctx, sid); err != nil {
		unlock()
		return err
	}
	if err := c.st.DeleteAttachment(ctx, aid); err != nil {
		unlock()
		return err
	}
	op, err := c.startRestartLocked(ctx, sv)
	unlock()
	if err != nil {
		return err
	}
	return c.waitConfigOperation(ctx, op)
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
	sv, err := c.st.GetService(ctx, serviceID)
	if err != nil {
		unlock()
		return err
	}
	op, err := c.startRestartLocked(ctx, sv)
	unlock()
	if err != nil {
		return err
	}
	return c.waitConfigOperation(ctx, op)
}

func (c *Controller) Scale(ctx context.Context, serviceID store.ServiceID, replicas int) error {
	op, err := c.StartScale(ctx, serviceID, replicas)
	if err != nil {
		return err
	}
	_, err = c.WaitOperation(context.Background(), op.ID)
	return err
}

func (c *Controller) Rollback(ctx context.Context, serviceID store.ServiceID, releaseID store.ReleaseID) error {
	op, err := c.StartRollback(ctx, serviceID, releaseID)
	if err != nil {
		return err
	}
	_, err = c.WaitOperation(context.Background(), op.ID)
	return err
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

func (c *Controller) commitReleaseSnapshot(ctx context.Context, sv *store.Service, rel *store.Release) error {
	vars, err := c.envVarsFromSnapshot(ctx, sv.ID, rel.EnvSnapshot)
	if err != nil {
		return err
	}
	if rel.AttachmentsSnapshot == "" {
		return c.st.CommitRollback(ctx, sv, rel, vars)
	}
	snaps, err := c.attachmentSnapshotList(rel)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	atts := make([]*store.Attachment, 0, len(snaps))
	for _, snap := range snaps {
		attID := snap.ID
		if attID == "" {
			attID = store.AttachmentID(NewID("att"))
		}
		atts = append(atts, &store.Attachment{
			ID:         attID,
			ServiceID:  sv.ID,
			ProviderID: snap.ProviderID,
			EnvKey:     snap.EnvKey,
			CreatedAt:  now,
		})
	}
	type snapshotRollbackStore interface {
		CommitRollbackSnapshot(context.Context, *store.Service, *store.Release, []*store.EnvVar, []*store.Attachment) error
	}
	if snapshotStore, ok := c.st.(snapshotRollbackStore); ok {
		return snapshotStore.CommitRollbackSnapshot(ctx, sv, rel, vars, atts)
	}
	return c.st.CommitRollback(ctx, sv, rel, vars)
}

func (c *Controller) markReleaseInactive(ctx context.Context, id store.ReleaseID, message string) {
	if id == "" {
		return
	}
	rel, err := c.st.GetRelease(ctx, id)
	if err != nil {
		return
	}
	if rel.Status == store.ReleaseActive {
		return
	}
	rel.Status = store.ReleaseInactive
	rel.Message = message
	if err := c.st.UpdateRelease(ctx, rel); err != nil {
		c.logf("mark release %s inactive: %v", id, err)
	}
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
	if rel.EnvSnapshot == "" {
		env, err = c.envMap(ctx, sv.ID)
		if err != nil {
			return backend.Intent{}, err
		}
	}
	if err := c.applySnapshotAttachments(ctx, sv, rel, env); err != nil {
		return backend.Intent{}, err
	}
	return c.buildIntent(ctx, sv, rel, env)
}

func (c *Controller) Destroy(ctx context.Context, serviceID store.ServiceID) error {
	op, err := c.StartDestroy(ctx, serviceID, false)
	if err != nil {
		return err
	}
	_, err = c.WaitOperation(context.Background(), op.ID)
	return err
}

func (c *Controller) RecoverInterrupted(ctx context.Context) error {
	if err := c.recoverOperations(ctx); err != nil {
		return err
	}
	svcs, err := c.st.ListAllServices(ctx)
	if err != nil {
		return err
	}
	sort.Slice(svcs, func(i, j int) bool { return svcs[i].ID < svcs[j].ID })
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
		if c.sealer != nil {
			if _, _, werr := c.ensureWebhookConfigLocked(ctx, sv, nil); werr != nil {
				unlock()
				return werr
			}
		}
		if sv.DesiredReleaseID != "" {
			if rel, rerr := c.st.GetRelease(ctx, sv.DesiredReleaseID); rerr == nil && rel.Status == store.ReleaseFailed {
				c.clearFailedRelease(ctx, sv, rel)
			}
		}
		fresh, ferr := c.st.GetService(ctx, sv.ID)
		if ferr != nil {
			unlock()
			if errors.Is(ferr, store.ErrNotFound) {
				continue
			}
			return ferr
		}
		if fresh.ActiveReleaseID != "" {
			if rel, rerr := c.st.GetRelease(ctx, fresh.ActiveReleaseID); rerr == nil && rel.Status != store.ReleaseFailed && rel.Status != store.ReleasePending && rel.Status != store.ReleaseBuilding {
				if cerr := c.reconcileService(ctx, fresh, rel); cerr != nil {
					c.logf("recover reconcile service %s release %s: %v", fresh.ID, rel.ID, cerr)
				}
			}
		}
		unlock()
		c.promotePendingWebhook(ctx, snap.ID)
	}
	return nil
}

func (c *Controller) recoverOperations(ctx context.Context) error {
	active, err := c.st.ListOperations(ctx, store.OperationFilter{Status: lifecycle.OperationPending})
	if err != nil {
		return err
	}
	running, err := c.st.ListOperations(ctx, store.OperationFilter{Status: lifecycle.OperationRunning})
	if err != nil {
		return err
	}
	ops := append(active, running...)
	for _, candidate := range ops {
		unlock := c.lockService(candidate.ServiceID)
		op, gerr := c.st.GetOperation(ctx, candidate.ID)
		if gerr != nil {
			unlock()
			if errors.Is(gerr, store.ErrNotFound) {
				continue
			}
			return gerr
		}
		if !operationStatusActive(op.Status) {
			unlock()
			continue
		}
		if op.Status == lifecycle.OperationPending {
			_, perr := c.st.GetPendingWebhookDeployByOperation(ctx, op.ID)
			if perr == nil {
				unlock()
				continue
			}
			if !errors.Is(perr, store.ErrNotFound) {
				unlock()
				return perr
			}
		}
		sv, serr := c.st.GetService(ctx, op.ServiceID)
		var state lifecycle.State
		if serr != nil {
			if !errors.Is(serr, store.ErrNotFound) {
				unlock()
				return serr
			}
			used, uerr := c.st.ListOperations(ctx, store.OperationFilter{ServiceID: op.ServiceID})
			if uerr != nil {
				unlock()
				return uerr
			}
			state = lifecycle.State{
				ServiceID:        lifecycle.ServiceID(op.ServiceID),
				Replicas:         op.TargetReplicas,
				Operation:        toLifecycleOperation(op),
				UsedOperationIDs: operationIDs(used),
			}
		} else {
			state, err = c.lifecycleState(ctx, sv, op)
			if err != nil {
				unlock()
				return err
			}
		}
		committed := lifecycle.Committed(*toLifecycleOperation(op))
		if !lifecycle.ValidOperationID(op.ID) {
			now := time.Now().UTC()
			legacy := *op
			legacy.Status = lifecycle.OperationFailed
			legacy.Failure = lifecycle.FailureInterrupted
			legacy.ErrorCode = lifecycle.ErrorCode(lifecycle.FailureInterrupted)
			legacy.Message = "interrupted by control plane restart"
			legacy.UpdatedAt = now
			if legacy.FinishedAt == nil {
				finished := now
				legacy.FinishedAt = &finished
			}
			if err := c.st.UpdateOperation(ctx, &legacy); err != nil {
				unlock()
				return err
			}
			c.recordOperationLifecycle(ctx, &legacy, store.EventFailed, legacy.Message)
			if serr == nil {
				c.compensateFailedLocked(ctx, sv, &legacy, committed, legacy.Message)
			}
			unlock()
			continue
		}
		next, _, terr := lifecycle.Transition(state, lifecycle.Event{
			Kind:        lifecycle.EventRecover,
			OperationID: op.ID,
			Message:     "interrupted by control plane restart",
		})
		if terr != nil {
			unlock()
			continue
		}
		now := time.Now().UTC()
		updated := c.persistOperation(op, next.Operation, now)
		if err := c.appendOperationEvent(ctx, updated, lifecycle.EventRecover, updated.Message); err != nil {
			unlock()
			return err
		}
		if err := c.st.UpdateOperation(ctx, updated); err != nil {
			unlock()
			return err
		}
		c.recordOperationLifecycle(ctx, updated, store.EventFailed, updated.Message)
		if serr == nil {
			c.compensateFailedLocked(ctx, sv, updated, committed, updated.Message)
		}
		unlock()
	}
	return nil
}

func operationIDs(ops []*store.Operation) []lifecycle.OperationID {
	out := make([]lifecycle.OperationID, 0, len(ops))
	for _, op := range ops {
		out = append(out, op.ID)
	}
	return out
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

func (c *Controller) LogSecrets(ctx context.Context, sid store.ServiceID) ([]string, error) {
	if c.sealer == nil {
		return nil, nil
	}
	vars, err := c.st.ListEnvVars(ctx, sid)
	if err != nil {
		return nil, err
	}
	seen := map[string]struct{}{}
	var out []string
	for _, v := range vars {
		if !v.Secret || v.Sealed == "" {
			continue
		}
		pt, err := c.sealer.Open(v.Sealed)
		if err != nil {
			return nil, err
		}
		if pt == "" {
			continue
		}
		if _, ok := seen[pt]; ok {
			continue
		}
		seen[pt] = struct{}{}
		out = append(out, pt)
	}
	return out, nil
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
	l.c.RenewCertificates(ctx)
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
		if op, oerr := l.c.LatestOperation(ctx, sv.ID); oerr == nil && operationStatusActive(op.Status) {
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
