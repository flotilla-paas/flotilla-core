package cli

import (
	"encoding/json"
	"time"
)

type ProjectID string
type EnvironmentID string
type ServiceID string
type ReleaseID string
type OperationID string
type TokenID string
type RequestID string
type AdminID string
type ContainerID string
type BackupID string
type DomainID string
type AttachmentID string
type NodeID string

type NodeStatus string

const (
	NodeStatusPending NodeStatus = "pending"
	NodeStatusOnline  NodeStatus = "online"
	NodeStatusOffline NodeStatus = "offline"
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

type OperationStatus string
type OperationKind string
type OperationStage string
type TokenScope string
type ServiceType string
type SourceType string
type EngineType string
type DomainStatus string

const (
	OperationPending   OperationStatus = "pending"
	OperationRunning   OperationStatus = "running"
	OperationSucceeded OperationStatus = "succeeded"
	OperationFailed    OperationStatus = "failed"
	OperationCancelled OperationStatus = "cancelled"
)

type Project struct {
	ID        ProjectID `json:"id"`
	Name      string    `json:"name"`
	Slug      string    `json:"slug"`
	Network   string    `json:"network,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

type Environment struct {
	ID        EnvironmentID `json:"id"`
	ProjectID ProjectID     `json:"project_id"`
	Name      string        `json:"name"`
	Slug      string        `json:"slug"`
	Network   string        `json:"network,omitempty"`
	CreatedAt time.Time     `json:"created_at"`
}

type Service struct {
	ID               ServiceID     `json:"id"`
	ProjectID        ProjectID     `json:"project_id"`
	EnvironmentID    EnvironmentID `json:"environment_id"`
	Name             string        `json:"name"`
	Slug             string        `json:"slug"`
	Type             ServiceType   `json:"type"`
	Source           SourceType    `json:"source"`
	Image            string        `json:"image,omitempty"`
	RepoURL          string        `json:"repo_url,omitempty"`
	GitRef           string        `json:"git_ref,omitempty"`
	BuildPath        string        `json:"build_path,omitempty"`
	StartCmd         string        `json:"start_cmd,omitempty"`
	ContainerPort    int           `json:"container_port"`
	HealthPath       string        `json:"health_path"`
	Replicas         int           `json:"replicas"`
	DesiredReleaseID ReleaseID     `json:"desired_release_id,omitempty"`
	ActiveReleaseID  ReleaseID     `json:"active_release_id,omitempty"`
	Engine           EngineType    `json:"engine,omitempty"`
	DataPath         string        `json:"data_path,omitempty"`
	NodeID           NodeID        `json:"node_id,omitempty"`
	CreatedAt        time.Time     `json:"created_at"`
	UpdatedAt        time.Time     `json:"updated_at"`
}

type Operation struct {
	ID                OperationID     `json:"id"`
	OperationID       OperationID     `json:"operation_id,omitempty"`
	BackupID          BackupID        `json:"backup_id,omitempty"`
	ServiceID         ServiceID       `json:"service_id"`
	ProjectID         ProjectID       `json:"project_id"`
	EnvironmentID     EnvironmentID   `json:"environment_id"`
	Kind              OperationKind   `json:"kind"`
	Status            OperationStatus `json:"status"`
	Stage             OperationStage  `json:"stage"`
	TargetReleaseID   ReleaseID       `json:"target_release_id,omitempty"`
	PreviousReleaseID ReleaseID       `json:"previous_release_id,omitempty"`
	RollbackOf        ReleaseID       `json:"rollback_of,omitempty"`
	TargetReplicas    int             `json:"target_replicas,omitempty"`
	PurgeData         bool            `json:"purge_data,omitempty"`
	FailureReason     string          `json:"failure_reason,omitempty"`
	ErrorCode         string          `json:"error_code,omitempty"`
	Message           string          `json:"message,omitempty"`
	RequestMetadata   string          `json:"request_metadata,omitempty"`
	CreatedAt         time.Time       `json:"created_at"`
	UpdatedAt         time.Time       `json:"updated_at"`
	FinishedAt        *time.Time      `json:"finished_at,omitempty"`
}

type Admin struct {
	ID       AdminID `json:"id"`
	Username string  `json:"username"`
}

type SessionInfo struct {
	Admin         Admin  `json:"admin"`
	Authenticated bool   `json:"authenticated"`
	CSRFToken     string `json:"csrf_token,omitempty"`
}

type TokenInfo struct {
	ID        TokenID    `json:"id"`
	Name      string     `json:"name"`
	Scope     TokenScope `json:"scope"`
	Prefix    string     `json:"prefix"`
	CreatedAt time.Time  `json:"created_at"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
}

type TokenCreateResponse struct {
	Token    string    `json:"token"`
	APIToken TokenInfo `json:"api_token"`
}

type TokenListResponse struct {
	Tokens []TokenInfo `json:"tokens"`
}

type LoginResponse struct {
	Admin     Admin  `json:"admin"`
	CSRFToken string `json:"csrf_token"`
}

type ResourceStats struct {
	ServiceID     ServiceID     `json:"service_id"`
	CPUPercent    float64       `json:"cpu_percent"`
	MemUsedBytes  uint64        `json:"mem_used_bytes"`
	MemLimitBytes uint64        `json:"mem_limit_bytes"`
	Replicas      []ReplicaStat `json:"replicas"`
}

type ReplicaStat struct {
	ContainerID   ContainerID `json:"container_id"`
	Name          string      `json:"name"`
	CPUPercent    float64     `json:"cpu_percent"`
	MemUsedBytes  uint64      `json:"mem_used_bytes"`
	MemLimitBytes uint64      `json:"mem_limit_bytes"`
}

type APIError struct {
	HTTPStatus int
	Code       string
	Message    string
	RequestID  RequestID
	Details    json.RawMessage
}

func (e *APIError) Error() string {
	if e.RequestID != "" {
		return e.Message + " (code: " + e.Code + ", request_id: " + string(e.RequestID) + ")"
	}
	if e.Code != "" {
		return e.Message + " (code: " + e.Code + ")"
	}
	return e.Message
}

func (s OperationStatus) terminal() bool {
	switch s {
	case OperationSucceeded, OperationFailed, OperationCancelled:
		return true
	case OperationPending, OperationRunning:
		return false
	default:
		return false
	}
}
