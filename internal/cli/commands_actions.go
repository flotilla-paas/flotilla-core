package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
)

func actionFlagDefs(includeReplicas bool, includeRelease bool) map[string]flagDef {
	defs := map[string]flagDef{
		"yes":           {Canonical: "yes"},
		"y":             {Canonical: "yes"},
		"purge-data":    {Canonical: "purge-data"},
		"purge":         {Canonical: "purge-data"},
		"wait":          {Canonical: "wait"},
		"timeout":       {Canonical: "timeout", TakesValue: true},
		"poll":          {Canonical: "poll", TakesValue: true},
		"interval":      {Canonical: "poll", TakesValue: true},
		"events":        {Canonical: "events"},
		"allow-failure": {Canonical: "allow-failure"},
		"no-fail":       {Canonical: "allow-failure"},
	}
	if includeReplicas {
		defs["replicas"] = flagDef{Canonical: "replicas", TakesValue: true}
		defs["r"] = flagDef{Canonical: "replicas", TakesValue: true}
	}
	if includeRelease {
		defs["release"] = flagDef{Canonical: "release", TakesValue: true}
		defs["release-id"] = flagDef{Canonical: "release", TakesValue: true}
		defs["r"] = flagDef{Canonical: "release", TakesValue: true}
	}
	return defs
}

func (a *App) finishAction(res parseResult, op Operation, raw []byte) error {
	if res.boolValue("wait") {
		opts, err := parseWaitOptions(res)
		if err != nil {
			return err
		}
		client, err := a.client(true)
		if err != nil {
			return err
		}
		finalOp, finalRaw, err := waitForOperation(context.Background(), client, op.ID, opts)
		if err != nil {
			return err
		}
		op = finalOp
		raw = finalRaw
		if err := renderOperation(a, raw, op); err != nil {
			return err
		}
		if !opts.allowFailure {
			return operationFailure(op)
		}
		return nil
	}
	return renderOperation(a, raw, op)
}

func operationFailure(op Operation) error {
	switch op.Status {
	case OperationFailed:
		detail := op.Message
		if detail == "" {
			detail = op.FailureReason
		}
		if detail == "" {
			detail = op.ErrorCode
		}
		if detail == "" {
			detail = "failed"
		}
		return fmt.Errorf("operation %s failed: %s", op.ID, detail)
	case OperationCancelled:
		return fmt.Errorf("operation %s cancelled", op.ID)
	case OperationPending, OperationRunning, OperationSucceeded:
		return nil
	default:
		return nil
	}
}

func (a *App) runDeploy(args []string) error {
	res, err := parseCommandArgs(args, actionFlagDefs(false, false))
	if err != nil {
		return err
	}
	if res.help {
		return a.printHelp("usage: flotilla deploy <service> [--wait]")
	}
	serviceRef, err := requirePositional(res, 0, "service")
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
	path := "/services/" + pathSegment(serviceRef) + "/deploy"
	raw, err := client.DoJSON(context.Background(), http.MethodPost, path, nil, map[string]any{}, a.requestOptions())
	if err != nil {
		return err
	}
	var op Operation
	if err := json.Unmarshal(raw, &op); err != nil {
		return fmt.Errorf("decode operation: %w", err)
	}
	return a.finishAction(res, op, raw)
}

func (a *App) runScale(args []string) error {
	res, err := parseCommandArgs(args, actionFlagDefs(true, false))
	if err != nil {
		return err
	}
	if res.help {
		return a.printHelp("usage: flotilla scale <service> --replicas N [--wait]")
	}
	serviceRef, err := requirePositional(res, 0, "service")
	if err != nil {
		return err
	}
	replicas := 0
	if res.has("replicas") {
		replicas, err = res.intValue("replicas")
		if err != nil {
			return err
		}
	} else if len(res.args) > 1 {
		var parseErr error
		replicas, parseErr = parseIntArg(res.args[1], "replicas")
		if parseErr != nil {
			return parseErr
		}
	} else {
		return usagef("replicas is required")
	}
	if replicas < 1 {
		return usagef("replicas must be at least 1")
	}
	if len(res.args) > 2 {
		return usagef("unexpected argument %q", res.args[2])
	}
	client, err := a.client(true)
	if err != nil {
		return err
	}
	path := "/services/" + pathSegment(serviceRef) + "/scale"
	raw, err := client.DoJSON(context.Background(), http.MethodPost, path, nil, map[string]any{"replicas": replicas}, a.requestOptions())
	if err != nil {
		return err
	}
	var op Operation
	if err := json.Unmarshal(raw, &op); err != nil {
		return fmt.Errorf("decode operation: %w", err)
	}
	return a.finishAction(res, op, raw)
}

func (a *App) runRollback(args []string) error {
	res, err := parseCommandArgs(args, actionFlagDefs(false, true))
	if err != nil {
		return err
	}
	if res.help {
		return a.printHelp("usage: flotilla rollback <service> --release <release> [--wait]")
	}
	serviceRef, err := requirePositional(res, 0, "service")
	if err != nil {
		return err
	}
	releaseRef := res.get("release")
	if releaseRef == "" && len(res.args) > 1 {
		releaseRef = res.args[1]
	}
	if releaseRef == "" {
		return usagef("release is required")
	}
	if len(res.args) > 2 {
		return usagef("unexpected argument %q", res.args[2])
	}
	client, err := a.client(true)
	if err != nil {
		return err
	}
	path := "/services/" + pathSegment(serviceRef) + "/rollback"
	raw, err := client.DoJSON(context.Background(), http.MethodPost, path, nil, map[string]any{"release_id": releaseRef}, a.requestOptions())
	if err != nil {
		return err
	}
	var op Operation
	if err := json.Unmarshal(raw, &op); err != nil {
		return fmt.Errorf("decode operation: %w", err)
	}
	return a.finishAction(res, op, raw)
}

func (a *App) runDestroy(args []string) error {
	res, err := parseCommandArgs(args, actionFlagDefs(false, false))
	if err != nil {
		return err
	}
	if res.help {
		return a.printHelp("usage: flotilla destroy <service> --yes [--purge-data] [--wait]")
	}
	serviceRef, err := requirePositional(res, 0, "service")
	if err != nil {
		return err
	}
	if err := extraArgs(res, 1); err != nil {
		return err
	}
	if !res.boolValue("yes") {
		return usagef("destroy requires --yes")
	}
	client, err := a.client(true)
	if err != nil {
		return err
	}
	path := "/services/" + pathSegment(serviceRef)
	body := map[string]any{}
	if res.boolValue("purge-data") {
		body["purge_data"] = true
	}
	raw, err := client.DoJSON(context.Background(), http.MethodDelete, path, nil, body, a.requestOptions())
	if err != nil {
		return err
	}
	var op Operation
	if err := json.Unmarshal(raw, &op); err != nil {
		return fmt.Errorf("decode operation: %w", err)
	}
	return a.finishAction(res, op, raw)
}

func parseIntArg(raw, label string) (int, error) {
	n, err := strconv.Atoi(raw)
	if err != nil {
		return 0, usagef("invalid %s: %q", label, raw)
	}
	return n, nil
}
