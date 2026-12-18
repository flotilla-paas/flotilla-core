package api

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/flotilla-paas/flotilla-core/internal/backend"
	"github.com/flotilla-paas/flotilla-core/internal/store"
)

func sseHeaders(w http.ResponseWriter) (http.Flusher, bool) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	f, ok := w.(http.Flusher)
	return f, ok
}

func sseEvent(w http.ResponseWriter, f http.Flusher, event, data string) {
	if event != "" {
		if _, err := fmt.Fprintf(w, "event: %s\n", event); err != nil {
			return
		}
	}
	for _, line := range splitLines(data) {
		if _, err := fmt.Fprintf(w, "data: %s\n", line); err != nil {
			return
		}
	}
	if _, err := fmt.Fprint(w, "\n"); err != nil {
		return
	}
	f.Flush()
}

func splitLines(s string) []string {
	var out []string
	start := 0
	for i := 0; i < len(s); i++ {
		if s[i] == '\n' {
			out = append(out, s[start:i])
			start = i + 1
		}
	}
	if start < len(s) {
		out = append(out, s[start:])
	}
	if len(out) == 0 {
		out = []string{""}
	}
	return out
}

func (s *Server) logs(w http.ResponseWriter, r *http.Request) {
	q, err := parseLogQuery(r)
	if err != nil {
		writeErr(w, r, http.StatusBadRequest, codeValidation, err.Error(), nil)
		return
	}
	sid := store.ServiceID(r.PathValue("id"))
	if _, err := s.ctrl.Store().GetService(r.Context(), sid); err != nil {
		s.fail(w, r, err)
		return
	}
	if _, err := s.logRedactor(r.Context(), sid); err != nil {
		s.ctrl.Logf("logs secrets %s: %v", sid, err)
		writeErr(w, r, http.StatusInternalServerError, codeInternal, "logs unavailable", nil)
		return
	}
	f, ok := sseHeaders(w)
	if !ok {
		writeErr(w, r, http.StatusInternalServerError, codeInternal, "streaming unsupported", nil)
		return
	}
	rc, err := s.openLogStream(r, sid, q)
	if err != nil {
		s.ctrl.Logf("logs stream %s: %v", sid, err)
		sseEvent(w, f, "error", "stream unavailable")
		return
	}
	if rc == nil {
		return
	}
	defer func() {
		if err := rc.Close(); err != nil {
			return
		}
	}()
	sc := bufio.NewScanner(rc)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	done := r.Context().Done()
	if q.follow {
		for sc.Scan() {
			select {
			case <-done:
				return
			default:
			}
			line := sc.Text()
			if q.filter != "" && !strings.Contains(line, q.filter) {
				continue
			}
			lineRedactor, err := s.logRedactor(r.Context(), sid)
			if err != nil {
				s.ctrl.Logf("logs secrets %s: %v", sid, err)
				sseEvent(w, f, "error", "logs unavailable")
				return
			}
			sseEvent(w, f, "log", lineRedactor.redact(line))
		}
		return
	}
	buf := make([]string, 0, q.tail)
	for sc.Scan() {
		select {
		case <-done:
			return
		default:
		}
		line := sc.Text()
		if q.filter != "" && !strings.Contains(line, q.filter) {
			continue
		}
		buf = append(buf, line)
		if len(buf) > q.tail {
			buf = buf[len(buf)-q.tail:]
		}
	}
	resultRedactor, err := s.logRedactor(r.Context(), sid)
	if err != nil {
		s.ctrl.Logf("logs secrets %s: %v", sid, err)
		sseEvent(w, f, "error", "logs unavailable")
		return
	}
	for _, line := range buf {
		sseEvent(w, f, "log", resultRedactor.redact(line))
	}
}

type logRedactor struct {
	patterns []string
}

func (s *Server) logRedactor(ctx context.Context, sid store.ServiceID) (*logRedactor, error) {
	secrets, err := s.ctrl.LogSecrets(ctx, sid)
	if err != nil {
		return nil, err
	}
	return newLogRedactor(secrets), nil
}

func newLogRedactor(secrets []string) *logRedactor {
	seen := map[string]struct{}{}
	patterns := make([]string, 0, len(secrets))
	add := func(value string) {
		if value == "" {
			return
		}
		if _, ok := seen[value]; ok {
			return
		}
		seen[value] = struct{}{}
		patterns = append(patterns, value)
	}
	for _, secret := range secrets {
		add(secret)
		if !strings.ContainsAny(secret, "\r\n") {
			continue
		}
		for _, fragment := range strings.Split(secret, "\n") {
			add(strings.TrimSuffix(fragment, "\r"))
		}
	}
	sort.Slice(patterns, func(i, j int) bool {
		if len(patterns[i]) != len(patterns[j]) {
			return len(patterns[i]) > len(patterns[j])
		}
		return patterns[i] < patterns[j]
	})
	return &logRedactor{patterns: patterns}
}

func (r *logRedactor) redact(line string) string {
	if len(r.patterns) == 0 || line == "" {
		return line
	}
	var b strings.Builder
	b.Grow(len(line))
	for i := 0; i < len(line); {
		matched := false
		for _, pattern := range r.patterns {
			if strings.HasPrefix(line[i:], pattern) {
				b.WriteString("[redacted]")
				i += len(pattern)
				matched = true
				break
			}
		}
		if !matched {
			b.WriteByte(line[i])
			i++
		}
	}
	return b.String()
}

func (s *Server) openLogStream(r *http.Request, sid store.ServiceID, q logQuery) (io.ReadCloser, error) {
	if lb, ok := s.ctrl.Backend().(backend.LogOptionsBackend); ok {
		tail := maxLogLines
		if q.follow {
			tail = q.tail
		}
		return lb.LogsOptions(r.Context(), sid, backend.LogOptions{Follow: q.follow, Tail: tail, Since: q.since})
	}
	return s.ctrl.Backend().Logs(r.Context(), sid, q.follow)
}

func (s *Server) metricsStream(w http.ResponseWriter, r *http.Request) {
	f, ok := sseHeaders(w)
	if !ok {
		writeErr(w, r, http.StatusInternalServerError, codeInternal, "streaming unsupported", nil)
		return
	}
	id := store.ServiceID(r.PathValue("id"))
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	done := r.Context().Done()

	emit := func() bool {
		st, err := s.ctrl.Backend().Metrics(r.Context(), id)
		if err != nil {
			s.ctrl.Logf("metrics stream %s: %v", id, err)
			sseEvent(w, f, "error", "metrics unavailable")
			return false
		}
		b, err := jsonMarshal(st)
		if err != nil {
			s.ctrl.Logf("metrics encode %s: %v", id, err)
			sseEvent(w, f, "error", "metrics unavailable")
			return false
		}
		sseEvent(w, f, "metrics", string(b))
		return true
	}
	if !emit() {
		return
	}
	for {
		select {
		case <-done:
			return
		case <-ticker.C:
			if !emit() {
				return
			}
		}
	}
}

func (s *Server) buildLog(w http.ResponseWriter, r *http.Request) {
	f, ok := sseHeaders(w)
	if !ok {
		writeErr(w, r, http.StatusInternalServerError, codeInternal, "streaming unsupported", nil)
		return
	}
	id := r.PathValue("id")
	hist, ch, unsub, finished := s.ctrl.BuildLogs().Subscribe(id)
	if len(hist) > 0 {
		sseEvent(w, f, "log", string(hist))
	}
	if finished {
		sseEvent(w, f, "done", "build finished")
		return
	}
	defer unsub()
	done := r.Context().Done()
	for {
		select {
		case <-done:
			return
		case b, open := <-ch:
			if !open {
				sseEvent(w, f, "done", "build finished")
				return
			}
			sseEvent(w, f, "log", string(b))
		}
	}
}
