package api

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/flotilla-paas/flotilla-core/internal/store"
)

const (
	maxLogLines    = 1000
	defaultLogTail = 200
)

type logQuery struct {
	follow bool
	tail   int
	since  time.Time
	filter string
}

func parseLogQuery(r *http.Request) (logQuery, error) {
	q := r.URL.Query()
	out := logQuery{follow: true, tail: defaultLogTail}
	if raw := strings.TrimSpace(q.Get("follow")); raw != "" {
		switch strings.ToLower(raw) {
		case "true", "1":
			out.follow = true
		case "false", "0":
			out.follow = false
		default:
			return out, fmt.Errorf("follow must be true or false")
		}
	}
	if raw := strings.TrimSpace(q.Get("tail")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 {
			return out, fmt.Errorf("tail must be a positive integer")
		}
		if n > maxLogLines {
			n = maxLogLines
		}
		out.tail = n
	}
	if raw := strings.TrimSpace(q.Get("since")); raw != "" {
		t, err := parseLogSince(raw, time.Now().UTC())
		if err != nil {
			return out, fmt.Errorf("since must be an RFC3339 timestamp or positive duration")
		}
		out.since = t
	}
	out.filter = q.Get("filter")
	if out.filter == "" {
		out.filter = q.Get("q")
	}
	return out, nil
}

func parseLogSince(raw string, now time.Time) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		return t.UTC(), nil
	}
	if t, err := time.Parse(time.RFC3339, raw); err == nil {
		return t.UTC(), nil
	}
	if d, err := time.ParseDuration(raw); err == nil {
		if d <= 0 {
			return time.Time{}, fmt.Errorf("duration must be positive")
		}
		return now.Add(-d).UTC(), nil
	}
	if n, err := strconv.ParseInt(raw, 10, 64); err == nil {
		if n <= 0 {
			return time.Time{}, fmt.Errorf("unix timestamp must be positive")
		}
		return time.Unix(n, 0).UTC(), nil
	}
	return time.Time{}, fmt.Errorf("invalid timestamp")
}

type MetricsRange string

const (
	MetricsRange5m  MetricsRange = "5m"
	MetricsRange1h  MetricsRange = "1h"
	MetricsRange24h MetricsRange = "24h"
)

type metricsRangeSpec struct {
	label  MetricsRange
	window time.Duration
	bucket time.Duration
}

func parseMetricsRange(raw string) (metricsRangeSpec, error) {
	switch strings.TrimSpace(raw) {
	case "", string(MetricsRange5m):
		return metricsRangeSpec{label: MetricsRange5m, window: 5 * time.Minute, bucket: 5 * time.Second}, nil
	case string(MetricsRange1h):
		return metricsRangeSpec{label: MetricsRange1h, window: time.Hour, bucket: time.Minute}, nil
	case string(MetricsRange24h):
		return metricsRangeSpec{label: MetricsRange24h, window: 24 * time.Hour, bucket: 15 * time.Minute}, nil
	default:
		return metricsRangeSpec{}, fmt.Errorf("range must be one of 5m, 1h, 24h")
	}
}

type metricBucket struct {
	sumCPU      float64
	sumMemUsed  float64
	maxMemLimit uint64
	rxBytes     uint64
	txBytes     uint64
	maxRestarts int
	count       int
	sampledAt   time.Time
	networkAt   time.Time
	serviceID   store.ServiceID
}

func downsampleMetricSamples(samples []*store.MetricSample, bucket time.Duration) []*store.MetricSample {
	out := make([]*store.MetricSample, 0)
	if len(samples) == 0 {
		return out
	}
	order := make([]time.Time, 0)
	buckets := map[time.Time]*metricBucket{}
	for _, s := range samples {
		key := s.SampledAt.UTC().Truncate(bucket)
		b := buckets[key]
		if b == nil {
			b = &metricBucket{sampledAt: key, serviceID: s.ServiceID}
			buckets[key] = b
			order = append(order, key)
		}
		b.sumCPU += s.CPUPercent
		b.sumMemUsed += float64(s.MemUsedBytes)
		if s.MemLimitBytes > b.maxMemLimit {
			b.maxMemLimit = s.MemLimitBytes
		}
		if !s.SampledAt.Before(b.networkAt) {
			b.rxBytes = s.NetworkRXBytes
			b.txBytes = s.NetworkTXBytes
			b.networkAt = s.SampledAt
		}
		if s.RestartCount > b.maxRestarts {
			b.maxRestarts = s.RestartCount
		}
		b.count++
	}
	for _, key := range order {
		b := buckets[key]
		out = append(out, &store.MetricSample{
			ServiceID:      b.serviceID,
			SampledAt:      key,
			CPUPercent:     b.sumCPU / float64(b.count),
			MemUsedBytes:   uint64(b.sumMemUsed / float64(b.count)),
			MemLimitBytes:  b.maxMemLimit,
			NetworkRXBytes: b.rxBytes,
			NetworkTXBytes: b.txBytes,
			RestartCount:   b.maxRestarts,
		})
	}
	return out
}
