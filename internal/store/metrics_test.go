package store

import (
	"context"
	"testing"
	"time"
)

func TestMetricSamplesStorageAndPruning(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)
	_, sv := seedService(t, st)
	base := time.Now().UTC().Truncate(time.Second)
	samples := []*MetricSample{
		{ServiceID: sv.ID, SampledAt: base.Add(-2 * time.Hour), CPUPercent: 1.5, MemUsedBytes: 10, MemLimitBytes: 100, NetworkRXBytes: 7, NetworkTXBytes: 8, RestartCount: 1},
		{ServiceID: sv.ID, SampledAt: base.Add(-time.Hour), CPUPercent: 2.5, MemUsedBytes: 20, MemLimitBytes: 200, NetworkRXBytes: 9, NetworkTXBytes: 10, RestartCount: 2},
		{ServiceID: sv.ID, SampledAt: base, CPUPercent: 3.5, MemUsedBytes: 30, MemLimitBytes: 300, NetworkRXBytes: 11, NetworkTXBytes: 12, RestartCount: 3},
	}
	for _, m := range samples {
		if err := st.CreateMetricSample(ctx, m); err != nil {
			t.Fatalf("create sample: %v", err)
		}
		if m.ID == 0 {
			t.Fatal("sample missing generated id")
		}
	}
	got, err := st.ListMetricSamples(ctx, sv.ID, base.Add(-90*time.Minute), base)
	if err != nil {
		t.Fatalf("list samples: %v", err)
	}
	if len(got) != 2 || !got[0].SampledAt.Equal(base.Add(-time.Hour)) || got[1].CPUPercent != 3.5 {
		t.Fatalf("range samples = %+v", got)
	}
	deleted, err := st.DeleteMetricSamplesBefore(ctx, base.Add(-90*time.Minute))
	if err != nil {
		t.Fatalf("prune samples: %v", err)
	}
	if deleted != 1 {
		t.Fatalf("deleted = %d, want 1", deleted)
	}
	remaining, err := st.ListMetricSamples(ctx, sv.ID, base.Add(-24*time.Hour), base)
	if err != nil {
		t.Fatalf("list remaining: %v", err)
	}
	if len(remaining) != 2 {
		t.Fatalf("remaining = %d, want 2", len(remaining))
	}
	if err := st.DeleteService(ctx, sv.ID); err != nil {
		t.Fatalf("delete service: %v", err)
	}
	after, err := st.ListMetricSamples(ctx, sv.ID, base.Add(-24*time.Hour), base)
	if err != nil {
		t.Fatalf("list after delete: %v", err)
	}
	if len(after) != 0 {
		t.Fatalf("samples remain after service delete: %d", len(after))
	}
}
