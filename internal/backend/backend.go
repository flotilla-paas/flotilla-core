// Package backend defines the pluggable execution Backend interface (the K3s
// seam) and its v0 Docker implementation. The reconciler only ever speaks to
// this interface, so a future K3sBackend can slot in unchanged.
package backend

import (
        "context"
        "io"
)

// Intent is the desired state of a single web service, passed to Reconcile.
type Intent struct {
        ServiceID   string
        ProjectID   string
        ServiceSlug string
        ProjectSlug string
        ReleaseID   string
        Image       string            // resolved image:tag to run
        Replicas    int
        Env         map[string]string // decrypted at the edge, injected into containers
        Network     string            // docker bridge network name
        ContainerPort int
        HealthPath  string
        Command     []string // optional entrypoint/cmd override (shell form handled by backend)
        Hostnames   []string // public hostnames routed to this service via nginx
}

// ReplicaState describes one running replica.
type ReplicaState struct {
        ContainerID string `json:"container_id"`
        Name        string `json:"name"`
        IP          string `json:"ip"`
        Port        int    `json:"port"`
        Healthy     bool   `json:"healthy"`
        Status      string `json:"status"`
}

// ServiceState is the observed actual state after a Reconcile.
type ServiceState struct {
        ServiceID    string         `json:"service_id"`
        ReleaseID    string         `json:"release_id"`
        Replicas     []ReplicaState `json:"replicas"`
        Healthy      bool           `json:"healthy"`
        Upstreams    []string       `json:"upstreams"` // ip:port entries routed to by nginx
        Message      string         `json:"message"`
}

// ResourceStats is aggregated + per-replica CPU/memory usage.
type ResourceStats struct {
        ServiceID    string          `json:"service_id"`
        CPUPercent   float64         `json:"cpu_percent"`
        MemUsedBytes uint64          `json:"mem_used_bytes"`
        MemLimitBytes uint64         `json:"mem_limit_bytes"`
        Replicas     []ReplicaStats  `json:"replicas"`
}

// ReplicaStats is per-container usage.
type ReplicaStats struct {
        ContainerID  string  `json:"container_id"`
        Name         string  `json:"name"`
        CPUPercent   float64 `json:"cpu_percent"`
        MemUsedBytes uint64  `json:"mem_used_bytes"`
        MemLimitBytes uint64 `json:"mem_limit_bytes"`
}

// Backend is the pluggable execution interface. v0: DockerBackend.
type Backend interface {
        // Reconcile converges actual state to the desired Intent and returns the
        // resulting ServiceState. It performs zero-downtime rolling deploys with a
        // health gate and auto-abort to the last-good release.
        Reconcile(ctx context.Context, intent Intent) (ServiceState, error)
        // Scale adjusts replica count live and updates routing.
        Scale(ctx context.Context, serviceID string, replicas int) error
        // Logs returns a merged stdout/stderr stream across all replicas.
        Logs(ctx context.Context, serviceID string, follow bool) (io.ReadCloser, error)
        // Metrics returns aggregated + per-replica CPU/mem.
        Metrics(ctx context.Context, serviceID string) (ResourceStats, error)
        // Rollback re-points a service to a prior release's already-built image.
        Rollback(ctx context.Context, serviceID, releaseID string) error
        // Destroy removes all containers (and routing) for a service.
        Destroy(ctx context.Context, serviceID string) error
}
