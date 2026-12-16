package api

import (
	"bufio"
	"fmt"
	"net/http"
	"time"
)

// sseHeaders sets the standard SSE headers.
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
		fmt.Fprintf(w, "event: %s\n", event)
	}
	// Split multi-line data into separate data: lines per SSE spec.
	for _, line := range splitLines(data) {
		fmt.Fprintf(w, "data: %s\n", line)
	}
	fmt.Fprint(w, "\n")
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

// logs streams aggregated container logs across replicas via SSE.
func (s *Server) logs(w http.ResponseWriter, r *http.Request) {
	follow := r.URL.Query().Get("follow") != "false"
	f, ok := sseHeaders(w)
	if !ok {
		writeErr(w, 500, "streaming unsupported")
		return
	}
	rc, err := s.ctrl.Backend().Logs(r.Context(), r.PathValue("id"), follow)
	if err != nil {
		sseEvent(w, f, "error", err.Error())
		return
	}
	defer rc.Close()
	sc := bufio.NewScanner(rc)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	done := r.Context().Done()
	for sc.Scan() {
		select {
		case <-done:
			return
		default:
		}
		sseEvent(w, f, "log", sc.Text())
	}
}

// metricsStream pushes CPU/mem metrics every 2s via SSE.
func (s *Server) metricsStream(w http.ResponseWriter, r *http.Request) {
	f, ok := sseHeaders(w)
	if !ok {
		writeErr(w, 500, "streaming unsupported")
		return
	}
	id := r.PathValue("id")
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	done := r.Context().Done()
	// Emit immediately, then every tick.
	emit := func() bool {
		st, err := s.ctrl.Backend().Metrics(r.Context(), id)
		if err != nil {
			sseEvent(w, f, "error", err.Error())
			return false
		}
		b, _ := jsonMarshal(st)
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

// buildLog streams a release's build output via SSE (buffer + live).
func (s *Server) buildLog(w http.ResponseWriter, r *http.Request) {
	f, ok := sseHeaders(w)
	if !ok {
		writeErr(w, 500, "streaming unsupported")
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
