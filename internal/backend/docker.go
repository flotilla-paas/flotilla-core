package backend

import (
	"bytes"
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
	"github.com/docker/docker/api/types/mount"
	"github.com/docker/docker/api/types/network"
	"github.com/docker/docker/api/types/volume"
	"github.com/docker/docker/client"
	"github.com/docker/docker/errdefs"
	"github.com/docker/docker/pkg/stdcopy"
	"github.com/flotilla-paas/flotilla-core/internal/persistence"
	"github.com/flotilla-paas/flotilla-core/internal/store"
)

const (
	labelService  = "flotilla.service"
	labelSlug     = "flotilla.slug"
	labelRelease  = "flotilla.release"
	labelProject  = "flotilla.project"
	labelEnv      = "flotilla.environment"
	labelPort     = "flotilla.port"
	labelHealth   = "flotilla.health"
	labelHosts    = "flotilla.hostnames"
	labelConfig   = "flotilla.confighash"
	labelManaged  = "flotilla.managed"
	labelVolume   = "flotilla.volume"
	helperImage   = "alpine:3.20@sha256:d9e853e87e55526f6b2917df91a2115c36dd7c696a35be12163d44e6e2a4b6bc"
	healthTimeout = 60 * time.Second
	drainGrace    = 10
)

type Upstreamer interface {
	UpdateService(sid store.ServiceID, hostnames []string, upstreams []string) error
	RemoveService(sid store.ServiceID) error
}

type DockerBackend struct {
	cli      *client.Client
	router   Upstreamer
	logf     func(string, ...any)
	resolver IntentResolver
	mu       sync.Mutex
}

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

func configHash(env map[string]string, image string, port int, cmd []string, dataPath string) string {
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	h := sha256.New()
	if _, err := fmt.Fprintf(h, "img=%s;port=%d;cmd=%s;path=%s;", image, port, strings.Join(cmd, " "), dataPath); err != nil {
		return ""
	}
	for _, k := range keys {
		if _, err := fmt.Fprintf(h, "%s=%s;", k, env[k]); err != nil {
			return ""
		}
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

func (d *DockerBackend) listContainers(ctx context.Context, sid store.ServiceID, all bool) ([]types.Container, error) {
	return d.cli.ContainerList(ctx, container.ListOptions{
		All:     all,
		Filters: filters.NewArgs(filters.Arg("label", labelService+"="+string(sid))),
	})
}

func (d *DockerBackend) containerIP(ctx context.Context, cid ContainerID, netName string) (string, error) {
	insp, err := d.cli.ContainerInspect(ctx, string(cid))
	if err != nil {
		return "", err
	}
	if insp.NetworkSettings != nil {
		if n, ok := insp.NetworkSettings.Networks[netName]; ok && n.IPAddress != "" {
			return n.IPAddress, nil
		}
	}
	return "", fmt.Errorf("no IP for container %s on network %s", string(cid)[:12], netName)
}

func managedHostConfig() *container.HostConfig {
	return &container.HostConfig{
		RestartPolicy: container.RestartPolicy{Name: container.RestartPolicyUnlessStopped},
		LogConfig: container.LogConfig{
			Type:   "json-file",
			Config: map[string]string{"max-size": "10m", "max-file": "5"},
		},
	}
}

func (d *DockerBackend) runReplica(ctx context.Context, in Intent, hash string, idx int) (string, error) {
	name := fmt.Sprintf("flotilla_%s_%s_%s_%d", sanitizeName(in.ServiceSlug), releaseToken(in.ReleaseID), hash[:8], idx)
	labels := map[string]string{
		labelManaged: "true",
		labelService: string(in.ServiceID),
		labelSlug:    in.ServiceSlug,
		labelRelease: string(in.ReleaseID),
		labelProject: string(in.ProjectID),
		labelEnv:     string(in.EnvironmentID),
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
	hostCfg := managedHostConfig()
	if in.DataPath != "" {
		hostCfg.Mounts = []mount.Mount{{
			Type:   mount.TypeVolume,
			Source: persistence.VolumeName(in.ServiceID),
			Target: in.DataPath,
		}}
	}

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

func (d *DockerBackend) waitHealthy(ctx context.Context, cid ContainerID, netName string, port int, path string) (string, error) {
	deadline := time.Now().Add(healthTimeout)
	if path == "" {
		path = "/"
	}
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	var lastErr error
	for time.Now().Before(deadline) {

		insp, err := d.cli.ContainerInspect(ctx, string(cid))
		if err != nil {
			return "", err
		}
		if insp.State != nil && !insp.State.Running {
			return "", fmt.Errorf("container exited during health check (status=%s)", insp.State.Status)
		}
		ip, err := d.containerIP(ctx, cid, netName)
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

	conn, err := net.DialTimeout("tcp", addr, 2*time.Second)
	if err != nil {
		return false
	}
	if err := conn.Close(); err != nil {
		return false
	}
	cl := &http.Client{Timeout: 3 * time.Second}
	resp, err := cl.Get("http://" + addr + path)
	if err != nil {
		return true
	}
	defer func() {
		if err := resp.Body.Close(); err != nil {
			return
		}
	}()
	if _, err := io.Copy(io.Discard, io.LimitReader(resp.Body, 1024)); err != nil {
		return false
	}
	return resp.StatusCode < 500
}

func (d *DockerBackend) drainAndRemove(ctx context.Context, ids []string) {
	grace := drainGrace
	for _, id := range ids {
		if err := d.cli.ContainerStop(ctx, id, container.StopOptions{Timeout: &grace}); err != nil {
			d.logf("stop container %s: %v", shortID(id), err)
		}
		if err := d.cli.ContainerRemove(ctx, id, container.RemoveOptions{Force: true}); err != nil {
			d.logf("remove container %s: %v", shortID(id), err)
		}
	}
}

func (d *DockerBackend) Reconcile(ctx context.Context, in Intent) (ServiceState, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.reconcileLocked(ctx, in)
}

func containerIndex(c types.Container) int {
	name := strings.TrimPrefix(firstName(c.Names), "/")
	parts := strings.Split(name, "_")
	if len(parts) < 2 {
		return -1
	}
	idx, err := strconv.Atoi(parts[len(parts)-1])
	if err != nil {
		return -1
	}
	return idx
}

func (d *DockerBackend) reconcileLocked(ctx context.Context, in Intent) (ServiceState, error) {
	if in.Replicas < 1 {
		return ServiceState{}, fmt.Errorf("replicas must be >= 1")
	}
	hash := configHash(in.Env, in.Image, in.ContainerPort, in.Command, in.DataPath)
	if err := d.ensureNetwork(ctx, in.Network); err != nil {
		return ServiceState{}, fmt.Errorf("ensure network: %w", err)
	}
	if in.DataPath != "" {
		if err := d.ensureVolume(ctx, in); err != nil {
			return ServiceState{}, fmt.Errorf("ensure volume: %w", err)
		}
	}
	if err := d.ensureImage(ctx, in.Image); err != nil {
		return ServiceState{}, fmt.Errorf("ensure image %s: %w", in.Image, err)
	}
	digest := in.ImageDigest
	if digest == "" {
		if got, err := d.ImageDigest(ctx, in.Image); err == nil {
			digest = got
		}
	}
	existing, err := d.listContainers(ctx, in.ServiceID, true)
	if err != nil {
		return ServiceState{}, err
	}
	var healthyCurrent []types.Container
	var keptUps []string
	keepCount := in.Replicas
	for _, c := range existing {
		if c.Labels[labelRelease] != string(in.ReleaseID) || c.Labels[labelConfig] != hash || c.State != "running" {
			continue
		}
		ip, err := d.containerIP(ctx, ContainerID(c.ID), in.Network)
		if err != nil || !httpHealthy(ip, in.ContainerPort, defaultPath(in.HealthPath)) {
			continue
		}
		if len(healthyCurrent) < keepCount {
			healthyCurrent = append(healthyCurrent, c)
			keptUps = append(keptUps, net.JoinHostPort(ip, strconv.Itoa(in.ContainerPort)))
		}
	}
	kept := map[string]bool{}
	for _, c := range healthyCurrent {
		kept[c.ID] = true
	}
	if len(healthyCurrent) == in.Replicas {
		if err := d.router.UpdateService(in.ServiceID, in.Hostnames, keptUps); err != nil {
			return ServiceState{}, fmt.Errorf("route: %w", err)
		}
		var stale []string
		for _, c := range existing {
			if !kept[c.ID] {
				stale = append(stale, c.ID)
			}
		}
		if len(stale) > 0 {
			d.drainAndRemove(ctx, stale)
		}
		st := d.buildState(ctx, in.ServiceID, in.ReleaseID, healthyCurrent, keptUps, "already converged")
		st.ImageDigest = digest
		return st, nil
	}
	usedIdx := map[int]bool{}
	for _, c := range existing {
		if c.Labels[labelRelease] != string(in.ReleaseID) || c.Labels[labelConfig] != hash {
			continue
		}
		if idx := containerIndex(c); idx >= 0 {
			usedIdx[idx] = true
		}
	}
	need := in.Replicas - len(healthyCurrent)
	d.logf("reconcile service=%s release=%s replicas=%d: keeping=%d starting=%d", in.ServiceID, shortID(string(in.ReleaseID)), in.Replicas, len(healthyCurrent), need)
	var newIDs []string
	var newUps []string
	for i := 0; i < need; i++ {
		idx := 0
		for usedIdx[idx] {
			idx++
		}
		usedIdx[idx] = true
		id, err := d.runReplica(ctx, in, hash, idx)
		if err != nil {
			d.drainAndRemove(ctx, newIDs)
			return ServiceState{}, fmt.Errorf("start replica %d: %w", idx, err)
		}
		newIDs = append(newIDs, id)
	}
	for _, id := range newIDs {
		ip, err := d.waitHealthy(ctx, ContainerID(id), in.Network, in.ContainerPort, in.HealthPath)
		if err != nil {
			d.logf("reconcile service=%s ABORT: health check failed: %v", in.ServiceID, err)
			d.drainAndRemove(ctx, newIDs)
			return ServiceState{}, fmt.Errorf("health gate failed, aborted (last-good preserved): %w", err)
		}
		newUps = append(newUps, net.JoinHostPort(ip, strconv.Itoa(in.ContainerPort)))
	}
	allUps := append(append([]string{}, keptUps...), newUps...)
	if err := d.router.UpdateService(in.ServiceID, in.Hostnames, allUps); err != nil {
		d.drainAndRemove(ctx, newIDs)
		return ServiceState{}, fmt.Errorf("route swap: %w", err)
	}
	newSet := map[string]bool{}
	for _, id := range newIDs {
		newSet[id] = true
	}
	var oldIDs []string
	for _, c := range existing {
		if !kept[c.ID] && !newSet[c.ID] {
			oldIDs = append(oldIDs, c.ID)
		}
	}
	if len(oldIDs) > 0 {
		d.logf("reconcile service=%s: draining %d old container(s)", in.ServiceID, len(oldIDs))
		d.drainAndRemove(ctx, oldIDs)
	}
	running, err := d.listContainers(ctx, in.ServiceID, false)
	if err != nil {
		return ServiceState{}, err
	}
	st := d.buildState(ctx, in.ServiceID, in.ReleaseID, running, allUps, "rolling deploy complete")
	st.ImageDigest = digest
	return st, nil
}

func (d *DockerBackend) ImageDigest(ctx context.Context, ref string) (string, error) {
	insp, _, err := d.cli.ImageInspectWithRaw(ctx, ref)
	if err != nil {
		return "", err
	}
	if len(insp.RepoDigests) > 0 && insp.RepoDigests[0] != "" {
		return insp.RepoDigests[0], nil
	}
	return insp.ID, nil
}

func (d *DockerBackend) ensureImage(ctx context.Context, ref string) error {

	_, _, err := d.cli.ImageInspectWithRaw(ctx, ref)
	if err == nil {
		return nil
	}
	d.logf("pulling image %s", ref)
	rc, perr := d.cli.ImagePull(ctx, ref, image.PullOptions{})
	if perr != nil {
		return perr
	}
	defer func() {
		if err := rc.Close(); err != nil {
			return
		}
	}()
	if _, err := io.Copy(io.Discard, rc); err != nil {
		return err
	}
	return nil
}

func (d *DockerBackend) buildState(ctx context.Context, sid store.ServiceID, rid store.ReleaseID, cs []types.Container, ups []string, msg string) ServiceState {
	st := ServiceState{ServiceID: sid, ReleaseID: rid, Upstreams: ups, Message: msg, Healthy: len(ups) > 0}
	for _, c := range cs {
		ip := ""
		if gotIP, err := d.containerIP(ctx, ContainerID(c.ID), firstNetwork(c)); err == nil {
			ip = gotIP
		}
		port := 0
		if gotPort, err := strconv.Atoi(c.Labels[labelPort]); err == nil {
			port = gotPort
		}
		st.Replicas = append(st.Replicas, ReplicaState{
			ContainerID: ContainerID(shortID(ContainerID(c.ID))),
			Name:        strings.TrimPrefix(firstName(c.Names), "/"),
			IP:          ip,
			Port:        port,
			Status:      ReplicaStatus(c.State),
			Healthy:     c.State == "running",
		})
	}
	return st
}

func (d *DockerBackend) Scale(ctx context.Context, in Intent) error {
	if in.Replicas < 1 {
		return fmt.Errorf("replicas must be >= 1")
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	_, err := d.reconcileLocked(ctx, in)
	return err
}

type IntentResolver func(ctx context.Context, sid store.ServiceID, rid store.ReleaseID) (Intent, error)

func (d *DockerBackend) SetIntentResolver(r IntentResolver) { d.resolver = r }

func (d *DockerBackend) Rollback(ctx context.Context, sid store.ServiceID, rid store.ReleaseID) error {
	if d.resolver == nil {
		return fmt.Errorf("rollback unavailable: no intent resolver configured")
	}
	in, err := d.resolver(ctx, sid, rid)
	if err != nil {
		return fmt.Errorf("resolve release %s: %w", rid, err)
	}
	_, err = d.Reconcile(ctx, in)
	return err
}

func (d *DockerBackend) ensureVolume(ctx context.Context, in Intent) error {
	name := persistence.VolumeName(in.ServiceID)
	existing, err := d.cli.VolumeInspect(ctx, name)
	if err == nil {
		if owner := existing.Labels[labelService]; owner != "" && owner != string(in.ServiceID) {
			return fmt.Errorf("volume %s belongs to another service", name)
		}
		if existing.Labels[labelService] != string(in.ServiceID) || existing.Labels[labelManaged] != "true" || existing.Labels[labelVolume] != "true" {
			return fmt.Errorf("volume %s is missing service ownership labels", name)
		}
		return nil
	}
	if !errdefs.IsNotFound(err) {
		return err
	}
	labels := map[string]string{
		labelManaged: "true",
		labelVolume:  "true",
		labelService: string(in.ServiceID),
		labelProject: string(in.ProjectID),
		labelEnv:     string(in.EnvironmentID),
	}
	_, err = d.cli.VolumeCreate(ctx, volume.CreateOptions{Name: name, Labels: labels})
	if err != nil && !errdefs.IsConflict(err) {
		return err
	}
	return nil
}

func (d *DockerBackend) helperContainer(ctx context.Context, volumeName, image, command string, stdin bool) (string, error) {
	if image == "" {
		image = helperImage
	}
	if err := d.ensureImage(ctx, image); err != nil {
		return "", fmt.Errorf("ensure helper image: %w", err)
	}
	cfg := &container.Config{
		Image:        image,
		Entrypoint:   []string{"sh", "-c"},
		Cmd:          []string{command},
		AttachStdout: true,
		AttachStderr: true,
		OpenStdin:    stdin,
		StdinOnce:    stdin,
	}
	hostCfg := &container.HostConfig{
		Mounts:      []mount.Mount{{Type: mount.TypeVolume, Source: volumeName, Target: "/data"}},
		NetworkMode: "none",
	}
	resp, err := d.cli.ContainerCreate(ctx, cfg, hostCfg, nil, nil, "")
	if err != nil {
		return "", fmt.Errorf("create helper container: %w", err)
	}
	return resp.ID, nil
}

func (d *DockerBackend) removeHelper(ctx context.Context, containerID ContainerID) {
	if err := d.cli.ContainerRemove(context.WithoutCancel(ctx), string(containerID), container.RemoveOptions{Force: true}); err != nil && !errdefs.IsNotFound(err) {
		d.logf("remove helper container %s: %v", shortID(containerID), err)
	}
}

func (d *DockerBackend) waitHelper(ctx context.Context, containerID ContainerID, waitCh <-chan container.WaitResponse, errCh <-chan error) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case err := <-errCh:
		if err != nil {
			return err
		}
		return fmt.Errorf("helper container wait failed")
	case resp := <-waitCh:
		if resp.Error != nil {
			return fmt.Errorf("helper container failed: %s", resp.Error.Message)
		}
		if resp.StatusCode != 0 {
			return fmt.Errorf("helper container exited with status %d", resp.StatusCode)
		}
		return nil
	}
}

func (d *DockerBackend) ArchiveVolume(ctx context.Context, spec VolumeSpec, dst io.Writer) error {
	containerID, err := d.helperContainer(ctx, spec.Name, helperImage, "tar -C /data -cf - .", false)
	if err != nil {
		return err
	}
	defer d.removeHelper(ctx, ContainerID(containerID))
	attach, err := d.cli.ContainerAttach(ctx, containerID, container.AttachOptions{Stream: true, Stdout: true, Stderr: true})
	if err != nil {
		return fmt.Errorf("attach helper container: %w", err)
	}
	defer attach.Close()
	if err := d.cli.ContainerStart(ctx, containerID, container.StartOptions{}); err != nil {
		return fmt.Errorf("start helper container: %w", err)
	}
	waitCh, errCh := d.cli.ContainerWait(ctx, containerID, container.WaitConditionNotRunning)
	waitDone := make(chan error, 1)
	go func() {
		waitDone <- d.waitHelper(ctx, ContainerID(containerID), waitCh, errCh)
	}()
	var errBuf bytes.Buffer
	copyDone := make(chan error, 1)
	go func() {
		_, copyErr := stdcopy.StdCopy(dst, &errBuf, attach.Reader)
		copyDone <- copyErr
	}()
	var copyFinished, waitFinished bool
	for !copyFinished || !waitFinished {
		select {
		case <-ctx.Done():
			attach.Close()
			return ctx.Err()
		case copyErr := <-copyDone:
			copyFinished = true
			if copyErr != nil {
				attach.Close()
				return fmt.Errorf("read volume archive: %w", copyErr)
			}
		case waitErr := <-waitDone:
			waitFinished = true
			if waitErr != nil {
				attach.Close()
				return waitErr
			}
		}
	}
	return nil
}

func (d *DockerBackend) RestoreVolume(ctx context.Context, spec VolumeSpec, src io.Reader) error {
	containerID, err := d.helperContainer(ctx, spec.Name, helperImage, "find /data -mindepth 1 -maxdepth 1 -exec rm -rf -- {} \\; && tar -C /data -xf -", true)
	if err != nil {
		return err
	}
	defer d.removeHelper(ctx, ContainerID(containerID))
	attach, err := d.cli.ContainerAttach(ctx, containerID, container.AttachOptions{Stream: true, Stdin: true, Stdout: true, Stderr: true})
	if err != nil {
		return fmt.Errorf("attach helper container: %w", err)
	}
	defer attach.Close()
	if err := d.cli.ContainerStart(ctx, containerID, container.StartOptions{}); err != nil {
		return fmt.Errorf("start helper container: %w", err)
	}
	waitCh, errCh := d.cli.ContainerWait(ctx, containerID, container.WaitConditionNotRunning)
	var outBuf bytes.Buffer
	readDone := make(chan error, 1)
	go func() {
		_, readErr := stdcopy.StdCopy(io.Discard, &outBuf, attach.Reader)
		readDone <- readErr
	}()
	writeDone := make(chan error, 1)
	go func() {
		_, copyErr := io.Copy(attach.Conn, src)
		closeErr := attach.CloseWrite()
		if copyErr != nil {
			writeDone <- copyErr
			return
		}
		writeDone <- closeErr
	}()
	waitErr := d.waitHelper(ctx, ContainerID(containerID), waitCh, errCh)
	if waitErr != nil {
		attach.Close()
		return waitErr
	}
	writeErr := <-writeDone
	readErr := <-readDone
	attach.Close()
	if writeErr != nil {
		return fmt.Errorf("stream volume archive: %w", writeErr)
	}
	if readErr != nil {
		return fmt.Errorf("read helper output: %w", readErr)
	}
	return nil
}

func (d *DockerBackend) DeleteVolume(ctx context.Context, spec VolumeSpec) error {
	name := spec.Name
	if name == "" && spec.ServiceID != "" {
		name = persistence.VolumeName(spec.ServiceID)
	}
	if name == "" {
		return nil
	}
	if err := d.cli.VolumeRemove(ctx, name, true); err != nil && !errdefs.IsNotFound(err) {
		return err
	}
	return nil
}

func (d *DockerBackend) Destroy(ctx context.Context, sid store.ServiceID) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	existing, err := d.listContainers(ctx, sid, true)
	if err != nil {
		return err
	}
	ids := make([]string, 0, len(existing))
	for _, c := range existing {
		ids = append(ids, c.ID)
	}
	d.drainAndRemove(ctx, ids)
	return d.router.RemoveService(sid)
}

func (d *DockerBackend) RemoveNetwork(ctx context.Context, name string) error {
	if name == "" {
		return nil
	}
	if err := d.cli.NetworkRemove(ctx, name); err != nil && !errdefs.IsNotFound(err) {
		return err
	}
	return nil
}

func (d *DockerBackend) Logs(ctx context.Context, sid store.ServiceID, follow bool) (io.ReadCloser, error) {
	return d.LogsOptions(ctx, sid, LogOptions{Follow: follow, Tail: 200})
}

func (d *DockerBackend) LogsOptions(ctx context.Context, sid store.ServiceID, opts LogOptions) (io.ReadCloser, error) {
	cs, err := d.listContainers(ctx, sid, true)
	if err != nil {
		return nil, err
	}
	if len(cs) == 0 {
		return nil, fmt.Errorf("no containers for service %s", sid)
	}
	tail := "all"
	if opts.Tail > 0 {
		n := opts.Tail
		if n > 1000 {
			n = 1000
		}
		tail = strconv.Itoa(n)
	}
	logOpts := container.LogsOptions{
		ShowStdout: true, ShowStderr: true, Follow: opts.Follow, Tail: tail, Timestamps: false,
	}
	if !opts.Since.IsZero() {
		logOpts.Since = opts.Since.UTC().Format(time.RFC3339Nano)
	}
	pr, pw := io.Pipe()
	var wg sync.WaitGroup
	for _, c := range cs {
		wg.Add(1)
		name := strings.TrimPrefix(firstName(c.Names), "/")
		go func(cid ContainerID, prefix string) {
			defer wg.Done()
			rc, err := d.cli.ContainerLogs(ctx, string(cid), logOpts)
			if err != nil {
				if _, writeErr := fmt.Fprintf(pw, "[%s] log error: %v\n", prefix, err); writeErr != nil {
					return
				}
				return
			}
			defer func() {
				if err := rc.Close(); err != nil {
					return
				}
			}()
			pfx := &prefixWriter{w: pw, prefix: "[" + prefix + "] "}
			if _, err := stdcopy.StdCopy(pfx, pfx, rc); err != nil {
				if _, writeErr := fmt.Fprintf(pw, "[%s] log stream error: %v\n", prefix, err); writeErr != nil {
					return
				}
			}
		}(ContainerID(c.ID), name)
	}
	go func() {
		wg.Wait()
		if err := pw.Close(); err != nil {
			return
		}
	}()
	return pr, nil
}

func (d *DockerBackend) Metrics(ctx context.Context, sid store.ServiceID) (ResourceStats, error) {
	cs, err := d.listContainers(ctx, sid, false)
	if err != nil {
		return ResourceStats{}, err
	}
	out := ResourceStats{ServiceID: sid}
	for _, c := range cs {
		rs, err := d.oneShotStats(ctx, ContainerID(c.ID))
		if err != nil {
			continue
		}
		rs.Name = strings.TrimPrefix(firstName(c.Names), "/")
		if insp, ierr := d.cli.ContainerInspect(ctx, c.ID); ierr == nil {
			rs.RestartCount = insp.RestartCount
		}
		out.Replicas = append(out.Replicas, rs)
		out.CPUPercent += rs.CPUPercent
		out.MemUsedBytes += rs.MemUsedBytes
		if rs.MemLimitBytes > out.MemLimitBytes {
			out.MemLimitBytes = rs.MemLimitBytes
		}
		out.NetworkRXBytes += rs.NetworkRXBytes
		out.NetworkTXBytes += rs.NetworkTXBytes
		out.RestartCount += rs.RestartCount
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
	Networks map[string]struct {
		RXBytes uint64 `json:"rx_bytes"`
		TXBytes uint64 `json:"tx_bytes"`
	} `json:"networks"`
}

func (d *DockerBackend) oneShotStats(ctx context.Context, cid ContainerID) (ReplicaStats, error) {
	resp, err := d.cli.ContainerStatsOneShot(ctx, string(cid))
	if err != nil {
		return ReplicaStats{}, err
	}
	defer func() {
		if err := resp.Body.Close(); err != nil {
			return
		}
	}()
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
	var rx, tx uint64
	for _, n := range s.Networks {
		rx += n.RXBytes
		tx += n.TXBytes
	}
	return ReplicaStats{
		ContainerID:    ContainerID(shortID(cid)),
		CPUPercent:     cpu,
		MemUsedBytes:   memUsed,
		MemLimitBytes:  s.MemoryStats.Limit,
		NetworkRXBytes: rx,
		NetworkTXBytes: tx,
	}, nil
}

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

func releaseToken(rid store.ReleaseID) string {
	t := strings.TrimPrefix(string(rid), "rel_")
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

func shortID[T ~string](id T) string {
	s := string(id)
	if len(s) > 12 {
		return s[:12]
	}
	return s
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
