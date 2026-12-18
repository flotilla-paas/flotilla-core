package store

import "time"

type ProjectID string
type EnvironmentID string
type ServiceID string
type ReleaseID string
type EnvVarID string
type DomainID string
type AttachmentID string
type EventID string
type EngineType string

const (
	EnginePostgres   EngineType = "postgres"
	EnginePostgresql EngineType = "postgresql"
	EngineRedis      EngineType = "redis"
	EngineMySQL      EngineType = "mysql"
)

type EventKind string

const (
	EventDeploy   EventKind = "deploy"
	EventRollback EventKind = "rollback"
	EventScale    EventKind = "scale"
	EventRestart  EventKind = "restart"
	EventDestroy  EventKind = "destroy"
)

type EventStatus string

const (
	EventStarted   EventStatus = "started"
	EventSucceeded EventStatus = "succeeded"
	EventFailed    EventStatus = "failed"
	EventAborted   EventStatus = "aborted"
)

type SourceType string

const (
	SourceImage SourceType = "image"
	SourceGit   SourceType = "git"
)

type ServiceType string

const (
	TypeWeb      ServiceType = "web"
	TypeDatabase ServiceType = "database"
)

type ReleaseStatus string

const (
	ReleasePending  ReleaseStatus = "pending"
	ReleaseBuilding ReleaseStatus = "building"
	ReleaseBuilt    ReleaseStatus = "built"
	ReleaseActive   ReleaseStatus = "active"
	ReleaseFailed   ReleaseStatus = "failed"
	ReleaseInactive ReleaseStatus = "inactive"
)

type Project struct {
	ID        ProjectID `json:"id"`
	Name      string    `json:"name"`
	Slug      string    `json:"slug"`
	Network   string    `json:"network"`
	CreatedAt time.Time `json:"created_at"`
}

type Environment struct {
	ID        EnvironmentID `json:"id"`
	ProjectID ProjectID     `json:"project_id"`
	Name      string        `json:"name"`
	Slug      string        `json:"slug"`
	Network   string        `json:"network"`
	CreatedAt time.Time     `json:"created_at"`
}

type Service struct {
	ID            ServiceID     `json:"id"`
	ProjectID     ProjectID     `json:"project_id"`
	EnvironmentID EnvironmentID `json:"environment_id"`
	Name          string        `json:"name"`
	Slug          string        `json:"slug"`
	Type          ServiceType   `json:"type"`

	Source    SourceType `json:"source"`
	Image     string     `json:"image,omitempty"`
	RepoURL   string     `json:"repo_url,omitempty"`
	GitRef    string     `json:"git_ref,omitempty"`
	BuildPath string     `json:"build_path,omitempty"`
	StartCmd  string     `json:"start_cmd,omitempty"`

	ContainerPort int    `json:"container_port"`
	HealthPath    string `json:"health_path"`
	Replicas      int    `json:"replicas"`

	DesiredReleaseID ReleaseID `json:"desired_release_id,omitempty"`
	ActiveReleaseID  ReleaseID `json:"active_release_id,omitempty"`

	Engine EngineType `json:"engine,omitempty"`

	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

type Release struct {
	ID          ReleaseID     `json:"id"`
	ServiceID   ServiceID     `json:"service_id"`
	Image       string        `json:"image"`
	Source      SourceType    `json:"source"`
	GitCommit   string        `json:"git_commit,omitempty"`
	Status      ReleaseStatus `json:"status"`
	Message     string        `json:"message,omitempty"`
	EnvSnapshot string        `json:"-"`
	CreatedAt   time.Time     `json:"created_at"`
}

type EnvVar struct {
	ID        EnvVarID  `json:"id"`
	ServiceID ServiceID `json:"service_id"`
	Key       string    `json:"key"`
	Value     string    `json:"value,omitempty"`
	Sealed    string    `json:"-"`
	Secret    bool      `json:"secret"`
	UpdatedAt time.Time `json:"updated_at"`
}

type Domain struct {
	ID        DomainID  `json:"id"`
	ServiceID ServiceID `json:"service_id"`
	Hostname  string    `json:"hostname"`
	Managed   bool      `json:"managed"`
	CreatedAt time.Time `json:"created_at"`
}

type Attachment struct {
	ID         AttachmentID `json:"id"`
	ServiceID  ServiceID    `json:"service_id"`
	ProviderID ServiceID    `json:"provider_id"`
	EnvKey     string       `json:"env_key"`
	CreatedAt  time.Time    `json:"created_at"`
}

type DeployEvent struct {
	ID        EventID     `json:"id"`
	ServiceID ServiceID   `json:"service_id"`
	ReleaseID ReleaseID   `json:"release_id,omitempty"`
	Kind      EventKind   `json:"kind"`
	Status    EventStatus `json:"status"`
	Message   string      `json:"message"`
	CreatedAt time.Time   `json:"created_at"`
}

func (p *Project) PageID() string               { return string(p.ID) }
func (e *Environment) PageID() string           { return string(e.ID) }
func (s *Service) PageID() string               { return string(s.ID) }
func (r *Release) PageID() string               { return string(r.ID) }
func (d *Domain) PageID() string                { return string(d.ID) }
func (a *Attachment) PageID() string            { return string(a.ID) }
func (e *DeployEvent) PageID() string           { return string(e.ID) }
func (p *Project) PageCreatedAt() time.Time     { return p.CreatedAt }
func (e *Environment) PageCreatedAt() time.Time { return e.CreatedAt }
func (s *Service) PageCreatedAt() time.Time     { return s.CreatedAt }
func (r *Release) PageCreatedAt() time.Time     { return r.CreatedAt }
func (d *Domain) PageCreatedAt() time.Time      { return d.CreatedAt }
func (a *Attachment) PageCreatedAt() time.Time  { return a.CreatedAt }
func (e *DeployEvent) PageCreatedAt() time.Time { return e.CreatedAt }
