package fleet

import (
	"context"
	"fmt"
	"io"
	"net"
	"strconv"

	"github.com/flotilla-paas/flotilla-core/internal/backend"
	"github.com/flotilla-paas/flotilla-core/internal/store"
)

type FleetBackend struct {
	local       backend.Backend
	st          store.Store
	hub         *Hub
	router      backend.Upstreamer
	localNodeID store.NodeID
	logf        func(string, ...any)
}

func NewFleetBackend(local backend.Backend, st store.Store, hub *Hub, router backend.Upstreamer, localNodeID store.NodeID, logf func(string, ...any)) *FleetBackend {
	if logf == nil {
		logf = func(string, ...any) {}
	}
	if localNodeID == "" {
		localNodeID = store.LocalNodeID
	}
	return &FleetBackend{local: local, st: st, hub: hub, router: router, localNodeID: localNodeID, logf: logf}
}

func (f *FleetBackend) serviceNode(ctx context.Context, sid store.ServiceID) (store.NodeID, error) {
	sv, err := f.st.GetService(ctx, sid)
	if err != nil {
		return "", err
	}
	if sv.NodeID == "" || sv.NodeID == f.localNodeID {
		return f.localNodeID, nil
	}
	return sv.NodeID, nil
}

func (f *FleetBackend) isLocal(nodeID store.NodeID) bool {
	return nodeID == "" || nodeID == f.localNodeID
}

func (f *FleetBackend) reconcile(ctx context.Context, in backend.Intent) (backend.ServiceState, error) {
	if f.isLocal(in.NodeID) {
		return f.local.Reconcile(ctx, in)
	}
	var state backend.ServiceState
	if err := f.hub.Call(ctx, in.NodeID, MethodReconcile, in, &state); err != nil {
		return backend.ServiceState{}, err
	}
	node, err := f.st.GetNode(ctx, in.NodeID)
	if err != nil {
		return backend.ServiceState{}, err
	}
	if !validNodeAddress(node.Address) || node.ProxyPort < 1 || node.ProxyPort > 65535 {
		return backend.ServiceState{}, fmt.Errorf("node %s has no reachable proxy address", node.ID)
	}
	upstream := net.JoinHostPort(node.Address, strconv.Itoa(node.ProxyPort))
	if f.router != nil {
		if err := f.router.UpdateService(in.ServiceID, in.Hostnames, []string{upstream}); err != nil {
			return backend.ServiceState{}, fmt.Errorf("control-plane route: %w", err)
		}
	}
	state.Upstreams = []string{upstream}
	return state, nil
}

func (f *FleetBackend) Reconcile(ctx context.Context, intent backend.Intent) (backend.ServiceState, error) {
	return f.reconcile(ctx, intent)
}

func (f *FleetBackend) Scale(ctx context.Context, intent backend.Intent) error {
	if f.isLocal(intent.NodeID) {
		return f.local.Scale(ctx, intent)
	}
	return f.hub.Call(ctx, intent.NodeID, MethodScale, intent, nil)
}

func (f *FleetBackend) Logs(ctx context.Context, sid store.ServiceID, follow bool) (io.ReadCloser, error) {
	return f.LogsOptions(ctx, sid, backend.LogOptions{Follow: follow, Tail: 200})
}

func (f *FleetBackend) LogsOptions(ctx context.Context, sid store.ServiceID, opts backend.LogOptions) (io.ReadCloser, error) {
	nodeID, err := f.serviceNode(ctx, sid)
	if err != nil {
		return nil, err
	}
	if f.isLocal(nodeID) {
		if lb, ok := f.local.(backend.LogOptionsBackend); ok {
			return lb.LogsOptions(ctx, sid, opts)
		}
		return f.local.Logs(ctx, sid, opts.Follow)
	}
	return f.hub.CallStream(ctx, nodeID, MethodLogs, LogRequest{ServiceID: sid, Follow: opts.Follow, Tail: opts.Tail, Since: opts.Since})
}

func (f *FleetBackend) Metrics(ctx context.Context, sid store.ServiceID) (backend.ResourceStats, error) {
	nodeID, err := f.serviceNode(ctx, sid)
	if err != nil {
		return backend.ResourceStats{}, err
	}
	if f.isLocal(nodeID) {
		return f.local.Metrics(ctx, sid)
	}
	var stats backend.ResourceStats
	if err := f.hub.Call(ctx, nodeID, MethodMetrics, ServiceRequest{ServiceID: sid}, &stats); err != nil {
		return backend.ResourceStats{}, err
	}
	return stats, nil
}

func (f *FleetBackend) Rollback(ctx context.Context, sid store.ServiceID, rid store.ReleaseID) error {
	nodeID, err := f.serviceNode(ctx, sid)
	if err != nil {
		return err
	}
	if f.isLocal(nodeID) {
		return f.local.Rollback(ctx, sid, rid)
	}
	return fmt.Errorf("remote rollback requires a resolved release intent")
}

func (f *FleetBackend) Destroy(ctx context.Context, sid store.ServiceID) error {
	nodeID, err := f.serviceNode(ctx, sid)
	if err != nil {
		return err
	}
	if f.isLocal(nodeID) {
		return f.local.Destroy(ctx, sid)
	}
	if err := f.hub.Call(ctx, nodeID, MethodDestroy, ServiceRequest{ServiceID: sid}, nil); err != nil {
		return err
	}
	if f.router != nil {
		if err := f.router.RemoveService(sid); err != nil {
			return err
		}
	}
	return nil
}

func (f *FleetBackend) RemoveNetwork(ctx context.Context, name string) error {
	if err := f.local.RemoveNetwork(ctx, name); err != nil {
		return err
	}
	nodes, err := f.st.ListNodes(ctx)
	if err != nil {
		return err
	}
	for _, node := range nodes {
		if node.IsLocal {
			continue
		}
		if !f.hub.Online(node.ID) {
			f.logf("skip network cleanup on offline node %s", node.ID)
			continue
		}
		if err := f.hub.Call(ctx, node.ID, MethodRemoveNetwork, NetworkRequest{Name: name}, nil); err != nil {
			return err
		}
	}
	return nil
}

func (f *FleetBackend) ArchiveVolume(ctx context.Context, spec backend.VolumeSpec, dst io.Writer) error {
	nodeID, err := f.serviceNode(ctx, spec.ServiceID)
	if err != nil {
		return err
	}
	if f.isLocal(nodeID) {
		return f.local.ArchiveVolume(ctx, spec, dst)
	}
	rc, err := f.hub.CallStream(ctx, nodeID, MethodArchiveVolume, spec)
	if err != nil {
		return err
	}
	defer func() { ignoreErr(rc.Close()) }()
	_, err = io.Copy(dst, rc)
	return err
}

func (f *FleetBackend) RestoreVolume(ctx context.Context, spec backend.VolumeSpec, src io.Reader) error {
	nodeID, err := f.serviceNode(ctx, spec.ServiceID)
	if err != nil {
		return err
	}
	if f.isLocal(nodeID) {
		return f.local.RestoreVolume(ctx, spec, src)
	}
	return f.hub.Upload(ctx, nodeID, MethodRestoreVolume, spec, src)
}

func (f *FleetBackend) DeleteVolume(ctx context.Context, spec backend.VolumeSpec) error {
	nodeID, err := f.serviceNode(ctx, spec.ServiceID)
	if err != nil {
		return err
	}
	if f.isLocal(nodeID) {
		return f.local.DeleteVolume(ctx, spec)
	}
	return f.hub.Call(ctx, nodeID, MethodDeleteVolume, spec, nil)
}
