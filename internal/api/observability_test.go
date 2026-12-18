package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/flotilla-paas/flotilla-core/internal/backend"
	"github.com/flotilla-paas/flotilla-core/internal/store"
)

type logTestBackend struct {
	stubBackend
	lines []string
}

func (b *logTestBackend) Logs(context.Context, store.ServiceID, bool) (io.ReadCloser, error) {
	return io.NopCloser(strings.NewReader(strings.Join(b.lines, "\n") + "\n")), nil
}

func sseLogLines(body string) []string {
	var out []string
	for _, line := range strings.Split(body, "\n") {
		if strings.HasPrefix(line, "data: ") {
			out = append(out, strings.TrimPrefix(line, "data: "))
		}
	}
	return out
}

func TestParseLogQueryLimitsSinceAndFilter(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/api/v1/services/svc_1/logs?follow=false&tail=5000&since=5m&filter=keep", nil)
	q, err := parseLogQuery(req)
	if err != nil {
		t.Fatalf("parse query: %v", err)
	}
	if q.follow || q.tail != maxLogLines || q.filter != "keep" || q.since.IsZero() {
		t.Fatalf("parsed query = %+v", q)
	}
	now := time.Now().UTC()
	since, err := parseLogSince("2026-01-02T03:04:05Z", now)
	if err != nil || since.Format(time.RFC3339) != "2026-01-02T03:04:05Z" {
		t.Fatalf("parse timestamp = %v %v", since, err)
	}
	for _, raw := range []string{"tail=0", "tail=-1", "tail=abc", "since=not-a-time", "since=-5m", "follow=maybe"} {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/services/svc_1/logs?"+raw, nil)
		if _, err := parseLogQuery(req); err == nil {
			t.Fatalf("%s accepted", raw)
		}
	}
}

func TestLogsAPICapFilterAndValidation(t *testing.T) {
	be := &logTestBackend{lines: []string{"alpha keep 1", "beta drop", "gamma keep 2", "delta keep 3", "epsilon drop", "token super-secret-value end"}}
	srv, token := newTestServerWithBackend(t, be)
	h := bearerHandler{Handler: srv.Handler(), token: token}
	_, _, sid := setupProjectAndService(t, h)
	code, envOut := doJSON(t, h, http.MethodPut, "/api/v1/services/"+sid+"/env", `{"key":"API_KEY","value":"super-secret-value","secret":true}`)
	if code != http.StatusOK {
		t.Fatalf("set secret env status = %d body = %v", code, envOut)
	}

	rr := doRequest(t, h, http.MethodGet, "/api/v1/services/"+sid+"/logs?follow=false&tail=1&filter=super-secret", "")
	if rr.Code != http.StatusOK {
		t.Fatalf("secret filter logs status = %d body = %s", rr.Code, rr.Body.String())
	}
	if leaked := sseLogLines(rr.Body.String()); len(leaked) != 0 {
		t.Fatalf("secret filter matched raw log = %v", leaked)
	}
	rr = doRequest(t, h, http.MethodGet, "/api/v1/services/"+sid+"/logs?follow=false&tail=1&filter=token", "")
	if rr.Code != http.StatusOK {
		t.Fatalf("redacted logs status = %d body = %s", rr.Code, rr.Body.String())
	}
	redacted := sseLogLines(rr.Body.String())
	if len(redacted) != 1 || strings.Contains(redacted[0], "super-secret-value") || !strings.Contains(redacted[0], "[redacted]") {
		t.Fatalf("redacted logs = %v", redacted)
	}

	rr = doRequest(t, h, http.MethodGet, "/api/v1/services/"+sid+"/logs?follow=false&tail=2&filter=keep", "")
	if rr.Code != http.StatusOK {
		t.Fatalf("logs status = %d body = %s", rr.Code, rr.Body.String())
	}
	got := sseLogLines(rr.Body.String())
	if len(got) != 2 || got[0] != "gamma keep 2" || got[1] != "delta keep 3" {
		t.Fatalf("filtered logs = %v", got)
	}

	many := make([]string, 0, 1200)
	for i := 1; i <= 1200; i++ {
		many = append(many, "line-"+strings.Repeat("0", 4-len(itoa(i)))+itoa(i))
	}
	be.lines = many
	rr = doRequest(t, h, http.MethodGet, "/api/v1/services/"+sid+"/logs?follow=false&tail=5000", "")
	if rr.Code != http.StatusOK {
		t.Fatalf("capped logs status = %d", rr.Code)
	}
	capped := sseLogLines(rr.Body.String())
	if len(capped) != maxLogLines {
		t.Fatalf("capped lines = %d, want %d", len(capped), maxLogLines)
	}
	if capped[0] != "line-0201" || capped[len(capped)-1] != "line-1200" {
		t.Fatalf("capped window = %q .. %q", capped[0], capped[len(capped)-1])
	}

	for _, raw := range []string{"tail=0", "since=bad", "follow=maybe"} {
		rr = doRequest(t, h, http.MethodGet, "/api/v1/services/"+sid+"/logs?"+raw, "")
		if rr.Code != http.StatusBadRequest {
			t.Fatalf("%s status = %d body = %s", raw, rr.Code, rr.Body.String())
		}
		var env apiErrorEnvelope
		if err := json.Unmarshal(rr.Body.Bytes(), &env); err != nil || env.Error.Code != codeValidation {
			t.Fatalf("%s envelope = %+v err=%v", raw, env, err)
		}
	}
	rr = doRequest(t, h, http.MethodGet, "/api/v1/services/svc_missing/logs", "")
	if rr.Code != http.StatusNotFound {
		t.Fatalf("missing service logs status = %d body = %s", rr.Code, rr.Body.String())
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [8]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}

func TestMetricsAPIRangesDownsamplingAndErrors(t *testing.T) {
	srv, token := newTestServer(t)
	h := bearerHandler{Handler: srv.Handler(), token: token}
	_, _, sid := setupProjectAndService(t, h)
	ctx := context.Background()
	now := time.Now().UTC()
	bucketStart := now.Add(-30 * time.Second).Truncate(5 * time.Second)
	first := &store.MetricSample{
		ServiceID: store.ServiceID(sid), SampledAt: bucketStart, CPUPercent: 10, MemUsedBytes: 100, MemLimitBytes: 1000,
		NetworkRXBytes: 10, NetworkTXBytes: 5, RestartCount: 1,
	}
	second := &store.MetricSample{
		ServiceID: store.ServiceID(sid), SampledAt: bucketStart.Add(time.Second), CPUPercent: 30, MemUsedBytes: 300, MemLimitBytes: 3000,
		NetworkRXBytes: 30, NetworkTXBytes: 15, RestartCount: 2,
	}
	old := &store.MetricSample{
		ServiceID: store.ServiceID(sid), SampledAt: now.Add(-12 * time.Hour), CPUPercent: 50, MemUsedBytes: 500, MemLimitBytes: 5000,
	}
	for _, m := range []*store.MetricSample{first, second, old} {
		if err := srv.ctrl.Store().CreateMetricSample(ctx, m); err != nil {
			t.Fatalf("create sample: %v", err)
		}
	}
	rr := doRequest(t, h, http.MethodGet, "/api/v1/services/"+sid+"/metrics?range=5m", "")
	if rr.Code != http.StatusOK {
		t.Fatalf("metrics status = %d body = %s", rr.Code, rr.Body.String())
	}
	var out struct {
		ServiceID store.ServiceID `json:"service_id"`
		Range     string          `json:"range"`
		Samples   []struct {
			SampledAt      time.Time `json:"sampled_at"`
			CPUPercent     float64   `json:"cpu_percent"`
			MemUsedBytes   float64   `json:"mem_used_bytes"`
			MemLimitBytes  float64   `json:"mem_limit_bytes"`
			NetworkRXBytes float64   `json:"network_rx_bytes"`
			NetworkTXBytes float64   `json:"network_tx_bytes"`
			RestartCount   int       `json:"restart_count"`
		} `json:"samples"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode metrics: %v", err)
	}
	if out.ServiceID != store.ServiceID(sid) || out.Range != "5m" || len(out.Samples) != 1 {
		t.Fatalf("metrics response = %+v", out)
	}
	p := out.Samples[0]
	if p.CPUPercent != 20 || p.MemUsedBytes != 200 || p.MemLimitBytes != 3000 || p.NetworkRXBytes != 30 || p.NetworkTXBytes != 15 || p.RestartCount != 2 {
		t.Fatalf("downsampled point = %+v", p)
	}
	rr = doRequest(t, h, http.MethodGet, "/api/v1/services/"+sid+"/metrics?range=24h", "")
	if rr.Code != http.StatusOK {
		t.Fatalf("24h metrics status = %d body = %s", rr.Code, rr.Body.String())
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode 24h metrics: %v", err)
	}
	if len(out.Samples) != 2 || out.Range != "24h" {
		t.Fatalf("24h samples = %d range=%q", len(out.Samples), out.Range)
	}
	rr = doRequest(t, h, http.MethodGet, "/api/v1/services/"+sid+"/metrics?range=bad", "")
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("invalid range status = %d body = %s", rr.Code, rr.Body.String())
	}
	var env apiErrorEnvelope
	if err := json.Unmarshal(rr.Body.Bytes(), &env); err != nil || env.Error.Code != codeValidation {
		t.Fatalf("invalid range envelope = %+v err=%v", env, err)
	}
	rr = doRequest(t, h, http.MethodGet, "/api/v1/services/svc_missing/metrics", "")
	if rr.Code != http.StatusNotFound {
		t.Fatalf("missing service metrics status = %d", rr.Code)
	}
}

type logOptionsTestBackend struct {
	stubBackend
	lines    []string
	opts     backend.LogOptions
	truncate bool
}

func (b *logOptionsTestBackend) LogsOptions(_ context.Context, _ store.ServiceID, opts backend.LogOptions) (io.ReadCloser, error) {
	b.opts = opts
	lines := b.lines
	if b.truncate && opts.Tail > 0 && len(lines) > opts.Tail {
		lines = lines[len(lines)-opts.Tail:]
	}
	return io.NopCloser(strings.NewReader(strings.Join(lines, "\n") + "\n")), nil
}

func TestLogsRedactsOverlappingAndMultilineSecrets(t *testing.T) {
	be := &logTestBackend{lines: []string{
		"long=abcdef end",
		"short=abc end",
		"-----BEGIN KEY-----",
		"secret-body-line",
		"-----END KEY-----",
	}}
	srv, token := newTestServerWithBackend(t, be)
	h := bearerHandler{Handler: srv.Handler(), token: token}
	_, _, sid := setupProjectAndService(t, h)
	secrets := map[string]string{
		"LONG":  "abcdef",
		"SHORT": "abc",
		"PEM":   "-----BEGIN KEY-----\nsecret-body-line\n-----END KEY-----",
	}
	for key, value := range secrets {
		body, err := json.Marshal(map[string]any{"key": key, "value": value, "secret": true})
		if err != nil {
			t.Fatalf("marshal secret: %v", err)
		}
		code, out := doJSON(t, h, http.MethodPut, "/api/v1/services/"+sid+"/env", string(body))
		if code != http.StatusOK {
			t.Fatalf("set secret %s status = %d body = %v", key, code, out)
		}
	}
	rr := doRequest(t, h, http.MethodGet, "/api/v1/services/"+sid+"/logs?follow=false&tail=100", "")
	if rr.Code != http.StatusOK {
		t.Fatalf("redacted logs status = %d body = %s", rr.Code, rr.Body.String())
	}
	body := rr.Body.String()
	for _, leaked := range []string{"abcdef", "abc", "BEGIN KEY", "secret-body-line", "END KEY"} {
		if strings.Contains(body, leaked) {
			t.Fatalf("logs leaked %q: %s", leaked, body)
		}
	}
	lines := sseLogLines(body)
	if len(lines) != 5 || !strings.Contains(lines[0], "[redacted]") || !strings.Contains(lines[2], "[redacted]") {
		t.Fatalf("redacted lines = %v", lines)
	}
}

func TestLogsFailClosedWhenSecretsUnreadable(t *testing.T) {
	be := &logTestBackend{lines: []string{"token raw-secret-value end"}}
	srv, token := newTestServerWithBackend(t, be)
	h := bearerHandler{Handler: srv.Handler(), token: token}
	_, _, sid := setupProjectAndService(t, h)
	if err := srv.ctrl.Store().UpsertEnvVar(context.Background(), &store.EnvVar{
		ID: store.EnvVarID("env_bad"), ServiceID: store.ServiceID(sid), Key: "BAD",
		Sealed: "not-valid-ciphertext", Secret: true, UpdatedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatalf("seed corrupt secret: %v", err)
	}
	rr := doRequest(t, h, http.MethodGet, "/api/v1/services/"+sid+"/logs?follow=false", "")
	if rr.Code != http.StatusInternalServerError {
		t.Fatalf("logs status = %d body = %s", rr.Code, rr.Body.String())
	}
	if strings.Contains(rr.Body.String(), "raw-secret-value") {
		t.Fatalf("logs failed open: %s", rr.Body.String())
	}
}

func TestLogsFollowFilterHonorsTail(t *testing.T) {
	be := &logOptionsTestBackend{lines: []string{"keep one", "keep two", "drop"}}
	srv, token := newTestServerWithBackend(t, be)
	h := bearerHandler{Handler: srv.Handler(), token: token}
	_, _, sid := setupProjectAndService(t, h)
	rr := doRequest(t, h, http.MethodGet, "/api/v1/services/"+sid+"/logs?follow=true&filter=keep&tail=10", "")
	if rr.Code != http.StatusOK {
		t.Fatalf("logs status = %d body = %s", rr.Code, rr.Body.String())
	}
	if be.opts.Tail != 10 || !be.opts.Follow {
		t.Fatalf("log options = %+v", be.opts)
	}
}

func TestLogsFollowFilterDoesNotMatchSecrets(t *testing.T) {
	be := &logOptionsTestBackend{lines: []string{"token super-secret-value end", "keep this"}}
	srv, token := newTestServerWithBackend(t, be)
	h := bearerHandler{Handler: srv.Handler(), token: token}
	_, _, sid := setupProjectAndService(t, h)
	code, out := doJSON(t, h, http.MethodPut, "/api/v1/services/"+sid+"/env", `{"key":"API_KEY","value":"super-secret-value","secret":true}`)
	if code != http.StatusOK {
		t.Fatalf("set secret env status = %d body = %v", code, out)
	}
	rr := doRequest(t, h, http.MethodGet, "/api/v1/services/"+sid+"/logs?follow=true&filter=super-secret&tail=10", "")
	if rr.Code != http.StatusOK {
		t.Fatalf("follow secret filter status = %d body = %s", rr.Code, rr.Body.String())
	}
	if leaked := sseLogLines(rr.Body.String()); len(leaked) != 0 {
		t.Fatalf("follow secret filter matched raw log = %v", leaked)
	}
	rr = doRequest(t, h, http.MethodGet, "/api/v1/services/"+sid+"/logs?follow=true&filter=token&tail=10", "")
	if rr.Code != http.StatusOK {
		t.Fatalf("follow token filter status = %d body = %s", rr.Code, rr.Body.String())
	}
	got := sseLogLines(rr.Body.String())
	if len(got) != 1 || strings.Contains(got[0], "super-secret-value") || !strings.Contains(got[0], "[redacted]") {
		t.Fatalf("follow redacted logs = %v", got)
	}
}

func TestLogsReportOversizedLine(t *testing.T) {
	be := &logTestBackend{lines: []string{strings.Repeat("x", 1024*1024+1)}}
	srv, token := newTestServerWithBackend(t, be)
	h := bearerHandler{Handler: srv.Handler(), token: token}
	_, _, sid := setupProjectAndService(t, h)
	for _, follow := range []string{"false", "true"} {
		rr := doRequest(t, h, http.MethodGet, "/api/v1/services/"+sid+"/logs?follow="+follow, "")
		if rr.Code != http.StatusOK {
			t.Fatalf("follow=%s status = %d body = %s", follow, rr.Code, rr.Body.String())
		}
		if !strings.Contains(rr.Body.String(), "event: error") {
			t.Fatalf("follow=%s missing stream error: %q", follow, rr.Body.String())
		}
		if strings.Contains(rr.Body.String(), strings.Repeat("x", 100)) {
			t.Fatalf("follow=%s emitted partial data", follow)
		}
	}
}

func TestDownsampleMetricSamplesBoundsPoints(t *testing.T) {
	base := time.Now().UTC().Truncate(15 * time.Minute)
	samples := make([]*store.MetricSample, 0, 60)
	for i := 0; i < 60; i++ {
		samples = append(samples, &store.MetricSample{
			ServiceID: store.ServiceID("svc_1"), SampledAt: base.Add(time.Duration(i) * time.Second), CPUPercent: float64(i),
		})
	}
	build, err := parseMetricsRange("5m")
	if err != nil {
		t.Fatalf("parse range: %v", err)
	}
	out := downsampleMetricSamples(samples, build.bucket)
	if len(out) != 12 {
		t.Fatalf("downsampled points = %d, want 12", len(out))
	}
	if out[0].SampledAt.Before(base) || out[len(out)-1].SampledAt.After(base.Add(time.Minute)) {
		t.Fatalf("bucket timestamps = %v .. %v", out[0].SampledAt, out[len(out)-1].SampledAt)
	}
}

func TestLogsFilterMatchesBeforeBackendTailTruncation(t *testing.T) {
	lines := make([]string, 0, 1200)
	lines = append(lines, "needle first line")
	for i := 1; i < 1200; i++ {
		lines = append(lines, "other line "+strconv.Itoa(i))
	}
	be := &logOptionsTestBackend{lines: lines, truncate: true}
	srv, token := newTestServerWithBackend(t, be)
	h := bearerHandler{Handler: srv.Handler(), token: token}
	_, _, sid := setupProjectAndService(t, h)
	rr := doRequest(t, h, http.MethodGet, "/api/v1/services/"+sid+"/logs?follow=false&tail=1&filter=needle", "")
	if rr.Code != http.StatusOK {
		t.Fatalf("logs status = %d body = %s", rr.Code, rr.Body.String())
	}
	if be.opts.Tail != 0 {
		t.Fatalf("filtered query backend tail = %d, want all", be.opts.Tail)
	}
	got := sseLogLines(rr.Body.String())
	if len(got) != 1 || got[0] != "needle first line" {
		t.Fatalf("filtered logs = %v", got)
	}
}

func TestLogsFallbackFollowHonorsTailAndSince(t *testing.T) {
	now := time.Now().UTC()
	be := &logTestBackend{lines: []string{
		now.Add(-2*time.Hour).Format(time.RFC3339Nano) + " old line",
		now.Add(-time.Minute).Format(time.RFC3339Nano) + " recent line",
	}}
	srv, token := newTestServerWithBackend(t, be)
	h := bearerHandler{Handler: srv.Handler(), token: token}
	_, _, sid := setupProjectAndService(t, h)
	rr := doRequest(t, h, http.MethodGet, "/api/v1/services/"+sid+"/logs?follow=true&tail=1&since=5m", "")
	if rr.Code != http.StatusOK {
		t.Fatalf("logs status = %d body = %s", rr.Code, rr.Body.String())
	}
	got := sseLogLines(rr.Body.String())
	if len(got) != 1 || !strings.HasSuffix(got[0], "recent line") {
		t.Fatalf("fallback follow logs = %v", got)
	}
}

func TestLogRedactorIgnoresShortMultilineFragmentsInUnrelatedLines(t *testing.T) {
	r := newLogRedactor([]string{"first\nx\nlast"})
	if got := r.redact("example"); got != "example" {
		t.Fatalf("unrelated line = %q", got)
	}
	if got := r.redact("x"); got != "[redacted]" {
		t.Fatalf("exact short fragment = %q", got)
	}
}
