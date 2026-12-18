package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

type waitOptions struct {
	timeout      time.Duration
	poll         time.Duration
	useEvents    bool
	allowFailure bool
}

func parseDurationArg(raw, label string) (time.Duration, error) {
	if d, err := time.ParseDuration(raw); err == nil {
		if d < 0 {
			return 0, usagef("invalid %s: %q", label, raw)
		}
		return d, nil
	}
	seconds, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || seconds < 0 || seconds > 9223372036 {
		return 0, usagef("invalid %s: %q", label, raw)
	}
	return time.Duration(seconds) * time.Second, nil
}

func parseWaitOptions(res parseResult) (waitOptions, error) {
	opts := waitOptions{
		timeout:      10 * time.Minute,
		poll:         250 * time.Millisecond,
		useEvents:    res.boolValue("events"),
		allowFailure: res.boolValue("allow-failure"),
	}
	var err error
	if res.has("timeout") {
		opts.timeout, err = parseDurationArg(res.get("timeout"), "timeout")
		if err != nil {
			return opts, err
		}
	}
	if res.has("poll") {
		opts.poll, err = parseDurationArg(res.get("poll"), "poll")
		if err != nil {
			return opts, err
		}
		if opts.poll <= 0 {
			return opts, usagef("poll interval must be greater than zero")
		}
	}
	return opts, nil
}

func waitForOperation(ctx context.Context, client *Client, opRef OperationID, opts waitOptions) (Operation, []byte, error) {
	if opts.timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, opts.timeout)
		defer cancel()
	}
	if opts.useEvents {
		terminal, err := consumeOperationEvents(ctx, client, opRef)
		if err != nil {
			if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return Operation{}, nil, fmt.Errorf("timed out waiting for operation %s", opRef)
			}
			return Operation{}, nil, err
		}
		if terminal != nil {
			raw, err := client.DoJSON(ctx, http.MethodGet, "/operations/"+pathSegment(string(opRef)), nil, nil, requestOptions{})
			if err == nil {
				var op Operation
				if uerr := json.Unmarshal(raw, &op); uerr == nil {
					return op, raw, nil
				}
			}
			data, err := json.Marshal(terminal)
			if err != nil {
				return Operation{}, nil, err
			}
			return *terminal, data, nil
		}
	}
	path := "/operations/" + pathSegment(string(opRef))
	for {
		raw, err := client.DoJSON(ctx, http.MethodGet, path, nil, nil, requestOptions{})
		if err != nil {
			if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return Operation{}, nil, fmt.Errorf("timed out waiting for operation %s", opRef)
			}
			return Operation{}, nil, err
		}
		var op Operation
		if err := json.Unmarshal(raw, &op); err != nil {
			return Operation{}, nil, fmt.Errorf("decode operation: %w", err)
		}
		if op.ID == "" {
			op.ID = opRef
		}
		if op.Status.terminal() {
			return op, raw, nil
		}
		timer := time.NewTimer(opts.poll)
		select {
		case <-ctx.Done():
			timer.Stop()
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return Operation{}, nil, fmt.Errorf("timed out waiting for operation %s", opRef)
			}
			return Operation{}, nil, ctx.Err()
		case <-timer.C:
		}
	}
}

type operationEventStatus struct {
	OperationID OperationID     `json:"operation_id"`
	Status      OperationStatus `json:"status"`
	Stage       OperationStage  `json:"stage"`
	Message     string          `json:"message"`
}

func consumeOperationEvents(ctx context.Context, client *Client, opRef OperationID) (*Operation, error) {
	resp, err := client.Stream(ctx, "/operations/"+pathSegment(string(opRef))+"/events", nil, requestOptions{})
	if err != nil {
		return nil, err
	}
	defer func() {
		ignoreError(resp.Body.Close())
	}()
	var terminal *Operation
	err = readSSE(ctx.Done(), resp.Body, func(event, data string) error {
		if data == "" || data == "{}" {
			return nil
		}
		var ev operationEventStatus
		if err := json.Unmarshal([]byte(data), &ev); err != nil {
			return nil
		}
		if ev.Status.terminal() {
			op := Operation{ID: opRef, OperationID: opRef, Status: ev.Status, Stage: ev.Stage, Message: ev.Message}
			terminal = &op
		}
		return nil
	})
	if err != nil {
		return terminal, err
	}
	return terminal, nil
}

func (a *App) runOperations(args []string) error {
	if len(args) == 0 {
		return usagef("operations subcommand is required")
	}
	sub := args[0]
	rest := args[1:]
	switch sub {
	case "wait":
		res, err := parseCommandArgs(rest, actionFlagDefs(false, false))
		if err != nil {
			return err
		}
		if res.help {
			return a.printHelp("usage: flotilla operations wait <operation> [--timeout 30s] [--poll 250ms] [--events]")
		}
		opRef, err := requirePositional(res, 0, "operation")
		if err != nil {
			return err
		}
		if err := extraArgs(res, 1); err != nil {
			return err
		}
		opts, err := parseWaitOptions(res)
		if err != nil {
			return err
		}
		client, err := a.client(true)
		if err != nil {
			return err
		}
		op, raw, err := waitForOperation(context.Background(), client, OperationID(opRef), opts)
		if err != nil {
			return err
		}
		if err := renderOperation(a, raw, op); err != nil {
			return err
		}
		if !opts.allowFailure {
			return operationFailure(op)
		}
		return nil
	case "list", "ls":
		res, err := parseCommandArgs(rest, map[string]flagDef{
			"service":        {Canonical: "service", TakesValue: true},
			"service-id":     {Canonical: "service", TakesValue: true},
			"environment":    {Canonical: "environment", TakesValue: true},
			"environment-id": {Canonical: "environment", TakesValue: true},
			"project":        {Canonical: "project", TakesValue: true},
			"project-id":     {Canonical: "project", TakesValue: true},
			"limit":          {Canonical: "limit", TakesValue: true},
		})
		if err != nil {
			return err
		}
		if res.help {
			return a.printHelp("usage: flotilla operations list [--service ID] [--environment ID] [--project ID]")
		}
		if err := extraArgs(res, 0); err != nil {
			return err
		}
		client, err := a.client(true)
		if err != nil {
			return err
		}
		query := url.Values{}
		if res.get("service") != "" {
			query.Set("service_id", res.get("service"))
		}
		if res.get("environment") != "" {
			query.Set("environment_id", res.get("environment"))
		}
		if res.get("project") != "" {
			query.Set("project_id", res.get("project"))
		}
		if res.has("limit") {
			if _, err := res.intValue("limit"); err != nil {
				return err
			}
			query.Set("limit", res.get("limit"))
		}
		items, err := client.ListAll(context.Background(), "/operations", query, "operations", a.requestOptions())
		if err != nil {
			return err
		}
		return renderOperations(a, items)
	case "get", "show":
		res, err := parseCommandArgs(rest, map[string]flagDef{})
		if err != nil {
			return err
		}
		if res.help {
			return a.printHelp("usage: flotilla operations get <operation>")
		}
		opRef, err := requirePositional(res, 0, "operation")
		if err != nil {
			return err
		}
		if err := extraArgs(res, 1); err != nil {
			return err
		}
		client, err := a.client(true)
		if err != nil {
			return err
		}
		raw, err := client.DoJSON(context.Background(), http.MethodGet, "/operations/"+pathSegment(opRef), nil, nil, a.requestOptions())
		if err != nil {
			return err
		}
		var op Operation
		if err := json.Unmarshal(raw, &op); err != nil {
			return fmt.Errorf("decode operation: %w", err)
		}
		return renderOperation(a, raw, op)
	case "cancel":
		res, err := parseCommandArgs(rest, map[string]flagDef{})
		if err != nil {
			return err
		}
		if res.help {
			return a.printHelp("usage: flotilla operations cancel <operation>")
		}
		opRef, err := requirePositional(res, 0, "operation")
		if err != nil {
			return err
		}
		if err := extraArgs(res, 1); err != nil {
			return err
		}
		client, err := a.client(true)
		if err != nil {
			return err
		}
		raw, err := client.DoJSON(context.Background(), http.MethodPost, "/operations/"+pathSegment(opRef)+"/cancel", nil, map[string]any{}, a.requestOptions())
		if err != nil {
			return err
		}
		var op Operation
		if err := json.Unmarshal(raw, &op); err != nil {
			return fmt.Errorf("decode operation: %w", err)
		}
		return renderOperation(a, raw, op)
	default:
		return usagef("unknown operations subcommand %q", sub)
	}
}
