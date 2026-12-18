package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
)

func pathSegment(value string) string {
	return url.PathEscape(value)
}

func (a *App) runProjects(args []string) error {
	if len(args) == 0 {
		return usagef("projects subcommand is required")
	}
	sub := args[0]
	rest := args[1:]
	defs := map[string]flagDef{
		"name":   {Canonical: "name", TakesValue: true},
		"n":      {Canonical: "name", TakesValue: true},
		"yes":    {Canonical: "yes"},
		"y":      {Canonical: "yes"},
		"limit":  {Canonical: "limit", TakesValue: true},
		"cursor": {Canonical: "cursor", TakesValue: true},
	}
	res, err := parseCommandArgs(rest, defs)
	if err != nil {
		return err
	}
	if res.help {
		return a.printHelp("usage: flotilla projects list|get|create|update|delete")
	}
	switch sub {
	case "list", "ls":
		if err := extraArgs(res, 0); err != nil {
			return err
		}
		client, err := a.client(true)
		if err != nil {
			return err
		}
		query := url.Values{}
		if res.has("limit") {
			if _, err := res.intValue("limit"); err != nil {
				return err
			}
			query.Set("limit", res.get("limit"))
		}
		if res.has("cursor") {
			query.Set("cursor", res.get("cursor"))
		}
		items, err := client.ListAll(context.Background(), "/projects", query, "projects", a.requestOptions())
		if err != nil {
			return err
		}
		return renderProjects(a, items)
	case "get", "show":
		ref, err := requirePositional(res, 0, "project")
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
		raw, err := client.DoJSON(context.Background(), http.MethodGet, "/projects/"+pathSegment(ref), nil, nil, a.requestOptions())
		if err != nil {
			return err
		}
		var p Project
		if err := json.Unmarshal(raw, &p); err != nil {
			return fmt.Errorf("decode project: %w", err)
		}
		return renderProject(a, raw, p)
	case "create", "new":
		name := res.get("name")
		if name == "" && len(res.args) > 0 {
			name = res.args[0]
		}
		if name == "" {
			return usagef("project name is required")
		}
		if len(res.args) > 1 {
			return usagef("unexpected argument %q", res.args[1])
		}
		client, err := a.client(true)
		if err != nil {
			return err
		}
		raw, err := client.DoJSON(context.Background(), http.MethodPost, "/projects", nil, map[string]string{"name": name}, a.requestOptions())
		if err != nil {
			return err
		}
		var p Project
		if err := json.Unmarshal(raw, &p); err != nil {
			return fmt.Errorf("decode project: %w", err)
		}
		return renderProject(a, raw, p)
	case "update", "edit":
		ref, err := requirePositional(res, 0, "project")
		if err != nil {
			return err
		}
		name := res.get("name")
		if name == "" && len(res.args) > 1 {
			name = res.args[1]
		}
		if name == "" {
			return usagef("new project name is required")
		}
		if len(res.args) > 2 {
			return usagef("unexpected argument %q", res.args[2])
		}
		client, err := a.client(true)
		if err != nil {
			return err
		}
		raw, err := client.DoJSON(context.Background(), http.MethodPatch, "/projects/"+pathSegment(ref), nil, map[string]string{"name": name}, a.requestOptions())
		if err != nil {
			return err
		}
		var p Project
		if err := json.Unmarshal(raw, &p); err != nil {
			return fmt.Errorf("decode project: %w", err)
		}
		return renderProject(a, raw, p)
	case "delete", "rm", "remove":
		ref, err := requirePositional(res, 0, "project")
		if err != nil {
			return err
		}
		if err := extraArgs(res, 1); err != nil {
			return err
		}
		if !res.boolValue("yes") {
			return usagef("deleting a project requires --yes")
		}
		client, err := a.client(true)
		if err != nil {
			return err
		}
		raw, err := client.DoJSON(context.Background(), http.MethodDelete, "/projects/"+pathSegment(ref), nil, nil, a.requestOptions())
		if err != nil {
			return err
		}
		if a.global.JSON {
			return a.writeJSON(raw)
		}
		_, err = fmt.Fprintf(a.stdout, "deleted project %s\n", ref)
		return err
	default:
		return usagef("unknown projects subcommand %q", sub)
	}
}

func (a *App) runEnvironments(args []string) error {
	if len(args) == 0 {
		return usagef("environments subcommand is required")
	}
	sub := args[0]
	rest := args[1:]
	defs := map[string]flagDef{
		"project": {Canonical: "project", TakesValue: true},
		"p":       {Canonical: "project", TakesValue: true},
		"name":    {Canonical: "name", TakesValue: true},
		"n":       {Canonical: "name", TakesValue: true},
		"limit":   {Canonical: "limit", TakesValue: true},
	}
	res, err := parseCommandArgs(rest, defs)
	if err != nil {
		return err
	}
	if res.help {
		return a.printHelp("usage: flotilla environments list|get|create")
	}
	switch sub {
	case "list", "ls":
		projectRef := res.get("project")
		if projectRef == "" && len(res.args) > 0 {
			projectRef = res.args[0]
		}
		if projectRef == "" {
			return usagef("project is required")
		}
		if len(res.args) > 1 {
			return usagef("unexpected argument %q", res.args[1])
		}
		client, err := a.client(true)
		if err != nil {
			return err
		}
		query := url.Values{}
		if res.has("limit") {
			if _, err := res.intValue("limit"); err != nil {
				return err
			}
			query.Set("limit", res.get("limit"))
		}
		items, err := client.ListAll(context.Background(), "/projects/"+pathSegment(projectRef)+"/environments", query, "environments", a.requestOptions())
		if err != nil {
			return err
		}
		return renderEnvironments(a, items)
	case "get", "show":
		envRef, err := requirePositional(res, 0, "environment")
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
		raw, err := client.DoJSON(context.Background(), http.MethodGet, "/environments/"+pathSegment(envRef), nil, nil, a.requestOptions())
		if err != nil {
			return err
		}
		var env Environment
		if err := json.Unmarshal(raw, &env); err != nil {
			return fmt.Errorf("decode environment: %w", err)
		}
		return renderEnvironment(a, raw, env)
	case "create", "new":
		projectRef := res.get("project")
		name := res.get("name")
		pos := res.args
		if projectRef == "" && len(pos) > 0 {
			projectRef = pos[0]
			if name == "" && len(pos) > 1 {
				name = pos[1]
			}
		} else if projectRef != "" && name == "" && len(pos) > 0 {
			name = pos[0]
		}
		if projectRef == "" {
			return usagef("project is required")
		}
		if name == "" {
			return usagef("environment name is required")
		}
		client, err := a.client(true)
		if err != nil {
			return err
		}
		raw, err := client.DoJSON(context.Background(), http.MethodPost, "/projects/"+pathSegment(projectRef)+"/environments", nil, map[string]string{"name": name}, a.requestOptions())
		if err != nil {
			return err
		}
		var env Environment
		if err := json.Unmarshal(raw, &env); err != nil {
			return fmt.Errorf("decode environment: %w", err)
		}
		return renderEnvironment(a, raw, env)
	default:
		return usagef("unknown environments subcommand %q", sub)
	}
}

func serviceFlagDefs() map[string]flagDef {
	return map[string]flagDef{
		"environment":    {Canonical: "environment", TakesValue: true},
		"e":              {Canonical: "environment", TakesValue: true},
		"env":            {Canonical: "environment", TakesValue: true},
		"name":           {Canonical: "name", TakesValue: true},
		"n":              {Canonical: "name", TakesValue: true},
		"type":           {Canonical: "type", TakesValue: true},
		"t":              {Canonical: "type", TakesValue: true},
		"source":         {Canonical: "source", TakesValue: true},
		"image":          {Canonical: "image", TakesValue: true},
		"repo-url":       {Canonical: "repo-url", TakesValue: true},
		"repo":           {Canonical: "repo-url", TakesValue: true},
		"git-ref":        {Canonical: "git-ref", TakesValue: true},
		"build-path":     {Canonical: "build-path", TakesValue: true},
		"start-cmd":      {Canonical: "start-cmd", TakesValue: true},
		"port":           {Canonical: "port", TakesValue: true},
		"container-port": {Canonical: "port", TakesValue: true},
		"health-path":    {Canonical: "health-path", TakesValue: true},
		"replicas":       {Canonical: "replicas", TakesValue: true},
		"engine":         {Canonical: "engine", TakesValue: true},
		"data-path":      {Canonical: "data-path", TakesValue: true},
		"yes":            {Canonical: "yes"},
		"y":              {Canonical: "yes"},
		"limit":          {Canonical: "limit", TakesValue: true},
		"wait":           {Canonical: "wait"},
		"timeout":        {Canonical: "timeout", TakesValue: true},
		"poll":           {Canonical: "poll", TakesValue: true},
		"interval":       {Canonical: "poll", TakesValue: true},
		"events":         {Canonical: "events"},
		"allow-failure":  {Canonical: "allow-failure"},
		"no-fail":        {Canonical: "allow-failure"},
	}
}

func serviceBody(res parseResult, includeName bool) (map[string]any, error) {
	body := map[string]any{}
	if includeName {
		body["name"] = res.get("name")
	}
	for _, key := range []string{"type", "source", "image", "repo-url", "git-ref", "build-path", "start-cmd", "health-path", "engine", "data-path"} {
		if !res.has(key) {
			continue
		}
		jsonKey := map[string]string{
			"repo-url":    "repo_url",
			"git-ref":     "git_ref",
			"build-path":  "build_path",
			"start-cmd":   "start_cmd",
			"health-path": "health_path",
			"data-path":   "data_path",
		}[key]
		if jsonKey == "" {
			jsonKey = key
		}
		body[jsonKey] = res.get(key)
	}
	if res.has("port") {
		port, err := res.intValue("port")
		if err != nil {
			return nil, err
		}
		body["container_port"] = port
	}
	if res.has("replicas") {
		replicas, err := res.intValue("replicas")
		if err != nil {
			return nil, err
		}
		body["replicas"] = replicas
	}
	return body, nil
}

func (a *App) runServices(args []string) error {
	if len(args) == 0 {
		return usagef("services subcommand is required")
	}
	sub := args[0]
	rest := args[1:]
	switch sub {
	case "deploy":
		return a.runDeploy(rest)
	case "scale":
		return a.runScale(rest)
	case "rollback":
		return a.runRollback(rest)
	case "destroy":
		return a.runDestroy(rest)
	}
	defs := serviceFlagDefs()
	res, err := parseCommandArgs(rest, defs)
	if err != nil {
		return err
	}
	if res.help {
		return a.printHelp("usage: flotilla services list|get|create|update|delete")
	}
	switch sub {
	case "list", "ls":
		envRef := res.get("environment")
		if envRef == "" && len(res.args) > 0 {
			envRef = res.args[0]
		}
		if envRef == "" {
			return usagef("environment is required")
		}
		if len(res.args) > 1 {
			return usagef("unexpected argument %q", res.args[1])
		}
		client, err := a.client(true)
		if err != nil {
			return err
		}
		query := url.Values{}
		if res.has("limit") {
			if _, err := res.intValue("limit"); err != nil {
				return err
			}
			query.Set("limit", res.get("limit"))
		}
		items, err := client.ListAll(context.Background(), "/environments/"+pathSegment(envRef)+"/services", query, "services", a.requestOptions())
		if err != nil {
			return err
		}
		return renderServices(a, items)
	case "get", "show":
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
		raw, err := client.DoJSON(context.Background(), http.MethodGet, "/services/"+pathSegment(serviceRef), nil, nil, a.requestOptions())
		if err != nil {
			return err
		}
		var svc Service
		if err := json.Unmarshal(raw, &svc); err != nil {
			return fmt.Errorf("decode service: %w", err)
		}
		return renderService(a, raw, svc)
	case "create", "new":
		envRef := res.get("environment")
		name := res.get("name")
		pos := res.args
		if envRef == "" && len(pos) > 0 {
			envRef = pos[0]
			if name == "" && len(pos) > 1 {
				name = pos[1]
			}
		} else if envRef != "" && name == "" && len(pos) > 0 {
			name = pos[0]
		}
		if envRef == "" {
			return usagef("environment is required")
		}
		if name == "" {
			return usagef("service name is required")
		}
		body, err := serviceBody(res, false)
		if err != nil {
			return err
		}
		body["name"] = name
		client, err := a.client(true)
		if err != nil {
			return err
		}
		raw, err := client.DoJSON(context.Background(), http.MethodPost, "/environments/"+pathSegment(envRef)+"/services", nil, body, a.requestOptions())
		if err != nil {
			return err
		}
		var svc Service
		if err := json.Unmarshal(raw, &svc); err != nil {
			return fmt.Errorf("decode service: %w", err)
		}
		return renderService(a, raw, svc)
	case "update", "edit":
		serviceRef, err := requirePositional(res, 0, "service")
		if err != nil {
			return err
		}
		if err := extraArgs(res, 1); err != nil {
			return err
		}
		body, err := serviceBody(res, false)
		if err != nil {
			return err
		}
		if len(body) == 0 {
			return usagef("at least one service field is required to update")
		}
		client, err := a.client(true)
		if err != nil {
			return err
		}
		raw, err := client.DoJSON(context.Background(), http.MethodPatch, "/services/"+pathSegment(serviceRef), nil, body, a.requestOptions())
		if err != nil {
			return err
		}
		var svc Service
		if err := json.Unmarshal(raw, &svc); err != nil {
			return fmt.Errorf("decode service: %w", err)
		}
		return renderService(a, raw, svc)
	case "delete", "rm", "remove":
		serviceRef, err := requirePositional(res, 0, "service")
		if err != nil {
			return err
		}
		if err := extraArgs(res, 1); err != nil {
			return err
		}
		if !res.boolValue("yes") {
			return usagef("deleting a service requires --yes")
		}
		client, err := a.client(true)
		if err != nil {
			return err
		}
		raw, err := client.DoJSON(context.Background(), http.MethodDelete, "/services/"+pathSegment(serviceRef), nil, map[string]any{}, a.requestOptions())
		if err != nil {
			return err
		}
		var op Operation
		if err := json.Unmarshal(raw, &op); err != nil {
			return fmt.Errorf("decode operation: %w", err)
		}
		return a.finishAction(res, op, raw)
	default:
		return usagef("unknown services subcommand %q", sub)
	}
}
