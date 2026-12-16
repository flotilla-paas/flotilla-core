package store

import "time"

// SourceType identifies where a service's code/image comes from.
type SourceType string

const (
	SourceImage SourceType = "image" // prebuilt registry image
	SourceGit   SourceType = "git"   // build from a git repo
)

// ServiceType mirrors the product's curated service types. v0 implements web.
type ServiceType string

const (
	TypeWeb      ServiceType = "web"
	TypeDatabase ServiceType = "database"
)

// ReleaseStatus is the lifecycle of an immutable release.
type ReleaseStatus string

const (
	ReleasePending  ReleaseStatus = "pending"
	ReleaseBuilding ReleaseStatus = "building"
	ReleaseBuilt    ReleaseStatus = "built"
	ReleaseActive   ReleaseStatus = "active"
	ReleaseFailed   ReleaseStatus = "failed"
	ReleaseInactive ReleaseStatus = "inactive"
)

// Project groups services and owns a dedicated docker bridge network.
type Project struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Slug      string    `json:"slug"`
	Network   string    `json:"network"`
	CreatedAt time.Time `json:"created_at"`
}

// Service is the unit of thought: a web app (or database) with a URL, env, releases.
type Service struct {
	ID        string      `json:"id"`
	ProjectID string      `json:"project_id"`
	Name      string      `json:"name"`
	Slug      string      `json:"slug"`
	Type      ServiceType `json:"type"`

	Source     SourceType `json:"source"`
	Image      string     `json:"image,omitempty"`       // for SourceImage: base image:tag
	RepoURL    string     `json:"repo_url,omitempty"`    // for SourceGit
	GitRef     string     `json:"git_ref,omitempty"`     // branch/ref
	BuildPath  string     `json:"build_path,omitempty"`  // subdir within repo
	StartCmd   string     `json:"start_cmd,omitempty"`   // optional command override

	ContainerPort int    `json:"container_port"` // port the app listens on
	HealthPath    string `json:"health_path"`    // HTTP health check path
	Replicas      int    `json:"replicas"`

	DesiredReleaseID string `json:"desired_release_id,omitempty"`
	ActiveReleaseID  string `json:"active_release_id,omitempty"`

	// Database-specific (for TypeDatabase attach support).
	Engine string `json:"engine,omitempty"`

	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// Release is an immutable, addressable deployment artifact (image + config snapshot).
type Release struct {
	ID        string        `json:"id"`
	ServiceID string        `json:"service_id"`
	Image     string        `json:"image"` // resolved image:tag that will run
	Source    SourceType    `json:"source"`
	GitCommit string        `json:"git_commit,omitempty"`
	Status    ReleaseStatus `json:"status"`
	Message   string        `json:"message,omitempty"`
	// EnvSnapshot is a sealed JSON map captured at release time (config immutability).
	EnvSnapshot string    `json:"-"`
	CreatedAt   time.Time `json:"created_at"`
}

// EnvVar is a per-service key/value. Secret values are stored sealed.
type EnvVar struct {
	ID        string    `json:"id"`
	ServiceID string    `json:"service_id"`
	Key       string    `json:"key"`
	Value     string    `json:"value,omitempty"` // plaintext ONLY in detail reads; never in lists
	Sealed    string    `json:"-"`               // envelope ciphertext at rest
	Secret    bool      `json:"secret"`
	UpdatedAt time.Time `json:"updated_at"`
}

// Domain maps a hostname (allocated subdomain or custom) to a web service.
type Domain struct {
	ID        string    `json:"id"`
	ServiceID string    `json:"service_id"`
	Hostname  string    `json:"hostname"`
	Managed   bool      `json:"managed"` // true = allocated *.abacusai.cloud
	CreatedAt time.Time `json:"created_at"`
}

// Attachment links a consumer service to a provider service (e.g. a database),
// auto-populating a connection-string env var.
type Attachment struct {
	ID         string    `json:"id"`
	ServiceID  string    `json:"service_id"`  // consumer
	ProviderID string    `json:"provider_id"` // provider (e.g. database)
	EnvKey     string    `json:"env_key"`     // env var name populated, e.g. DATABASE_URL
	CreatedAt  time.Time `json:"created_at"`
}

// DeployEvent records a deploy/scale/rollback/restart lifecycle event.
type DeployEvent struct {
	ID        string    `json:"id"`
	ServiceID string    `json:"service_id"`
	ReleaseID string    `json:"release_id,omitempty"`
	Kind      string    `json:"kind"`   // deploy, rollback, scale, restart, destroy
	Status    string    `json:"status"` // started, succeeded, failed, aborted
	Message   string    `json:"message"`
	CreatedAt time.Time `json:"created_at"`
}
