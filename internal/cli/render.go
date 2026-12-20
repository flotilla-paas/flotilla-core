package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
	"time"
)

func (a *App) writeJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		_, err := fmt.Fprintln(a.stdout, "{}")
		return err
	}
	var out bytes.Buffer
	if err := json.Indent(&out, trimmed, "", "  "); err != nil {
		if _, werr := a.stdout.Write(trimmed); werr != nil {
			return werr
		}
		_, werr := fmt.Fprintln(a.stdout)
		return werr
	}
	out.WriteByte('\n')
	_, err := a.stdout.Write(out.Bytes())
	return err
}

func (a *App) writeListJSON(key string, items []json.RawMessage) error {
	if items == nil {
		items = []json.RawMessage{}
	}
	data, err := json.Marshal(map[string]any{key: items})
	if err != nil {
		return err
	}
	return a.writeJSON(data)
}

func writeTable(w io.Writer, headers []string, rows [][]string) error {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	if _, err := fmt.Fprintln(tw, strings.Join(headers, "\t")); err != nil {
		return err
	}
	for _, row := range rows {
		if _, err := fmt.Fprintln(tw, strings.Join(row, "\t")); err != nil {
			return err
		}
	}
	return tw.Flush()
}

func formatTime(t time.Time) string {
	if t.IsZero() {
		return "-"
	}
	return t.UTC().Format(time.RFC3339)
}

func humanBytes(n uint64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	value := float64(n)
	units := []string{"KiB", "MiB", "GiB", "TiB"}
	for _, u := range units {
		value /= unit
		if value < unit {
			return fmt.Sprintf("%.1f %s", value, u)
		}
	}
	return fmt.Sprintf("%.1f PiB", value/unit)
}

func renderProject(a *App, raw []byte, p Project) error {
	if a.global.JSON {
		return a.writeJSON(raw)
	}
	return writeTable(a.stdout, []string{"ID", "NAME", "SLUG", "CREATED"}, [][]string{{
		string(p.ID), p.Name, p.Slug, formatTime(p.CreatedAt),
	}})
}

func renderProjects(a *App, items []json.RawMessage) error {
	if a.global.JSON {
		return a.writeListJSON("projects", items)
	}
	rows := make([][]string, 0, len(items))
	for _, item := range items {
		var p Project
		if err := json.Unmarshal(item, &p); err != nil {
			return fmt.Errorf("decode project: %w", err)
		}
		rows = append(rows, []string{string(p.ID), p.Name, p.Slug, formatTime(p.CreatedAt)})
	}
	return writeTable(a.stdout, []string{"ID", "NAME", "SLUG", "CREATED"}, rows)
}

func renderEnvironment(a *App, raw []byte, e Environment) error {
	if a.global.JSON {
		return a.writeJSON(raw)
	}
	return writeTable(a.stdout, []string{"ID", "PROJECT", "NAME", "SLUG", "CREATED"}, [][]string{{
		string(e.ID), string(e.ProjectID), e.Name, e.Slug, formatTime(e.CreatedAt),
	}})
}

func renderEnvironments(a *App, items []json.RawMessage) error {
	if a.global.JSON {
		return a.writeListJSON("environments", items)
	}
	rows := make([][]string, 0, len(items))
	for _, item := range items {
		var e Environment
		if err := json.Unmarshal(item, &e); err != nil {
			return fmt.Errorf("decode environment: %w", err)
		}
		rows = append(rows, []string{string(e.ID), string(e.ProjectID), e.Name, e.Slug, formatTime(e.CreatedAt)})
	}
	return writeTable(a.stdout, []string{"ID", "PROJECT", "NAME", "SLUG", "CREATED"}, rows)
}

func renderService(a *App, raw []byte, s Service) error {
	if a.global.JSON {
		return a.writeJSON(raw)
	}
	return writeTable(a.stdout, []string{"ID", "ENVIRONMENT", "NAME", "SLUG", "TYPE", "SOURCE", "REPLICAS", "NODE", "ACTIVE_RELEASE"}, [][]string{{
		string(s.ID), string(s.EnvironmentID), s.Name, s.Slug, string(s.Type), string(s.Source), fmt.Sprintf("%d", s.Replicas), string(s.NodeID), string(s.ActiveReleaseID),
	}})
}

func renderServices(a *App, items []json.RawMessage) error {
	if a.global.JSON {
		return a.writeListJSON("services", items)
	}
	rows := make([][]string, 0, len(items))
	for _, item := range items {
		var s Service
		if err := json.Unmarshal(item, &s); err != nil {
			return fmt.Errorf("decode service: %w", err)
		}
		rows = append(rows, []string{string(s.ID), string(s.EnvironmentID), s.Name, s.Slug, string(s.Type), string(s.Source), fmt.Sprintf("%d", s.Replicas), string(s.NodeID), string(s.ActiveReleaseID)})
	}
	return writeTable(a.stdout, []string{"ID", "ENVIRONMENT", "NAME", "SLUG", "TYPE", "SOURCE", "REPLICAS", "NODE", "ACTIVE_RELEASE"}, rows)
}

func renderOperation(a *App, raw []byte, op Operation) error {
	if a.global.JSON {
		return a.writeJSON(raw)
	}
	return writeTable(a.stdout, []string{"ID", "KIND", "STATUS", "STAGE", "SERVICE", "MESSAGE"}, [][]string{{
		string(op.ID), string(op.Kind), string(op.Status), string(op.Stage), string(op.ServiceID), op.Message,
	}})
}

func renderOperations(a *App, items []json.RawMessage) error {
	if a.global.JSON {
		return a.writeListJSON("operations", items)
	}
	rows := make([][]string, 0, len(items))
	for _, item := range items {
		var op Operation
		if err := json.Unmarshal(item, &op); err != nil {
			return fmt.Errorf("decode operation: %w", err)
		}
		rows = append(rows, []string{string(op.ID), string(op.Kind), string(op.Status), string(op.Stage), string(op.ServiceID), op.Message})
	}
	return writeTable(a.stdout, []string{"ID", "KIND", "STATUS", "STAGE", "SERVICE", "MESSAGE"}, rows)
}

func renderMetrics(a *App, raw []byte, st ResourceStats) error {
	if a.global.JSON {
		return a.writeJSON(raw)
	}
	rows := [][]string{{
		"total", fmt.Sprintf("%.2f", st.CPUPercent), humanBytes(st.MemUsedBytes), humanBytes(st.MemLimitBytes),
	}}
	for _, replica := range st.Replicas {
		rows = append(rows, []string{
			replica.Name, fmt.Sprintf("%.2f", replica.CPUPercent), humanBytes(replica.MemUsedBytes), humanBytes(replica.MemLimitBytes),
		})
	}
	return writeTable(a.stdout, []string{"CONTAINER", "CPU %", "MEM USED", "MEM LIMIT"}, rows)
}
