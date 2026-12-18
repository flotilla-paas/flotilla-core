package api

import (
	"bufio"
	"fmt"
	"io"
	"net/http"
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
	secrets := s.ctrl.LogSecrets(r.Context(), sid)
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
			sseEvent(w, f, "log", redactSecretValues(line, secrets))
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
	for _, line := range buf {
		sseEvent(w, f, "log", redactSecretValues(line, secrets))
	}
}

func redactSecretValues(line string, secrets []string) string {
	for _, secret := range secrets {
		line = strings.ReplaceAll(line, secret, "[redacted]")
	}
	return line
}

func (s *Server) openLogStream(r *http.Request, sid store.ServiceID, q logQuery) (io.ReadCloser, error) {
	if lb, ok := s.ctrl.Backend().(backend.LogOptionsBackend); ok {
		tail := maxLogLines
		if q.follow && q.filter == "" {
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
