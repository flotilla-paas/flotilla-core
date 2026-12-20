package backend

import (
	"context"
	"io"
	"time"

	"github.com/flotilla-paas/flotilla-core/internal/store"
)

type ContainerID string
type ReplicaStatus string

type Intent struct {
	ServiceID       store.ServiceID
	ProjectID       store.ProjectID
	EnvironmentID   store.EnvironmentID
	NodeID          store.NodeID
	ServiceSlug     string
	ProjectSlug     string
	EnvironmentSlug string
	ReleaseID       store.ReleaseID
	Image           string
	ImageDigest     string
	Replicas        int
	Env             map[string]string
	Network         string
	ContainerPort   int
	HealthPath      string
	DataPath        string
	Command         []string
	Hostnames       []string
}

type ReplicaState struct {
	ContainerID ContainerID   `json:"container_id"`
	Name        string        `json:"name"`
	IP          string        `json:"ip"`
	Port        int           `json:"port"`
	Healthy     bool          `json:"healthy"`
	Status      ReplicaStatus `json:"status"`
}

type ServiceState struct {
	ServiceID   store.ServiceID `json:"service_id"`
	ReleaseID   store.ReleaseID `json:"release_id"`
	ImageDigest string          `json:"image_digest,omitempty"`
	Replicas    []ReplicaState  `json:"replicas"`
	Healthy     bool            `json:"healthy"`
	Upstreams   []string        `json:"upstreams"`
	Message     string          `json:"message"`
}

type ResourceStats struct {
	ServiceID      store.ServiceID `json:"service_id"`
	CPUPercent     float64         `json:"cpu_percent"`
	MemUsedBytes   uint64          `json:"mem_used_bytes"`
	MemLimitBytes  uint64          `json:"mem_limit_bytes"`
	NetworkRXBytes uint64          `json:"network_rx_bytes"`
	NetworkTXBytes uint64          `json:"network_tx_bytes"`
	RestartCount   int             `json:"restart_count"`
	Replicas       []ReplicaStats  `json:"replicas"`
}

type ReplicaStats struct {
	ContainerID    ContainerID `json:"container_id"`
	Name           string      `json:"name"`
	CPUPercent     float64     `json:"cpu_percent"`
	MemUsedBytes   uint64      `json:"mem_used_bytes"`
	MemLimitBytes  uint64      `json:"mem_limit_bytes"`
	NetworkRXBytes uint64      `json:"network_rx_bytes"`
	NetworkTXBytes uint64      `json:"network_tx_bytes"`
	RestartCount   int         `json:"restart_count"`
}

type LogOptions struct {
	Follow bool
	Tail   int
	Since  time.Time
}

type LogOptionsBackend interface {
	LogsOptions(ctx context.Context, sid store.ServiceID, opts LogOptions) (io.ReadCloser, error)
}

type VolumeSpec struct {
	ServiceID store.ServiceID
	Name      string
	DataPath  string
	Image     string
}

type Backend interface {
	Reconcile(ctx context.Context, intent Intent) (ServiceState, error)
	Scale(ctx context.Context, intent Intent) error
	Logs(ctx context.Context, sid store.ServiceID, follow bool) (io.ReadCloser, error)
	Metrics(ctx context.Context, sid store.ServiceID) (ResourceStats, error)
	Rollback(ctx context.Context, sid store.ServiceID, rid store.ReleaseID) error
	Destroy(ctx context.Context, sid store.ServiceID) error
	RemoveNetwork(ctx context.Context, name string) error
	ArchiveVolume(ctx context.Context, spec VolumeSpec, dst io.Writer) error
	RestoreVolume(ctx context.Context, spec VolumeSpec, src io.Reader) error
	DeleteVolume(ctx context.Context, spec VolumeSpec) error
}
