package store

import (
	"time"

	"github.com/flotilla-paas/flotilla-core/internal/lifecycle"
)

type ProjectID string
type EnvironmentID string
type ServiceID string
type ReleaseID string
type EnvVarID string
type DomainID string
type AttachmentID string
type EventID string
type BackupID string
type NodeID string
type NodeEnrollmentKeyID string
type NodeStatus string
type EngineType string

const (
	NodeStatusPending NodeStatus = "pending"
	NodeStatusOnline  NodeStatus = "online"
	NodeStatusOffline NodeStatus = "offline"
)

const LocalNodeID NodeID = "node_local"

const (
	EnginePostgres   EngineType = "postgres"
	EnginePostgresql EngineType = "postgresql"
	EngineRedis      EngineType = "redis"
	EngineMySQL      EngineType = "mysql"
	EngineMariaDB    EngineType = "mariadb"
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

type Node struct {
	ID             NodeID     `json:"id"`
	Name           string     `json:"name"`
	Status         NodeStatus `json:"status"`
	Draining       bool       `json:"draining"`
	IsLocal        bool       `json:"is_local"`
	Address        string     `json:"address,omitempty"`
	ProxyPort      int        `json:"proxy_port,omitempty"`
	AgentVersion   string     `json:"agent_version,omitempty"`
	OS             string     `json:"os,omitempty"`
	Arch           string     `json:"arch,omitempty"`
	ConnectionHint string     `json:"connection_hint,omitempty"`
	LastSeenAt     *time.Time `json:"last_seen_at,omitempty"`
	CreatedAt      time.Time  `json:"created_at"`
	UpdatedAt      time.Time  `json:"updated_at"`
}

type NodeEnrollmentKey struct {
	ID        NodeEnrollmentKeyID `json:"id"`
	TokenHash string              `json:"-"`
	Prefix    string              `json:"prefix"`
	CreatedAt time.Time           `json:"created_at"`
	ExpiresAt time.Time           `json:"expires_at"`
	UsedAt    *time.Time          `json:"used_at,omitempty"`
}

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

	Engine   EngineType `json:"engine,omitempty"`
	DataPath string     `json:"data_path,omitempty"`
	NodeID   NodeID     `json:"node_id,omitempty"`

	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

type ReleaseAttachment struct {
	ID         AttachmentID `json:"id,omitempty"`
	ProviderID ServiceID    `json:"provider_id"`
	EnvKey     string       `json:"env_key"`
}

type Release struct {
	ID                  ReleaseID           `json:"id"`
	ServiceID           ServiceID           `json:"service_id"`
	Image               string              `json:"image"`
	ImageDigest         string              `json:"image_digest,omitempty"`
	Source              SourceType          `json:"source"`
	GitCommit           string              `json:"git_commit,omitempty"`
	RepoURL             string              `json:"repo_url,omitempty"`
	GitRef              string              `json:"git_ref,omitempty"`
	BuildPath           string              `json:"build_path,omitempty"`
	StartCmd            string              `json:"start_cmd,omitempty"`
	ContainerPort       int                 `json:"container_port"`
	HealthPath          string              `json:"health_path"`
	Replicas            int                 `json:"replicas"`
	Engine              EngineType          `json:"engine,omitempty"`
	DataPath            string              `json:"data_path,omitempty"`
	Status              ReleaseStatus       `json:"status"`
	Message             string              `json:"message,omitempty"`
	EnvSnapshot         string              `json:"-"`
	AttachmentsSnapshot string              `json:"-"`
	Attachments         []ReleaseAttachment `json:"attachments,omitempty"`
	RollbackOf          ReleaseID           `json:"rollback_of,omitempty"`
	CreatedAt           time.Time           `json:"created_at"`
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

type DomainType string

const (
	DomainManaged DomainType = "managed"
	DomainCustom  DomainType = "custom"
)

type DomainStatus string

const (
	DomainPending  DomainStatus = "pending"
	DomainVerified DomainStatus = "verified"
	DomainActive   DomainStatus = "active"
	DomainError    DomainStatus = "error"
)

type CertificateStatus string

const (
	CertificateNone     CertificateStatus = "none"
	CertificatePending  CertificateStatus = "pending"
	CertificateRenewing CertificateStatus = "renewing"
	CertificateActive   CertificateStatus = "active"
	CertificateError    CertificateStatus = "error"
)

type Domain struct {
	ID                     DomainID          `json:"id"`
	ServiceID              ServiceID         `json:"service_id"`
	Hostname               string            `json:"hostname"`
	Managed                bool              `json:"managed"`
	Type                   DomainType        `json:"type"`
	Status                 DomainStatus      `json:"status"`
	DNSVerificationTarget  string            `json:"dns_verification_target"`
	DNSInstructions        string            `json:"dns_instructions"`
	CertificateStatus      CertificateStatus `json:"certificate_status"`
	CertificateExpiresAt   *time.Time        `json:"certificate_expires_at,omitempty"`
	CertificateError       string            `json:"certificate_error,omitempty"`
	CertificateAttempts    int               `json:"certificate_attempts,omitempty"`
	CertificateNextAttempt *time.Time        `json:"certificate_next_attempt_at,omitempty"`
	CreatedAt              time.Time         `json:"created_at"`
	UpdatedAt              time.Time         `json:"updated_at"`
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

type AdminID string
type SessionID string
type APITokenID string
type OneTimeTokenID string
type ConsoleHandoffID string
type ConsoleSessionID string

type TokenScope string

const (
	TokenScopeAdmin TokenScope = "admin"
)

type OneTimeTokenPurpose string

const (
	OneTimeTokenSetup OneTimeTokenPurpose = "setup"
)

type Admin struct {
	ID           AdminID   `json:"id"`
	Username     string    `json:"username"`
	PasswordHash string    `json:"-"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

type Session struct {
	ID                SessionID  `json:"id"`
	AdminID           AdminID    `json:"admin_id"`
	TokenHash         string     `json:"-"`
	CSRFToken         string     `json:"-"`
	CreatedAt         time.Time  `json:"created_at"`
	LastSeenAt        time.Time  `json:"last_seen_at"`
	IdleExpiresAt     time.Time  `json:"idle_expires_at"`
	AbsoluteExpiresAt time.Time  `json:"absolute_expires_at"`
	RevokedAt         *time.Time `json:"revoked_at,omitempty"`
}

type ConsoleHandoff struct {
	ID        ConsoleHandoffID `json:"id"`
	SessionID SessionID        `json:"session_id"`
	TokenHash string           `json:"-"`
	CreatedAt time.Time        `json:"created_at"`
	ExpiresAt time.Time        `json:"expires_at"`
	UsedAt    *time.Time       `json:"used_at,omitempty"`
}

type ConsoleSession struct {
	ID        ConsoleSessionID `json:"id"`
	SessionID SessionID        `json:"session_id"`
	TokenHash string           `json:"-"`
	CreatedAt time.Time        `json:"created_at"`
	RevokedAt *time.Time       `json:"revoked_at,omitempty"`
}

type APIToken struct {
	ID         APITokenID `json:"id"`
	Name       string     `json:"name"`
	Scope      TokenScope `json:"scope"`
	TokenHash  string     `json:"-"`
	Prefix     string     `json:"prefix"`
	CreatedAt  time.Time  `json:"created_at"`
	ExpiresAt  *time.Time `json:"expires_at,omitempty"`
	LastUsedAt *time.Time `json:"last_used_at,omitempty"`
	RevokedAt  *time.Time `json:"revoked_at,omitempty"`
}

type OneTimeToken struct {
	ID        OneTimeTokenID      `json:"id"`
	Purpose   OneTimeTokenPurpose `json:"purpose"`
	TokenHash string              `json:"-"`
	CreatedAt time.Time           `json:"created_at"`
	ExpiresAt time.Time           `json:"expires_at"`
	UsedAt    *time.Time          `json:"used_at,omitempty"`
}

type OperationEventID int64
type IdempotencyKey string

type Operation struct {
	ID                lifecycle.OperationID     `json:"id"`
	BackupID          BackupID                  `json:"backup_id,omitempty"`
	ServiceID         ServiceID                 `json:"service_id"`
	ProjectID         ProjectID                 `json:"project_id"`
	EnvironmentID     EnvironmentID             `json:"environment_id"`
	Kind              lifecycle.OperationKind   `json:"kind"`
	Status            lifecycle.OperationStatus `json:"status"`
	Stage             lifecycle.Stage           `json:"stage"`
	Progress          lifecycle.Progress        `json:"progress"`
	TargetReleaseID   ReleaseID                 `json:"target_release_id,omitempty"`
	PreviousReleaseID ReleaseID                 `json:"previous_release_id,omitempty"`
	RollbackOf        ReleaseID                 `json:"rollback_of,omitempty"`
	PreviousHealthy   bool                      `json:"previous_healthy,omitempty"`
	TargetReplicas    int                       `json:"target_replicas,omitempty"`
	PurgeData         bool                      `json:"purge_data,omitempty"`
	Failure           lifecycle.FailureReason   `json:"failure_reason,omitempty"`
	ErrorCode         lifecycle.ErrorCode       `json:"error_code,omitempty"`
	Message           string                    `json:"message,omitempty"`
	RequestMetadata   string                    `json:"request_metadata,omitempty"`
	CreatedAt         time.Time                 `json:"created_at"`
	UpdatedAt         time.Time                 `json:"updated_at"`
	StartedAt         *time.Time                `json:"started_at,omitempty"`
	FinishedAt        *time.Time                `json:"finished_at,omitempty"`
}

type OperationEvent struct {
	ID          OperationEventID          `json:"id"`
	OperationID lifecycle.OperationID     `json:"operation_id"`
	Kind        lifecycle.EventKind       `json:"kind"`
	Stage       lifecycle.Stage           `json:"stage"`
	Status      lifecycle.OperationStatus `json:"status,omitempty"`
	Progress    lifecycle.Progress        `json:"progress"`
	ReleaseID   ReleaseID                 `json:"release_id,omitempty"`
	Replicas    int                       `json:"replicas,omitempty"`
	PurgeData   bool                      `json:"purge_data,omitempty"`
	Failure     lifecycle.FailureReason   `json:"failure_reason,omitempty"`
	Message     string                    `json:"message,omitempty"`
	CreatedAt   time.Time                 `json:"created_at"`
}

type IdempotencyRecord struct {
	Key         IdempotencyKey        `json:"key"`
	Fingerprint string                `json:"fingerprint"`
	OperationID lifecycle.OperationID `json:"operation_id"`
	CreatedAt   time.Time             `json:"created_at"`
	ExpiresAt   time.Time             `json:"expires_at"`
}

type OperationFilter struct {
	ServiceID     ServiceID
	EnvironmentID EnvironmentID
	ProjectID     ProjectID
	Status        lifecycle.OperationStatus
}

type WebhookConfig struct {
	ServiceID    ServiceID  `json:"service_id"`
	Ref          string     `json:"ref"`
	SecretSealed string     `json:"-"`
	CreatedAt    time.Time  `json:"created_at"`
	UpdatedAt    time.Time  `json:"updated_at"`
	RotatedAt    *time.Time `json:"rotated_at,omitempty"`
}

type WebhookDedupeKey string

type WebhookDelivery struct {
	ServiceID   ServiceID             `json:"service_id"`
	DedupeKey   WebhookDedupeKey      `json:"dedupe_key"`
	OperationID lifecycle.OperationID `json:"operation_id"`
	CreatedAt   time.Time             `json:"created_at"`
}

type MetricSample struct {
	ID             int64     `json:"-"`
	ServiceID      ServiceID `json:"service_id"`
	SampledAt      time.Time `json:"sampled_at"`
	CPUPercent     float64   `json:"cpu_percent"`
	MemUsedBytes   uint64    `json:"mem_used_bytes"`
	MemLimitBytes  uint64    `json:"mem_limit_bytes"`
	NetworkRXBytes uint64    `json:"network_rx_bytes"`
	NetworkTXBytes uint64    `json:"network_tx_bytes"`
	RestartCount   int       `json:"restart_count"`
}

type Backup struct {
	ID        BackupID  `json:"id"`
	ServiceID ServiceID `json:"service_id"`
	Filename  string    `json:"filename"`
	SizeBytes int64     `json:"size_bytes"`
	CreatedAt time.Time `json:"created_at"`
}

type PendingWebhookDeploy struct {
	ServiceID       ServiceID             `json:"service_id"`
	OperationID     lifecycle.OperationID `json:"operation_id"`
	Metadata        string                `json:"metadata"`
	RequestMetadata string                `json:"request_metadata"`
	CreatedAt       time.Time             `json:"created_at"`
}
