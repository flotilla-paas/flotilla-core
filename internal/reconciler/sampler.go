package reconciler

import (
	"context"
	"sync"
	"time"

	"github.com/flotilla-paas/flotilla-core/internal/backend"
	"github.com/flotilla-paas/flotilla-core/internal/store"
)

const (
	defaultSampleInterval  = 15 * time.Second
	defaultSampleRetention = 24 * time.Hour
)

type MetricsSampler struct {
	st        store.Store
	be        backend.Backend
	logf      func(string, ...any)
	interval  time.Duration
	retention time.Duration
	mu        sync.Mutex
	cancel    context.CancelFunc
	done      chan struct{}
}

func NewMetricsSampler(st store.Store, be backend.Backend, logf func(string, ...any)) *MetricsSampler {
	return NewMetricsSamplerWithInterval(st, be, defaultSampleInterval, defaultSampleRetention, logf)
}

func NewMetricsSamplerWithInterval(st store.Store, be backend.Backend, interval, retention time.Duration, logf func(string, ...any)) *MetricsSampler {
	if logf == nil {
		logf = func(string, ...any) {}
	}
	if interval <= 0 {
		interval = defaultSampleInterval
	}
	if retention <= 0 {
		retention = defaultSampleRetention
	}
	return &MetricsSampler{st: st, be: be, logf: logf, interval: interval, retention: retention}
}

func (s *MetricsSampler) Start(ctx context.Context) {
	s.mu.Lock()
	if s.done != nil {
		s.mu.Unlock()
		return
	}
	runCtx, cancel := context.WithCancel(ctx)
	s.cancel = cancel
	done := make(chan struct{})
	s.done = done
	s.mu.Unlock()
	go func() {
		defer close(done)
		if err := s.SampleAt(runCtx, time.Now().UTC()); err != nil {
			s.logf("metrics sample: %v", err)
		}
		ticker := time.NewTicker(s.interval)
		defer ticker.Stop()
		for {
			select {
			case <-runCtx.Done():
				return
			case <-ticker.C:
				if err := s.SampleAt(runCtx, time.Now().UTC()); err != nil {
					s.logf("metrics sample: %v", err)
				}
			}
		}
	}()
}

func (s *MetricsSampler) Stop() {
	s.mu.Lock()
	cancel := s.cancel
	done := s.done
	s.cancel = nil
	s.mu.Unlock()
	if cancel == nil {
		return
	}
	cancel()
	<-done
}

func (s *MetricsSampler) SampleOnce(ctx context.Context) error {
	return s.SampleAt(ctx, time.Now().UTC())
}

func (s *MetricsSampler) SampleAt(ctx context.Context, now time.Time) error {
	svcs, err := s.st.ListAllServices(ctx)
	if err != nil {
		return err
	}
	for _, sv := range svcs {
		st, err := s.be.Metrics(ctx, sv.ID)
		if err != nil {
			s.logf("metrics sample %s: %v", sv.ID, err)
			continue
		}
		if len(st.Replicas) == 0 {
			continue
		}
		sample := &store.MetricSample{
			ServiceID:      sv.ID,
			SampledAt:      now.UTC(),
			CPUPercent:     st.CPUPercent,
			MemUsedBytes:   st.MemUsedBytes,
			MemLimitBytes:  st.MemLimitBytes,
			NetworkRXBytes: st.NetworkRXBytes,
			NetworkTXBytes: st.NetworkTXBytes,
			RestartCount:   st.RestartCount,
		}
		if err := s.st.CreateMetricSample(ctx, sample); err != nil {
			s.logf("metrics insert %s: %v", sv.ID, err)
		}
	}
	if _, err := s.st.DeleteMetricSamplesBefore(ctx, now.Add(-s.retention)); err != nil {
		return err
	}
	return nil
}
