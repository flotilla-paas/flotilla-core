package store

import "context"

// Store is the intent-store repository interface. SQLite implements it for v0;
// a Postgres implementation can replace it later without touching callers.
type Store interface {
	// Projects
	CreateProject(ctx context.Context, p *Project) error
	GetProject(ctx context.Context, id string) (*Project, error)
	GetProjectBySlug(ctx context.Context, slug string) (*Project, error)
	ListProjects(ctx context.Context) ([]*Project, error)
	DeleteProject(ctx context.Context, id string) error

	// Services
	CreateService(ctx context.Context, s *Service) error
	GetService(ctx context.Context, id string) (*Service, error)
	ListServices(ctx context.Context, projectID string) ([]*Service, error)
	ListAllServices(ctx context.Context) ([]*Service, error)
	UpdateService(ctx context.Context, s *Service) error
	SetDesiredRelease(ctx context.Context, sv *Service, rel *Release) error
	ClearFailedRelease(ctx context.Context, sv *Service, rel *Release) error
	DeleteService(ctx context.Context, id string) error

	// Releases
	CreateRelease(ctx context.Context, r *Release) error
	GetRelease(ctx context.Context, id string) (*Release, error)
	ListReleases(ctx context.Context, serviceID string) ([]*Release, error)
	UpdateRelease(ctx context.Context, r *Release) error
	MarkReleaseFailed(ctx context.Context, r *Release) (bool, error)
	CommitRollback(ctx context.Context, sv *Service, rel *Release, vars []*EnvVar) error

	// Env vars
	UpsertEnvVar(ctx context.Context, e *EnvVar) error
	GetEnvVar(ctx context.Context, serviceID, key string) (*EnvVar, error)
	ListEnvVars(ctx context.Context, serviceID string) ([]*EnvVar, error)
	DeleteEnvVar(ctx context.Context, serviceID, key string) error

	// Domains
	CreateDomain(ctx context.Context, d *Domain) error
	ListDomains(ctx context.Context, serviceID string) ([]*Domain, error)
	ListAllDomains(ctx context.Context) ([]*Domain, error)
	DeleteDomain(ctx context.Context, id string) error

	// Attachments
	CreateAttachment(ctx context.Context, a *Attachment) error
	ListAttachments(ctx context.Context, serviceID string) ([]*Attachment, error)
	DeleteAttachment(ctx context.Context, id string) error

	// Deploy events
	CreateEvent(ctx context.Context, e *DeployEvent) error
	ListEvents(ctx context.Context, serviceID string, limit int) ([]*DeployEvent, error)

	Close() error
}
