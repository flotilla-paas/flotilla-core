package reconciler

import (
	"context"
	"testing"
	"time"

	"github.com/flotilla-paas/flotilla-core/internal/backend"
	"github.com/flotilla-paas/flotilla-core/internal/store"
)

func TestMetricsSamplerRecordsPrunesAndStops(t *testing.T) {
	ctx := context.Background()
	ctrl, be := newTestController(t)
	sv := newTestService(t, ctrl)
	now := time.Now().UTC().Truncate(time.Second)
	st := ctrl.Store()
	old := &store.MetricSample{ServiceID: sv.ID, SampledAt: now.Add(-25 * time.Hour), CPUPercent: 99}
	if err := st.CreateMetricSample(ctx, old); err != nil {
		t.Fatalf("seed old sample: %v", err)
	}
	be.metricsStats = backend.ResourceStats{
		CPUPercent:     42.5,
		MemUsedBytes:   1000,
		MemLimitBytes:  2000,
		NetworkRXBytes: 10,
		NetworkTXBytes: 20,
		RestartCount:   2,
		Replicas:       []backend.ReplicaStats{{ContainerID: backend.ContainerID("c1"), CPUPercent: 42.5, MemUsedBytes: 1000, MemLimitBytes: 2000, NetworkRXBytes: 10, NetworkTXBytes: 20, RestartCount: 2}},
	}
	sampler := NewMetricsSamplerWithInterval(st, be, 5*time.Millisecond, 24*time.Hour, func(string, ...any) {})
	if err := sampler.SampleAt(ctx, now); err != nil {
		t.Fatalf("sample: %v", err)
	}
	got, err := st.ListMetricSamples(ctx, sv.ID, now.Add(-48*time.Hour), now.Add(time.Hour))
	if err != nil {
		t.Fatalf("list samples: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("samples = %d, want 1 after pruning old", len(got))
	}
	sample := got[0]
	if !sample.SampledAt.Equal(now) || sample.CPUPercent != 42.5 || sample.MemUsedBytes != 1000 || sample.MemLimitBytes != 2000 || sample.NetworkRXBytes != 10 || sample.NetworkTXBytes != 20 || sample.RestartCount != 2 {
		t.Fatalf("sample = %+v", sample)
	}

	sampler.Start(ctx)
	time.Sleep(25 * time.Millisecond)
	sampler.Stop()
	sampler.Stop()
	all, err := st.ListMetricSamples(ctx, sv.ID, now.Add(-time.Hour), time.Now().UTC().Add(time.Hour))
	if err != nil {
		t.Fatalf("list after start: %v", err)
	}
	if len(all) < 2 {
		t.Fatalf("periodic samples = %d, want at least 2", len(all))
	}

	be.metricsStats = backend.ResourceStats{}
	before := len(all)
	if err := sampler.SampleAt(ctx, now.Add(time.Minute)); err != nil {
		t.Fatalf("sample stopped service: %v", err)
	}
	after, err := st.ListMetricSamples(ctx, sv.ID, now.Add(-time.Hour), now.Add(2*time.Minute))
	if err != nil {
		t.Fatalf("list after stopped: %v", err)
	}
	if len(after) != before {
		t.Fatalf("stopped service added sample: %d -> %d", before, len(after))
	}
}

func TestMetricsSamplerNormalizesIntervals(t *testing.T) {
	ctx := context.Background()
	ctrl, be := newTestController(t)
	sampler := NewMetricsSamplerWithInterval(ctrl.Store(), be, 0, 0, nil)
	if sampler.interval != defaultSampleInterval || sampler.retention != defaultSampleRetention {
		t.Fatalf("intervals = %v %v", sampler.interval, sampler.retention)
	}
	sampler.Start(ctx)
	sampler.Stop()
}

func TestMetricsSamplerRestartsAndConcurrentStop(t *testing.T) {
	ctx := context.Background()
	ctrl, be := newTestController(t)
	sv := newTestService(t, ctrl)
	be.metricsStats = backend.ResourceStats{
		CPUPercent:     10,
		MemUsedBytes:   100,
		MemLimitBytes:  200,
		NetworkRXBytes: 1,
		NetworkTXBytes: 2,
		RestartCount:   1,
		Replicas:       []backend.ReplicaStats{{ContainerID: backend.ContainerID("c1"), CPUPercent: 10, MemUsedBytes: 100, MemLimitBytes: 200, NetworkRXBytes: 1, NetworkTXBytes: 2, RestartCount: 1}},
	}
	sampler := NewMetricsSamplerWithInterval(ctrl.Store(), be, 2*time.Millisecond, 24*time.Hour, func(string, ...any) {})
	sampler.Start(ctx)
	first := countSamples(t, sampler, ctx, sv.ID, 0)
	if first == 0 {
		t.Fatalf("no initial sample")
	}
	stopDone := make(chan struct{}, 2)
	for i := 0; i < 2; i++ {
		go func() {
			sampler.Stop()
			stopDone <- struct{}{}
		}()
	}
	for i := 0; i < 2; i++ {
		select {
		case <-stopDone:
		case <-time.After(time.Second):
			t.Fatalf("stop did not return")
		}
	}
	sampler.Start(ctx)
	second := countSamples(t, sampler, ctx, sv.ID, first)
	if second <= first {
		t.Fatalf("restart did not sample: %d -> %d", first, second)
	}
	sampler.Stop()
}

func countSamples(t *testing.T, sampler *MetricsSampler, ctx context.Context, sv store.ServiceID, previous int) int {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for {
		samples, err := sampler.st.ListMetricSamples(ctx, sv, time.Now().Add(-time.Hour), time.Now().Add(time.Hour))
		if err != nil {
			t.Fatalf("list samples: %v", err)
		}
		if len(samples) > previous {
			return len(samples)
		}
		if time.Now().After(deadline) {
			return len(samples)
		}
		time.Sleep(2 * time.Millisecond)
	}
}
