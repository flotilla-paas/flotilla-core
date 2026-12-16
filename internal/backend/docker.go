package backend

import (
        "context"
        "crypto/sha256"
        "encoding/hex"
        "encoding/json"
        "fmt"
        "io"
        "net"
        "net/http"
        "sort"
        "strconv"
        "strings"
        "sync"
        "time"

        "github.com/docker/docker/api/types"
        "github.com/docker/docker/api/types/container"
        "github.com/docker/docker/api/types/filters"
        "github.com/docker/docker/api/types/image"
        "github.com/docker/docker/api/types/network"
        "github.com/docker/docker/client"
        "github.com/docker/docker/pkg/stdcopy"
)

const (
        labelService  = "flotilla.service"
        labelSlug     = "flotilla.slug"
        labelRelease  = "flotilla.release"
        labelProject  = "flotilla.project"
        labelPort     = "flotilla.port"
        labelHealth   = "flotilla.health"
        labelHosts    = "flotilla.hostnames"
        labelConfig   = "flotilla.confighash"
        labelManaged  = "flotilla.managed"
        healthTimeout = 60 * time.Second
        drainGrace    = 10 // seconds
)

// Upstreamer is the routing dependency (implemented by router.NginxManager).
type Upstreamer interface {
        UpdateService(serviceID string, hostnames []string, upstreams []string) error
        RemoveService(serviceID string) error
}

// DockerBackend implements Backend against the local Docker Engine.
type DockerBackend struct {
        cli      *client.Client
        router   Upstreamer
        logf     func(string, ...any)
        resolver IntentResolver
        mu       sync.Mutex // serialize reconcile/scale per-process to keep nginx writes consistent
}

// NewDockerBackend connects to the Docker Engine.
func NewDockerBackend(router Upstreamer, logf func(string, ...any)) (*DockerBackend, error) {
        cli, err := client.NewClientWithOpts(client.FromEnv, client.WithAPIVersionNegotiation())
        if err != nil {
                return nil, err
        }
        if _, err := cli.Ping(context.Background()); err != nil {
                return nil, fmt.Errorf("docker ping: %w", err)
        }
        if logf == nil {
                logf = func(string, ...any) {}
        }
        return &DockerBackend{cli: cli, router: router, logf: logf}, nil
}

func (d *DockerBackend) Close() error { return d.cli.Close() }

// ---- networking ----

func (d *DockerBackend) ensureNetwork(ctx context.Context, name string) error {
        list, err := d.cli.NetworkList(ctx, network.ListOptions{
                Filters: filters.NewArgs(filters.Arg("name", name)),
        })
        if err != nil {
                return err
        }
        for _, n := range list {
                if n.Name == name {
                        return nil
                }
        }
        _, err = d.cli.NetworkCreate(ctx, name, network.CreateOptions{Driver: "bridge"})
        return err
}

// ---- helpers ----

func configHash(env map[string]string, image string, port int, cmd []string) string {
        keys := make([]string, 0, len(env))
        for k := range env {
                keys = append(keys, k)
        }
        sort.Strings(keys)
        h := sha256.New()
        fmt.Fprintf(h, "img=%s;port=%d;cmd=%s;", image, port, strings.Join(cmd, " "))
        for _, k := range keys {
                fmt.Fprintf(h, "%s=%s;", k, env[k])
        }
        return hex.EncodeToString(h.Sum(nil))[:16]
}

func envSlice(env map[string]string) []string {
        out := make([]string, 0, len(env))
        for k, v := range env {
                out = append(out, k+"="+v)
        }
        return out
}

func (d *DockerBackend) listContainers(ctx context.Context, serviceID string, all bool) ([]types.Container, error) {
        return d.cli.ContainerList(ctx, container.ListOptions{
                All:     all,
                Filters: filters.NewArgs(filters.Arg("label", labelService+"="+serviceID)),
        })
}

func (d *DockerBackend) containerIP(ctx context.Context, id, netName string) (string, error) {
        insp, err := d.cli.ContainerInspect(ctx, id)
        if err != nil {
                return "", err
        }
        if insp.NetworkSettings != nil {
                if n, ok := insp.NetworkSettings.Networks[netName]; ok && n.IPAddress != "" {
                        return n.IPAddress, nil
                }
        }
        return "", fmt.Errorf("no IP for container %s on network %s", id[:12], netName)
}

// runReplica creates and starts one container for the given intent and index.
func (d *DockerBackend) runReplica(ctx context.Context, in Intent, hash string, idx int) (string, error) {
        name := fmt.Sprintf("flotilla_%s_%s_%d", sanitizeName(in.ServiceSlug), releaseToken(in.ReleaseID), idx)
        // Remove any stale container with the same name.
        _ = d.cli.ContainerRemove(ctx, name, container.RemoveOptions{Force: true})

        labels := map[string]string{
                labelManaged: "true",
                labelService: in.ServiceID,
                labelSlug:    in.ServiceSlug,
                labelRelease: in.ReleaseID,
                labelProject: in.ProjectID,
                labelPort:    strconv.Itoa(in.ContainerPort),
                labelHealth:  in.HealthPath,
                labelHosts:   strings.Join(in.Hostnames, ","),
                labelConfig:  hash,
        }
        cfg := &container.Config{
                Image:  in.Image,
                Env:    envSlice(in.Env),
                Labels: labels,
        }
        if len(in.Command) > 0 {
                cfg.Cmd = in.Command
        }
        hostCfg := &container.HostConfig{
                RestartPolicy: container.RestartPolicy{Name: container.RestartPolicyUnlessStopped},
        }
        // Attach a stable network alias (the service slug) so sibling services can
        // reach this one by name over the project bridge network (service discovery).
        alias := sanitizeName(in.ServiceSlug)
        netCfg := &network.NetworkingConfig{
                EndpointsConfig: map[string]*network.EndpointSettings{
                        in.Network: {Aliases: []string{alias, in.ServiceSlug}},
                },
        }
        resp, err := d.cli.ContainerCreate(ctx, cfg, hostCfg, netCfg, nil, name)
        if err != nil {
                return "", fmt.Errorf("create %s: %w", name, err)
        }
        if err := d.cli.ContainerStart(ctx, resp.ID, container.StartOptions{}); err != nil {
                return "", fmt.Errorf("start %s: %w", name, err)
        }
        return resp.ID, nil
}

// waitHealthy polls the container until the health check passes or times out.
func (d *DockerBackend) waitHealthy(ctx context.Context, id, netName string, port int, path string) (string, error) {
        deadline := time.Now().Add(healthTimeout)
        if path == "" {
                path = "/"
        }
        if !strings.HasPrefix(path, "/") {
                path = "/" + path
        }
        var lastErr error
        for time.Now().Before(deadline) {
                // Ensure container still running.
                insp, err := d.cli.ContainerInspect(ctx, id)
                if err != nil {
                        return "", err
                }
                if insp.State != nil && !insp.State.Running {
                        return "", fmt.Errorf("container exited during health check (status=%s)", insp.State.Status)
                }
                ip, err := d.containerIP(ctx, id, netName)
                if err != nil {
                        lastErr = err
                        time.Sleep(time.Second)
                        continue
                }
                if httpHealthy(ip, port, path) {
                        return ip, nil
                }
                lastErr = fmt.Errorf("health check %s:%d%s not ready", ip, port, path)
                time.Sleep(time.Second)
        }
        if lastErr == nil {
                lastErr = fmt.Errorf("health timeout")
        }
        return "", lastErr
}

func httpHealthy(ip string, port int, path string) bool {
        addr := net.JoinHostPort(ip, strconv.Itoa(port))
        // First ensure the TCP port is open.
        conn, err := net.DialTimeout("tcp", addr, 2*time.Second)
        if err != nil {
                return false
        }
        conn.Close()
        // Then try an HTTP GET; accept any response < 500 as healthy.
        cl := &http.Client{Timeout: 3 * time.Second}
        resp, err := cl.Get("http://" + addr + path)
        if err != nil {
                // Port is open but not HTTP (e.g. a raw TCP service) — treat open port as healthy.
                return true
        }
        defer resp.Body.Close()
        io.Copy(io.Discard, io.LimitReader(resp.Body, 1024))
        return resp.StatusCode < 500
}

func (d *DockerBackend) drainAndRemove(ctx context.Context, ids []string) {
        grace := drainGrace
        for _, id := range ids {
                _ = d.cli.ContainerStop(ctx, id, container.StopOptions{Timeout: &grace})
                _ = d.cli.ContainerRemove(ctx, id, container.RemoveOptions{Force: true})
        }
}

// ---- Reconcile ----

func (d *DockerBackend) Reconcile(ctx context.Context, in Intent) (ServiceState, error) {
        d.mu.Lock()
        defer d.mu.Unlock()

        hash := configHash(in.Env, in.Image, in.ContainerPort, in.Command)
        if in.Replicas <= 0 {
                in.Replicas = 1
        }

        if err := d.ensureNetwork(ctx, in.Network); err != nil {
                return ServiceState{}, fmt.Errorf("ensure network: %w", err)
        }

        // Pull image if it's not a locally-built release image and not present.
        if err := d.ensureImage(ctx, in.Image); err != nil {
                return ServiceState{}, fmt.Errorf("ensure image %s: %w", in.Image, err)
        }

        existing, err := d.listContainers(ctx, in.ServiceID, true)
        if err != nil {
                return ServiceState{}, err
        }

        // Fast path: desired release already running healthy with matching config & count.
        var current []types.Container
        for _, c := range existing {
                if c.Labels[labelRelease] == in.ReleaseID && c.Labels[labelConfig] == hash && c.State == "running" {
                        current = append(current, c)
                }
        }
        if len(current) == in.Replicas {
                ups, healthy := d.collectUpstreams(ctx, current, in.Network, in.ContainerPort, in.HealthPath)
                if healthy {
                        if err := d.router.UpdateService(in.ServiceID, in.Hostnames, ups); err != nil {
                                return ServiceState{}, fmt.Errorf("route: %w", err)
                        }
                        return d.buildState(ctx, in.ServiceID, in.ReleaseID, current, ups, "already converged"), nil
                }
        }

        // Old containers = everything NOT matching the desired (release,hash).
        oldIDs := []string{}
        for _, c := range existing {
                if c.Labels[labelRelease] != in.ReleaseID || c.Labels[labelConfig] != hash {
                        oldIDs = append(oldIDs, c.ID)
                }
        }
        // Also clear any partial/stale desired containers to start clean.
        for _, c := range current {
                oldIDs = append(oldIDs, c.ID)
        }

        // Roll out new containers.
        d.logf("reconcile service=%s release=%s replicas=%d: starting new containers", in.ServiceID, shortID(in.ReleaseID), in.Replicas)
        var newIDs []string
        var upstreams []string
        for i := 0; i < in.Replicas; i++ {
                id, err := d.runReplica(ctx, in, hash, i)
                if err != nil {
                        d.drainAndRemove(ctx, newIDs) // abort: remove partial rollout
                        return ServiceState{}, fmt.Errorf("start replica %d: %w", i, err)
                }
                newIDs = append(newIDs, id)
        }

        // Health gate.
        for _, id := range newIDs {
                ip, err := d.waitHealthy(ctx, id, in.Network, in.ContainerPort, in.HealthPath)
                if err != nil {
                        d.logf("reconcile service=%s ABORT: health check failed: %v", in.ServiceID, err)
                        d.drainAndRemove(ctx, newIDs) // abort new rollout, keep last-good serving
                        return ServiceState{}, fmt.Errorf("health gate failed, aborted (last-good preserved): %w", err)
                }
                upstreams = append(upstreams, net.JoinHostPort(ip, strconv.Itoa(in.ContainerPort)))
        }

        // Atomically swap the nginx upstream to the new containers.
        if err := d.router.UpdateService(in.ServiceID, in.Hostnames, upstreams); err != nil {
                d.drainAndRemove(ctx, newIDs)
                return ServiceState{}, fmt.Errorf("route swap: %w", err)
        }

        // Drain and remove the old release's containers.
        if len(oldIDs) > 0 {
                d.logf("reconcile service=%s: draining %d old container(s)", in.ServiceID, len(oldIDs))
                d.drainAndRemove(ctx, oldIDs)
        }

        running, _ := d.listContainers(ctx, in.ServiceID, false)
        return d.buildState(ctx, in.ServiceID, in.ReleaseID, running, upstreams, "rolling deploy complete"), nil
}

func (d *DockerBackend) ensureImage(ctx context.Context, ref string) error {
        // If the image exists locally, use it (covers locally-built release images).
        _, _, err := d.cli.ImageInspectWithRaw(ctx, ref)
        if err == nil {
                return nil
        }
        d.logf("pulling image %s", ref)
        rc, perr := d.cli.ImagePull(ctx, ref, image.PullOptions{})
        if perr != nil {
                return perr
        }
        defer rc.Close()
        _, _ = io.Copy(io.Discard, rc)
        return nil
}

func (d *DockerBackend) collectUpstreams(ctx context.Context, cs []types.Container, netName string, port int, health string) ([]string, bool) {
        var ups []string
        healthy := true
        for _, c := range cs {
                ip, err := d.containerIP(ctx, c.ID, netName)
                if err != nil {
                        healthy = false
                        continue
                }
                if !httpHealthy(ip, port, defaultPath(health)) {
                        healthy = false
                        continue
                }
                ups = append(ups, net.JoinHostPort(ip, strconv.Itoa(port)))
        }
        if len(ups) == 0 {
                healthy = false
        }
        return ups, healthy
}

func (d *DockerBackend) buildState(ctx context.Context, serviceID, releaseID string, cs []types.Container, ups []string, msg string) ServiceState {
        st := ServiceState{ServiceID: serviceID, ReleaseID: releaseID, Upstreams: ups, Message: msg, Healthy: len(ups) > 0}
        for _, c := range cs {
                ip, _ := d.containerIP(ctx, c.ID, firstNetwork(c))
                port, _ := strconv.Atoi(c.Labels[labelPort])
                st.Replicas = append(st.Replicas, ReplicaState{
                        ContainerID: shortID(c.ID),
                        Name:        strings.TrimPrefix(firstName(c.Names), "/"),
                        IP:          ip,
                        Port:        port,
                        Status:      c.State,
                        Healthy:     c.State == "running",
                })
        }
        return st
}

// ---- Scale ----

func (d *DockerBackend) Scale(ctx context.Context, serviceID string, replicas int) error {
        d.mu.Lock()
        defer d.mu.Unlock()
        if replicas < 0 {
                return fmt.Errorf("replicas must be >= 0")
        }
        existing, err := d.listContainers(ctx, serviceID, true)
        if err != nil {
                return err
        }
        if len(existing) == 0 {
                return fmt.Errorf("service %s has no running release to scale", serviceID)
        }
        // Use an existing container as the template.
        tmpl, err := d.cli.ContainerInspect(ctx, existing[0].ID)
        if err != nil {
                return err
        }
        labels := tmpl.Config.Labels
        port, _ := strconv.Atoi(labels[labelPort])
        netName := ""
        if tmpl.NetworkSettings != nil {
                for n := range tmpl.NetworkSettings.Networks {
                        netName = n
                        break
                }
        }
        in := Intent{
                ServiceID:     serviceID,
                ServiceSlug:   labels[labelSlug],
                ProjectID:     labels[labelProject],
                ReleaseID:     labels[labelRelease],
                Image:         tmpl.Config.Image,
                Replicas:      replicas,
                Env:           parseEnv(tmpl.Config.Env),
                Network:       netName,
                ContainerPort: port,
                HealthPath:    labels[labelHealth],
                Hostnames:     splitNonEmpty(labels[labelHosts], ","),
        }
        hash := labels[labelConfig]

        // Keep only running containers of the active release/hash.
        active := []types.Container{}
        for _, c := range existing {
                if c.Labels[labelRelease] == in.ReleaseID && c.Labels[labelConfig] == hash && c.State == "running" {
                        active = append(active, c)
                }
        }

        if replicas > len(active) {
                for i := len(active); i < replicas; i++ {
                        id, err := d.runReplica(ctx, in, hash, i)
                        if err != nil {
                                return err
                        }
                        if _, err := d.waitHealthy(ctx, id, in.Network, in.ContainerPort, in.HealthPath); err != nil {
                                d.drainAndRemove(ctx, []string{id})
                                return fmt.Errorf("new replica unhealthy: %w", err)
                        }
                }
        } else if replicas < len(active) {
                remove := []string{}
                for _, c := range active[replicas:] {
                        remove = append(remove, c.ID)
                }
                d.drainAndRemove(ctx, remove)
        }

        // Rebuild upstream from remaining healthy containers.
        running, _ := d.listContainers(ctx, serviceID, false)
        ups, _ := d.collectUpstreams(ctx, running, in.Network, in.ContainerPort, in.HealthPath)
        return d.router.UpdateService(serviceID, in.Hostnames, ups)
}

// ---- Rollback ----

// IntentResolver lets the backend fetch the full Intent for a prior release.
// The controller sets this so Rollback honors the Backend interface signature
// while still producing a correct, env-complete rollout.
type IntentResolver func(ctx context.Context, serviceID, releaseID string) (Intent, error)

// SetIntentResolver wires the resolver used by Rollback.
func (d *DockerBackend) SetIntentResolver(r IntentResolver) { d.resolver = r }

func (d *DockerBackend) Rollback(ctx context.Context, serviceID, releaseID string) error {
        if d.resolver == nil {
                return fmt.Errorf("rollback unavailable: no intent resolver configured")
        }
        in, err := d.resolver(ctx, serviceID, releaseID)
        if err != nil {
                return fmt.Errorf("resolve release %s: %w", releaseID, err)
        }
        _, err = d.Reconcile(ctx, in)
        return err
}

// ---- Destroy ----

func (d *DockerBackend) Destroy(ctx context.Context, serviceID string) error {
        d.mu.Lock()
        defer d.mu.Unlock()
        existing, err := d.listContainers(ctx, serviceID, true)
        if err != nil {
                return err
        }
        ids := make([]string, 0, len(existing))
        for _, c := range existing {
                ids = append(ids, c.ID)
        }
        d.drainAndRemove(ctx, ids)
        return d.router.RemoveService(serviceID)
}

// ---- Logs ----

func (d *DockerBackend) Logs(ctx context.Context, serviceID string, follow bool) (io.ReadCloser, error) {
        cs, err := d.listContainers(ctx, serviceID, true)
        if err != nil {
                return nil, err
        }
        if len(cs) == 0 {
                return nil, fmt.Errorf("no containers for service %s", serviceID)
        }
        pr, pw := io.Pipe()
        var wg sync.WaitGroup
        for _, c := range cs {
                wg.Add(1)
                name := strings.TrimPrefix(firstName(c.Names), "/")
                go func(id, prefix string) {
                        defer wg.Done()
                        rc, err := d.cli.ContainerLogs(ctx, id, container.LogsOptions{
                                ShowStdout: true, ShowStderr: true, Follow: follow, Tail: "200", Timestamps: false,
                        })
                        if err != nil {
                                fmt.Fprintf(pw, "[%s] log error: %v\n", prefix, err)
                                return
                        }
                        defer rc.Close()
                        // Demux docker's multiplexed stream into a prefixed writer.
                        pfx := &prefixWriter{w: pw, prefix: "[" + prefix + "] "}
                        _, _ = stdcopy.StdCopy(pfx, pfx, rc)
                }(c.ID, name)
        }
        go func() { wg.Wait(); pw.Close() }()
        return pr, nil
}

// ---- Metrics ----

func (d *DockerBackend) Metrics(ctx context.Context, serviceID string) (ResourceStats, error) {
        cs, err := d.listContainers(ctx, serviceID, false)
        if err != nil {
                return ResourceStats{}, err
        }
        out := ResourceStats{ServiceID: serviceID}
        for _, c := range cs {
                rs, err := d.oneShotStats(ctx, c.ID)
                if err != nil {
                        continue
                }
                rs.Name = strings.TrimPrefix(firstName(c.Names), "/")
                out.Replicas = append(out.Replicas, rs)
                out.CPUPercent += rs.CPUPercent
                out.MemUsedBytes += rs.MemUsedBytes
                if rs.MemLimitBytes > out.MemLimitBytes {
                        out.MemLimitBytes = rs.MemLimitBytes
                }
        }
        return out, nil
}

type dockerStats struct {
        CPUStats struct {
                CPUUsage struct {
                        TotalUsage uint64 `json:"total_usage"`
                } `json:"cpu_usage"`
                SystemUsage uint64 `json:"system_cpu_usage"`
                OnlineCPUs  uint32 `json:"online_cpus"`
        } `json:"cpu_stats"`
        PreCPUStats struct {
                CPUUsage struct {
                        TotalUsage uint64 `json:"total_usage"`
                } `json:"cpu_usage"`
                SystemUsage uint64 `json:"system_cpu_usage"`
        } `json:"precpu_stats"`
        MemoryStats struct {
                Usage uint64 `json:"usage"`
                Limit uint64 `json:"limit"`
                Stats struct {
                        Cache uint64 `json:"cache"`
                } `json:"stats"`
        } `json:"memory_stats"`
}

func (d *DockerBackend) oneShotStats(ctx context.Context, id string) (ReplicaStats, error) {
        resp, err := d.cli.ContainerStatsOneShot(ctx, id)
        if err != nil {
                return ReplicaStats{}, err
        }
        defer resp.Body.Close()
        var s dockerStats
        if err := json.NewDecoder(resp.Body).Decode(&s); err != nil {
                return ReplicaStats{}, err
        }
        cpu := 0.0
        cpuDelta := float64(s.CPUStats.CPUUsage.TotalUsage) - float64(s.PreCPUStats.CPUUsage.TotalUsage)
        sysDelta := float64(s.CPUStats.SystemUsage) - float64(s.PreCPUStats.SystemUsage)
        cpus := float64(s.CPUStats.OnlineCPUs)
        if cpus == 0 {
                cpus = 1
        }
        if sysDelta > 0 && cpuDelta > 0 {
                cpu = (cpuDelta / sysDelta) * cpus * 100.0
        }
        memUsed := s.MemoryStats.Usage
        if s.MemoryStats.Stats.Cache < memUsed {
                memUsed -= s.MemoryStats.Stats.Cache
        }
        return ReplicaStats{
                ContainerID:   shortID(id),
                CPUPercent:    cpu,
                MemUsedBytes:  memUsed,
                MemLimitBytes: s.MemoryStats.Limit,
        }, nil
}

// ---- small utilities ----

type prefixWriter struct {
        w      io.Writer
        prefix string
        mu     sync.Mutex
}

func (p *prefixWriter) Write(b []byte) (int, error) {
        p.mu.Lock()
        defer p.mu.Unlock()
        lines := strings.SplitAfter(string(b), "\n")
        for _, l := range lines {
                if l == "" {
                        continue
                }
                if _, err := io.WriteString(p.w, p.prefix+l); err != nil {
                        return 0, err
                }
        }
        return len(b), nil
}

func parseEnv(env []string) map[string]string {
        m := make(map[string]string, len(env))
        for _, e := range env {
                kv := strings.SplitN(e, "=", 2)
                if len(kv) == 2 {
                        m[kv[0]] = kv[1]
                }
        }
        return m
}

func splitNonEmpty(s, sep string) []string {
        if s == "" {
                return nil
        }
        var out []string
        for _, p := range strings.Split(s, sep) {
                if p != "" {
                        out = append(out, p)
                }
        }
        return out
}

// releaseToken produces a short alphanumeric token from a release id for use
// in container names (no underscores, so names stay parseable/readable).
func releaseToken(releaseID string) string {
        t := strings.TrimPrefix(releaseID, "rel_")
        t = strings.ReplaceAll(t, "_", "")
        if len(t) > 8 {
                t = t[:8]
        }
        return t
}

func defaultPath(p string) string {
        if p == "" {
                return "/"
        }
        return p
}

func firstName(names []string) string {
        if len(names) > 0 {
                return names[0]
        }
        return ""
}

func firstNetwork(c types.Container) string {
        if c.NetworkSettings != nil {
                for name := range c.NetworkSettings.Networks {
                        return name
                }
        }
        return ""
}

func shortID(id string) string {
        if len(id) > 12 {
                return id[:12]
        }
        return id
}

func sanitizeName(s string) string {
        s = strings.ToLower(s)
        var b strings.Builder
        for _, r := range s {
                if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
                        b.WriteRune(r)
                } else {
                        b.WriteRune('_')
                }
        }
        return b.String()
}
