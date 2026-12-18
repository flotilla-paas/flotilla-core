package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func (a *App) runEnv(args []string) error {
	if len(args) == 0 {
		return usagef("env subcommand is required")
	}
	sub := args[0]
	rest := args[1:]
	defs := map[string]flagDef{
		"secret":  {Canonical: "secret"},
		"restart": {Canonical: "restart"},
		"value":   {Canonical: "value", TakesValue: true},
		"file":    {Canonical: "file", TakesValue: true},
		"yes":     {Canonical: "yes"},
		"y":       {Canonical: "yes"},
	}
	res, err := parseCommandArgs(rest, defs)
	if err != nil {
		return err
	}
	if res.help {
		return a.printHelp("usage: flotilla env list|set|import|delete <service> [options]")
	}
	switch sub {
	case "list", "ls":
		sid, err := requirePositional(res, 0, "service")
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
		raw, err := client.DoJSON(context.Background(), http.MethodGet, "/services/"+pathSegment(sid)+"/env", nil, nil, a.requestOptions())
		if err != nil {
			return err
		}
		if a.global.JSON {
			return a.writeJSON(raw)
		}
		var body struct {
			Env []struct {
				Key       string    `json:"key"`
				Secret    bool      `json:"secret"`
				UpdatedAt time.Time `json:"updated_at"`
			} `json:"env"`
		}
		if err := json.Unmarshal(raw, &body); err != nil {
			return fmt.Errorf("decode env: %w", err)
		}
		rows := make([][]string, 0, len(body.Env))
		for _, e := range body.Env {
			rows = append(rows, []string{e.Key, fmt.Sprintf("%t", e.Secret), formatTime(e.UpdatedAt)})
		}
		return writeTable(a.stdout, []string{"KEY", "SECRET", "UPDATED"}, rows)
	case "set":
		sid, err := requirePositional(res, 0, "service")
		if err != nil {
			return err
		}
		key, err := requirePositional(res, 1, "key")
		if err != nil {
			return err
		}
		value := res.get("value")
		if value == "" && len(res.args) > 2 {
			value = res.args[2]
		}
		if value == "" && !res.has("value") {
			data, rerr := io.ReadAll(a.stdin)
			if rerr != nil {
				return fmt.Errorf("read value: %w", rerr)
			}
			value = strings.TrimSuffix(string(data), "\n")
		}
		if len(res.args) > 3 {
			return usagef("unexpected argument %q", res.args[3])
		}
		client, err := a.client(true)
		if err != nil {
			return err
		}
		raw, err := client.DoJSON(context.Background(), http.MethodPut, "/services/"+pathSegment(sid)+"/env", nil, map[string]any{
			"key": key, "value": value, "secret": res.boolValue("secret"), "restart": res.boolValue("restart"),
		}, a.requestOptions())
		if err != nil {
			return err
		}
		if a.global.JSON {
			return a.writeJSON(raw)
		}
		_, err = fmt.Fprintf(a.stdout, "set env %s\n", key)
		return err
	case "import":
		sid, err := requirePositional(res, 0, "service")
		if err != nil {
			return err
		}
		file := res.get("file")
		if file == "" && len(res.args) > 1 {
			file = res.args[1]
		}
		if file == "" {
			return usagef("env import file is required")
		}
		if len(res.args) > 2 {
			return usagef("unexpected argument %q", res.args[2])
		}
		var content []byte
		if file == "-" {
			content, err = io.ReadAll(a.stdin)
		} else {
			content, err = os.ReadFile(file)
		}
		if err != nil {
			return fmt.Errorf("read env file: %w", err)
		}
		client, err := a.client(true)
		if err != nil {
			return err
		}
		raw, err := client.DoJSON(context.Background(), http.MethodPost, "/services/"+pathSegment(sid)+"/env/import", nil, map[string]any{
			"dotenv": string(content), "secret": res.boolValue("secret"), "restart": res.boolValue("restart"),
		}, a.requestOptions())
		if err != nil {
			return err
		}
		if a.global.JSON {
			return a.writeJSON(raw)
		}
		_, err = fmt.Fprintln(a.stdout, "imported env")
		return err
	case "delete", "rm", "remove":
		sid, err := requirePositional(res, 0, "service")
		if err != nil {
			return err
		}
		key, err := requirePositional(res, 1, "key")
		if err != nil {
			return err
		}
		if err := extraArgs(res, 2); err != nil {
			return err
		}
		if !res.boolValue("yes") {
			return usagef("deleting an env var requires --yes")
		}
		client, err := a.client(true)
		if err != nil {
			return err
		}
		query := url.Values{}
		if res.boolValue("restart") {
			query.Set("restart", "true")
		}
		raw, err := client.DoJSON(context.Background(), http.MethodDelete, "/services/"+pathSegment(sid)+"/env/"+url.PathEscape(key), query, nil, a.requestOptions())
		if err != nil {
			return err
		}
		if a.global.JSON {
			return a.writeJSON(raw)
		}
		_, err = fmt.Fprintf(a.stdout, "deleted env %s\n", key)
		return err
	default:
		return usagef("unknown env subcommand %q", sub)
	}
}

func (a *App) runDomains(args []string) error {
	if len(args) == 0 {
		return usagef("domains subcommand is required")
	}
	sub := args[0]
	rest := args[1:]
	res, err := parseCommandArgs(rest, map[string]flagDef{
		"yes": {Canonical: "yes"},
		"y":   {Canonical: "yes"},
	})
	if err != nil {
		return err
	}
	if res.help {
		return a.printHelp("usage: flotilla domains list|add|remove <service> [hostname|domain]")
	}
	switch sub {
	case "list", "ls":
		sid, err := requirePositional(res, 0, "service")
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
		items, err := client.ListAll(context.Background(), "/services/"+pathSegment(sid)+"/domains", nil, "domains", a.requestOptions())
		if err != nil {
			return err
		}
		if a.global.JSON {
			return a.writeListJSON("domains", items)
		}
		rows := make([][]string, 0, len(items))
		for _, raw := range items {
			var d struct {
				ID                DomainID     `json:"id"`
				Hostname          string       `json:"hostname"`
				Managed           bool         `json:"managed"`
				DomainType        string       `json:"domain_type"`
				Status            DomainStatus `json:"status"`
				CertificateStatus string       `json:"certificate_status"`
				ExpiresAt         string       `json:"certificate_expires_at"`
				DNSInstructions   string       `json:"dns_instructions"`
			}
			if err := json.Unmarshal(raw, &d); err != nil {
				return fmt.Errorf("decode domain: %w", err)
			}
			kind := d.DomainType
			if kind == "" {
				if d.Managed {
					kind = "managed"
				} else {
					kind = "custom"
				}
			}
			rows = append(rows, []string{string(d.ID), d.Hostname, kind, string(d.Status), d.CertificateStatus, d.ExpiresAt, d.DNSInstructions})
		}
		return writeTable(a.stdout, []string{"ID", "HOSTNAME", "TYPE", "STATUS", "CERT", "EXPIRES", "DNS"}, rows)
	case "add", "create":
		sid, err := requirePositional(res, 0, "service")
		if err != nil {
			return err
		}
		hostname, err := requirePositional(res, 1, "hostname")
		if err != nil {
			return err
		}
		if err := extraArgs(res, 2); err != nil {
			return err
		}
		client, err := a.client(true)
		if err != nil {
			return err
		}
		raw, err := client.DoJSON(context.Background(), http.MethodPost, "/services/"+pathSegment(sid)+"/domains", nil, map[string]any{"hostname": hostname}, a.requestOptions())
		if err != nil {
			return err
		}
		if a.global.JSON {
			return a.writeJSON(raw)
		}
		var d struct {
			ID              DomainID `json:"id"`
			Hostname        string   `json:"hostname"`
			DNSInstructions string   `json:"dns_instructions"`
		}
		if err := json.Unmarshal(raw, &d); err != nil {
			return fmt.Errorf("decode domain: %w", err)
		}
		_, err = fmt.Fprintf(a.stdout, "added domain %s (%s)\n%s\n", d.Hostname, d.ID, d.DNSInstructions)
		return err
	case "remove", "delete", "rm":
		sid, err := requirePositional(res, 0, "service")
		if err != nil {
			return err
		}
		did, err := requirePositional(res, 1, "domain")
		if err != nil {
			return err
		}
		if err := extraArgs(res, 2); err != nil {
			return err
		}
		if !res.boolValue("yes") {
			return usagef("removing a domain requires --yes")
		}
		client, err := a.client(true)
		if err != nil {
			return err
		}
		raw, err := client.DoJSON(context.Background(), http.MethodDelete, "/services/"+pathSegment(sid)+"/domains/"+pathSegment(did), nil, nil, a.requestOptions())
		if err != nil {
			return err
		}
		if a.global.JSON {
			return a.writeJSON(raw)
		}
		_, err = fmt.Fprintf(a.stdout, "removed domain %s\n", did)
		return err
	default:
		return usagef("unknown domains subcommand %q", sub)
	}
}

func (a *App) runAttachments(args []string) error {
	if len(args) == 0 {
		return usagef("attachments subcommand is required")
	}
	sub := args[0]
	rest := args[1:]
	res, err := parseCommandArgs(rest, map[string]flagDef{
		"provider":    {Canonical: "provider", TakesValue: true},
		"provider-id": {Canonical: "provider", TakesValue: true},
		"env-key":     {Canonical: "env-key", TakesValue: true},
		"yes":         {Canonical: "yes"},
		"y":           {Canonical: "yes"},
	})
	if err != nil {
		return err
	}
	if res.help {
		return a.printHelp("usage: flotilla attachments list|add|remove <service> [options]")
	}
	switch sub {
	case "list", "ls":
		sid, err := requirePositional(res, 0, "service")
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
		items, err := client.ListAll(context.Background(), "/services/"+pathSegment(sid)+"/attachments", nil, "attachments", a.requestOptions())
		if err != nil {
			return err
		}
		if a.global.JSON {
			return a.writeListJSON("attachments", items)
		}
		rows := make([][]string, 0, len(items))
		for _, raw := range items {
			var att struct {
				ID         AttachmentID `json:"id"`
				ProviderID ServiceID    `json:"provider_id"`
				EnvKey     string       `json:"env_key"`
			}
			if err := json.Unmarshal(raw, &att); err != nil {
				return fmt.Errorf("decode attachment: %w", err)
			}
			rows = append(rows, []string{string(att.ID), string(att.ProviderID), att.EnvKey})
		}
		return writeTable(a.stdout, []string{"ID", "PROVIDER", "ENV_KEY"}, rows)
	case "add", "create":
		sid, err := requirePositional(res, 0, "service")
		if err != nil {
			return err
		}
		provider := res.get("provider")
		if provider == "" && len(res.args) > 1 {
			provider = res.args[1]
		}
		if provider == "" {
			return usagef("provider is required")
		}
		if len(res.args) > 2 {
			return usagef("unexpected argument %q", res.args[2])
		}
		envKey := res.get("env-key")
		if envKey == "" {
			envKey = "DATABASE_URL"
		}
		client, err := a.client(true)
		if err != nil {
			return err
		}
		raw, err := client.DoJSON(context.Background(), http.MethodPost, "/services/"+pathSegment(sid)+"/attach", nil, map[string]any{"provider_id": provider, "env_key": envKey}, a.requestOptions())
		if err != nil {
			return err
		}
		if a.global.JSON {
			return a.writeJSON(raw)
		}
		_, err = fmt.Fprintf(a.stdout, "attached %s as %s\n", provider, envKey)
		return err
	case "remove", "delete", "rm":
		sid, err := requirePositional(res, 0, "service")
		if err != nil {
			return err
		}
		aid, err := requirePositional(res, 1, "attachment")
		if err != nil {
			return err
		}
		if err := extraArgs(res, 2); err != nil {
			return err
		}
		if !res.boolValue("yes") {
			return usagef("removing an attachment requires --yes")
		}
		client, err := a.client(true)
		if err != nil {
			return err
		}
		raw, err := client.DoJSON(context.Background(), http.MethodDelete, "/services/"+pathSegment(sid)+"/attach/"+pathSegment(aid), nil, nil, a.requestOptions())
		if err != nil {
			return err
		}
		if a.global.JSON {
			return a.writeJSON(raw)
		}
		_, err = fmt.Fprintf(a.stdout, "removed attachment %s\n", aid)
		return err
	default:
		return usagef("unknown attachments subcommand %q", sub)
	}
}

func (a *App) runTokens(args []string) error {
	if len(args) == 0 {
		return usagef("tokens subcommand is required")
	}
	sub := args[0]
	rest := args[1:]
	res, err := parseCommandArgs(rest, map[string]flagDef{
		"name":       {Canonical: "name", TakesValue: true},
		"n":          {Canonical: "name", TakesValue: true},
		"expires-in": {Canonical: "expires-in", TakesValue: true},
		"expires-at": {Canonical: "expires-at", TakesValue: true},
		"yes":        {Canonical: "yes"},
		"y":          {Canonical: "yes"},
	})
	if err != nil {
		return err
	}
	if res.help {
		return a.printHelp("usage: flotilla tokens create|list|revoke [options]")
	}
	switch sub {
	case "create", "new":
		body := map[string]any{}
		name := res.get("name")
		if name == "" && len(res.args) > 0 {
			name = res.args[0]
		}
		if name != "" {
			body["name"] = name
		}
		if len(res.args) > 1 {
			return usagef("unexpected argument %q", res.args[1])
		}
		if res.has("expires-in") {
			seconds, perr := parseIntArg(res.get("expires-in"), "expires-in")
			if perr != nil || seconds <= 0 {
				return usagef("invalid expires-in: %q", res.get("expires-in"))
			}
			body["expires_in"] = seconds
		}
		if res.has("expires-at") {
			if _, perr := time.Parse(time.RFC3339, res.get("expires-at")); perr != nil {
				return usagef("invalid expires-at: %q", res.get("expires-at"))
			}
			body["expires_at"] = res.get("expires-at")
		}
		client, err := a.client(true)
		if err != nil {
			return err
		}
		raw, err := client.DoJSON(context.Background(), http.MethodPost, "/auth/tokens", nil, body, a.requestOptions())
		if err != nil {
			return err
		}
		if a.global.JSON {
			return a.writeJSON(raw)
		}
		var out TokenCreateResponse
		if err := json.Unmarshal(raw, &out); err != nil {
			return fmt.Errorf("decode token: %w", err)
		}
		_, err = fmt.Fprintf(a.stdout, "created token %s (%s)\n%s\n", out.APIToken.ID, out.APIToken.Name, out.Token)
		return err
	case "list", "ls":
		if err := extraArgs(res, 0); err != nil {
			return err
		}
		client, err := a.client(true)
		if err != nil {
			return err
		}
		raw, err := client.DoJSON(context.Background(), http.MethodGet, "/auth/tokens", nil, nil, a.requestOptions())
		if err != nil {
			return err
		}
		if a.global.JSON {
			return a.writeJSON(raw)
		}
		var out TokenListResponse
		if err := json.Unmarshal(raw, &out); err != nil {
			return fmt.Errorf("decode tokens: %w", err)
		}
		rows := make([][]string, 0, len(out.Tokens))
		for _, t := range out.Tokens {
			expires := "-"
			if t.ExpiresAt != nil {
				expires = formatTime(*t.ExpiresAt)
			}
			rows = append(rows, []string{string(t.ID), t.Name, string(t.Scope), t.Prefix, formatTime(t.CreatedAt), expires})
		}
		return writeTable(a.stdout, []string{"ID", "NAME", "SCOPE", "PREFIX", "CREATED", "EXPIRES"}, rows)
	case "revoke", "delete", "rm":
		tid, err := requirePositional(res, 0, "token")
		if err != nil {
			return err
		}
		if err := extraArgs(res, 1); err != nil {
			return err
		}
		if !res.boolValue("yes") {
			return usagef("revoking a token requires --yes")
		}
		client, err := a.client(true)
		if err != nil {
			return err
		}
		raw, err := client.DoJSON(context.Background(), http.MethodDelete, "/auth/tokens/"+pathSegment(tid), nil, nil, a.requestOptions())
		if err != nil {
			return err
		}
		if a.global.JSON {
			return a.writeJSON(raw)
		}
		_, err = fmt.Fprintf(a.stdout, "revoked token %s\n", tid)
		return err
	default:
		return usagef("unknown tokens subcommand %q", sub)
	}
}

func (a *App) runBackups(args []string) error {
	if len(args) == 0 {
		return usagef("backups subcommand is required")
	}
	sub := args[0]
	rest := args[1:]
	res, err := parseCommandArgs(rest, map[string]flagDef{
		"yes":  {Canonical: "yes"},
		"y":    {Canonical: "yes"},
		"wait": {Canonical: "wait"},
	})
	if err != nil {
		return err
	}
	if res.help {
		return a.printHelp("usage: flotilla backups create|list|get|download|restore|delete [args]")
	}
	switch sub {
	case "create":
		sid, err := requirePositional(res, 0, "service")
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
		raw, err := client.DoJSON(context.Background(), http.MethodPost, "/services/"+pathSegment(sid)+"/backups", nil, map[string]any{}, a.requestOptions())
		if err != nil {
			return err
		}
		if a.global.JSON {
			return a.writeJSON(raw)
		}
		var b struct {
			ID        BackupID `json:"id"`
			Filename  string   `json:"filename"`
			SizeBytes int64    `json:"size_bytes"`
		}
		if err := json.Unmarshal(raw, &b); err != nil {
			return fmt.Errorf("decode backup: %w", err)
		}
		_, err = fmt.Fprintf(a.stdout, "created backup %s (%s, %d bytes)\n", b.ID, b.Filename, b.SizeBytes)
		return err
	case "list", "ls":
		sid, err := requirePositional(res, 0, "service")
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
		items, err := client.ListAll(context.Background(), "/services/"+pathSegment(sid)+"/backups", nil, "backups", a.requestOptions())
		if err != nil {
			return err
		}
		if a.global.JSON {
			return a.writeListJSON("backups", items)
		}
		rows := make([][]string, 0, len(items))
		for _, raw := range items {
			var b struct {
				ID        BackupID `json:"id"`
				Filename  string   `json:"filename"`
				SizeBytes int64    `json:"size_bytes"`
				CreatedAt string   `json:"created_at"`
			}
			if err := json.Unmarshal(raw, &b); err != nil {
				return fmt.Errorf("decode backup: %w", err)
			}
			rows = append(rows, []string{string(b.ID), b.Filename, fmt.Sprint(b.SizeBytes), b.CreatedAt})
		}
		return writeTable(a.stdout, []string{"ID", "FILENAME", "SIZE", "CREATED"}, rows)
	case "get", "show":
		bid, err := requirePositional(res, 0, "backup")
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
		raw, err := client.DoJSON(context.Background(), http.MethodGet, "/backups/"+pathSegment(bid), nil, nil, a.requestOptions())
		if err != nil {
			return err
		}
		return a.writeJSON(raw)
	case "download":
		bid, err := requirePositional(res, 0, "backup")
		if err != nil {
			return err
		}
		dest, err := requirePositional(res, 1, "path")
		if err != nil {
			return err
		}
		if err := extraArgs(res, 2); err != nil {
			return err
		}
		client, err := a.client(true)
		if err != nil {
			return err
		}
		resp, err := client.Stream(context.Background(), "/backups/"+pathSegment(bid)+"/download", nil, a.requestOptions())
		if err != nil {
			return err
		}
		defer func() {
			ignoreError(resp.Body.Close())
		}()
		dir := filepath.Dir(dest)
		tmp, err := os.CreateTemp(dir, ".flotilla-backup-*")
		if err != nil {
			return fmt.Errorf("create download file: %w", err)
		}
		tmpName := tmp.Name()
		if err := tmp.Chmod(0o600); err != nil {
			ignoreError(tmp.Close())
			ignoreError(os.Remove(tmpName))
			return err
		}
		if _, err := io.Copy(tmp, resp.Body); err != nil {
			ignoreError(tmp.Close())
			ignoreError(os.Remove(tmpName))
			return fmt.Errorf("download backup: %w", err)
		}
		if err := tmp.Close(); err != nil {
			ignoreError(os.Remove(tmpName))
			return err
		}
		if err := os.Rename(tmpName, dest); err != nil {
			ignoreError(os.Remove(tmpName))
			return err
		}
		if a.global.JSON {
			return a.writeJSON([]byte(fmt.Sprintf(`{"path":%q,"status":"downloaded"}`, dest)))
		}
		_, err = fmt.Fprintf(a.stdout, "downloaded backup %s to %s\n", bid, dest)
		return err
	case "restore":
		bid, err := requirePositional(res, 0, "backup")
		if err != nil {
			return err
		}
		if err := extraArgs(res, 1); err != nil {
			return err
		}
		if !res.boolValue("yes") {
			return usagef("restoring a backup requires --yes")
		}
		client, err := a.client(true)
		if err != nil {
			return err
		}
		raw, err := client.DoJSON(context.Background(), http.MethodPost, "/backups/"+pathSegment(bid)+"/restore", nil, map[string]any{}, a.requestOptions())
		if err != nil {
			return err
		}
		var op Operation
		if err := json.Unmarshal(raw, &op); err != nil {
			return fmt.Errorf("decode operation: %w", err)
		}
		if res.boolValue("wait") {
			finalOp, finalRaw, werr := waitForOperation(context.Background(), client, op.ID, waitOptions{timeout: 10 * time.Minute, poll: 250 * time.Millisecond})
			if werr != nil {
				return werr
			}
			if err := renderOperation(a, finalRaw, finalOp); err != nil {
				return err
			}
			return operationFailure(finalOp)
		}
		return renderOperation(a, raw, op)
	case "delete", "rm", "remove":
		bid, err := requirePositional(res, 0, "backup")
		if err != nil {
			return err
		}
		if err := extraArgs(res, 1); err != nil {
			return err
		}
		if !res.boolValue("yes") {
			return usagef("deleting a backup requires --yes")
		}
		client, err := a.client(true)
		if err != nil {
			return err
		}
		raw, err := client.DoJSON(context.Background(), http.MethodDelete, "/backups/"+pathSegment(bid), nil, nil, a.requestOptions())
		if err != nil {
			return err
		}
		if a.global.JSON {
			return a.writeJSON(raw)
		}
		_, err = fmt.Fprintf(a.stdout, "deleted backup %s\n", bid)
		return err
	default:
		return usagef("unknown backups subcommand %q", sub)
	}
}

func (a *App) runWebhook(args []string) error {
	if len(args) == 0 {
		return usagef("webhook subcommand is required")
	}
	sub := args[0]
	rest := args[1:]
	res, err := parseCommandArgs(rest, map[string]flagDef{
		"ref":    {Canonical: "ref", TakesValue: true},
		"branch": {Canonical: "ref", TakesValue: true},
	})
	if err != nil {
		return err
	}
	if res.help {
		return a.printHelp("usage: flotilla webhook show|rotate <service> [--ref branch]")
	}
	sid, err := requirePositional(res, 0, "service")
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
	switch sub {
	case "show", "get":
		raw, err := client.DoJSON(context.Background(), http.MethodGet, "/services/"+pathSegment(sid)+"/webhook", nil, nil, a.requestOptions())
		if err != nil {
			return err
		}
		if a.global.JSON {
			return a.writeJSON(raw)
		}
		var out struct {
			EndpointURL string `json:"endpoint_url"`
			Ref         string `json:"ref"`
		}
		if err := json.Unmarshal(raw, &out); err != nil {
			return fmt.Errorf("decode webhook: %w", err)
		}
		_, err = fmt.Fprintf(a.stdout, "endpoint: %s\nref: %s\n", out.EndpointURL, out.Ref)
		return err
	case "rotate":
		body := map[string]any{}
		if res.get("ref") != "" {
			body["ref"] = res.get("ref")
		}
		raw, err := client.DoJSON(context.Background(), http.MethodPost, "/services/"+pathSegment(sid)+"/webhook/rotate", nil, body, a.requestOptions())
		if err != nil {
			return err
		}
		if a.global.JSON {
			return a.writeJSON(raw)
		}
		var out struct {
			EndpointURL string `json:"endpoint_url"`
			Ref         string `json:"ref"`
			Secret      string `json:"secret"`
		}
		if err := json.Unmarshal(raw, &out); err != nil {
			return fmt.Errorf("decode webhook: %w", err)
		}
		_, err = fmt.Fprintf(a.stdout, "endpoint: %s\nref: %s\nsecret: %s\n", out.EndpointURL, out.Ref, out.Secret)
		return err
	default:
		return usagef("unknown webhook subcommand %q", sub)
	}
}
