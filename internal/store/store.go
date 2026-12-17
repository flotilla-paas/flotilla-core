package store

import "context"

type Store interface {
	CreateProject(ctx context.Context, p *Project) error
	GetProject(ctx context.Context, id ProjectID) (*Project, error)
	GetProjectBySlug(ctx context.Context, slug string) (*Project, error)
	ListProjects(ctx context.Context) ([]*Project, error)
	DeleteProject(ctx context.Context, id ProjectID) error

	CreateService(ctx context.Context, s *Service) error
	GetService(ctx context.Context, id ServiceID) (*Service, error)
	ListServices(ctx context.Context, projectID ProjectID) ([]*Service, error)
	ListAllServices(ctx context.Context) ([]*Service, error)
	UpdateService(ctx context.Context, s *Service) error
	SetDesiredRelease(ctx context.Context, sv *Service, rel *Release) error
	ClearFailedRelease(ctx context.Context, sv *Service, rel *Release) error
	DeleteService(ctx context.Context, id ServiceID) error

	CreateRelease(ctx context.Context, r *Release) error
	GetRelease(ctx context.Context, id ReleaseID) (*Release, error)
	ListReleases(ctx context.Context, serviceID ServiceID) ([]*Release, error)
	UpdateRelease(ctx context.Context, r *Release) error
	MarkReleaseFailed(ctx context.Context, r *Release) (bool, error)
	CommitRollback(ctx context.Context, sv *Service, rel *Release, vars []*EnvVar) error

	UpsertEnvVar(ctx context.Context, e *EnvVar) error
	GetEnvVar(ctx context.Context, serviceID ServiceID, key string) (*EnvVar, error)
	ListEnvVars(ctx context.Context, serviceID ServiceID) ([]*EnvVar, error)
	DeleteEnvVar(ctx context.Context, serviceID ServiceID, key string) error

	CreateDomain(ctx context.Context, d *Domain) error
	ListDomains(ctx context.Context, serviceID ServiceID) ([]*Domain, error)
	ListAllDomains(ctx context.Context) ([]*Domain, error)
	DeleteDomain(ctx context.Context, id DomainID) error

	CreateAttachment(ctx context.Context, a *Attachment) error
	ListAttachments(ctx context.Context, serviceID ServiceID) ([]*Attachment, error)
	DeleteAttachment(ctx context.Context, id AttachmentID) error

	CreateEvent(ctx context.Context, e *DeployEvent) error
	ListEvents(ctx context.Context, serviceID ServiceID, limit int) ([]*DeployEvent, error)

	Close() error
}
