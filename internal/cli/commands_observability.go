package cli

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
)

func (a *App) runLogs(args []string) error {
	res, err := parseCommandArgs(args, map[string]flagDef{
		"tail":   {Canonical: "tail", TakesValue: true},
		"since":  {Canonical: "since", TakesValue: true},
		"filter": {Canonical: "filter", TakesValue: true},
		"follow": {Canonical: "follow"},
		"f":      {Canonical: "follow"},
	})
	if err != nil {
		return err
	}
	if res.help {
		return a.printHelp("usage: flotilla logs <service> [--tail N] [--since TIME] [--filter TEXT] [--follow]")
	}
	serviceRef, err := requirePositional(res, 0, "service")
	if err != nil {
		return err
	}
	if err := extraArgs(res, 1); err != nil {
		return err
	}
	follow := res.boolValue("follow")
	tail := 0
	if res.has("tail") {
		tail, err = strconv.Atoi(res.get("tail"))
		if err != nil || tail < 0 {
			return usagef("invalid tail: %q", res.get("tail"))
		}
	}
	query := url.Values{}
	query.Set("follow", strconv.FormatBool(follow))
	if tail > 0 {
		query.Set("tail", strconv.Itoa(tail))
	}
	if res.get("since") != "" {
		query.Set("since", res.get("since"))
	}
	if res.get("filter") != "" {
		query.Set("filter", res.get("filter"))
	}
	client, err := a.client(true)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	resp, err := client.Stream(ctx, "/services/"+pathSegment(serviceRef)+"/logs", query, a.requestOptions())
	if err != nil {
		return err
	}
	defer func() {
		ignoreError(resp.Body.Close())
	}()
	filter := res.get("filter")
	var collected []string
	var tailLines []string
	emit := func(line string) error {
		if filter != "" && !strings.Contains(line, filter) {
			return nil
		}
		if follow {
			if a.global.JSON {
				data, err := json.Marshal(line)
				if err != nil {
					return err
				}
				_, err = fmt.Fprintln(a.stdout, string(data))
				return err
			}
			_, err := fmt.Fprintln(a.stdout, line)
			return err
		}
		if tail > 0 {
			tailLines = append(tailLines, line)
			if len(tailLines) > tail {
				tailLines = tailLines[len(tailLines)-tail:]
			}
			return nil
		}
		if a.global.JSON {
			collected = append(collected, line)
			return nil
		}
		_, err := fmt.Fprintln(a.stdout, line)
		return err
	}
	contentType := resp.Header.Get("Content-Type")
	if strings.Contains(contentType, "text/event-stream") {
		err = readSSE(ctx.Done(), resp.Body, func(event, data string) error {
			switch event {
			case "error":
				return fmt.Errorf("log stream unavailable: %s", data)
			case "log", "message", "":
				return emit(data)
			default:
				return nil
			}
		})
	} else {
		scanner := bufio.NewScanner(resp.Body)
		scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
		for scanner.Scan() {
			if emitErr := emit(strings.TrimSuffix(scanner.Text(), "\r")); emitErr != nil {
				err = emitErr
				break
			}
		}
		if err == nil {
			err = scanner.Err()
		}
	}
	if err != nil && !errors.Is(err, context.Canceled) {
		return err
	}
	if a.global.JSON && !follow {
		lines := collected
		if tail > 0 {
			lines = tailLines
		}
		if lines == nil {
			lines = []string{}
		}
		data, err := json.MarshalIndent(lines, "", "  ")
		if err != nil {
			return err
		}
		data = append(data, '\n')
		_, err = a.stdout.Write(data)
		return err
	}
	for _, line := range tailLines {
		if _, err := fmt.Fprintln(a.stdout, line); err != nil {
			return err
		}
	}
	return nil
}

func (a *App) runMetrics(args []string) error {
	res, err := parseCommandArgs(args, map[string]flagDef{
		"range":  {Canonical: "range", TakesValue: true},
		"window": {Canonical: "range", TakesValue: true},
	})
	if err != nil {
		return err
	}
	if res.help {
		return a.printHelp("usage: flotilla metrics <service> [--range 5m|1h|24h]")
	}
	serviceRef, err := requirePositional(res, 0, "service")
	if err != nil {
		return err
	}
	if err := extraArgs(res, 1); err != nil {
		return err
	}
	rangeValue := res.get("range")
	if rangeValue == "" {
		rangeValue = "5m"
	}
	switch rangeValue {
	case "5m", "1h", "24h":
	default:
		return usagef("invalid range %q; expected 5m, 1h, or 24h", rangeValue)
	}
	query := url.Values{}
	query.Set("range", rangeValue)
	client, err := a.client(true)
	if err != nil {
		return err
	}
	raw, err := client.DoJSON(context.Background(), http.MethodGet, "/services/"+pathSegment(serviceRef)+"/metrics", query, nil, a.requestOptions())
	if err != nil {
		return err
	}
	var st ResourceStats
	if err := json.Unmarshal(raw, &st); err != nil {
		return fmt.Errorf("decode metrics: %w", err)
	}
	if a.global.JSON {
		return a.writeJSON(raw)
	}
	if len(bytes.TrimSpace(raw)) > 0 && st.ServiceID == "" && st.CPUPercent == 0 && st.MemUsedBytes == 0 && len(st.Replicas) == 0 {
		var generic map[string]any
		if json.Unmarshal(raw, &generic) == nil {
			rows := make([][]string, 0, len(generic))
			for key, value := range generic {
				rows = append(rows, []string{key, fmt.Sprint(value)})
			}
			return writeTable(a.stdout, []string{"FIELD", "VALUE"}, rows)
		}
	}
	return renderMetrics(a, raw, st)
}
