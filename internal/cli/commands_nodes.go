package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os/exec"
	"strings"
	"time"
)

func (a *App) runNodes(args []string) error {
	if len(args) == 0 {
		return usagef("nodes subcommand is required")
	}
	sub := args[0]
	if sub == "ssh" {
		return a.runNodeSSH(args[1:])
	}
	rest := args[1:]
	defs := map[string]flagDef{
		"ttl":    {Canonical: "ttl", TakesValue: true},
		"hint":   {Canonical: "hint", TakesValue: true},
		"drain":  {Canonical: "drain"},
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
		return a.printHelp("usage: flotilla nodes list|get|enroll-key|drain|undrain|hint|remove|ssh")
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
		items, err := client.ListAll(context.Background(), "/nodes", nil, "nodes", a.requestOptions())
		if err != nil {
			return err
		}
		if a.global.JSON {
			return a.writeListJSON("nodes", items)
		}
		rows := make([][]string, 0, len(items))
		for _, item := range items {
			var n Node
			if err := json.Unmarshal(item, &n); err != nil {
				return fmt.Errorf("decode node: %w", err)
			}
			rows = append(rows, []string{string(n.ID), n.Name, string(n.Status), fmt.Sprintf("%t", n.Draining), n.Address, fmt.Sprintf("%d", n.ProxyPort), n.AgentVersion, fmt.Sprintf("%t", n.IsLocal)})
		}
		return writeTable(a.stdout, []string{"ID", "NAME", "STATUS", "DRAINING", "ADDRESS", "PORT", "AGENT", "LOCAL"}, rows)
	case "get", "show":
		ref, err := requirePositional(res, 0, "node")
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
		raw, err := client.DoJSON(context.Background(), http.MethodGet, "/nodes/"+pathSegment(ref), nil, nil, a.requestOptions())
		if err != nil {
			return err
		}
		if a.global.JSON {
			return a.writeJSON(raw)
		}
		var n Node
		if err := json.Unmarshal(raw, &n); err != nil {
			return fmt.Errorf("decode node: %w", err)
		}
		return writeTable(a.stdout, []string{"ID", "NAME", "STATUS", "DRAINING", "ADDRESS", "PORT", "AGENT", "OS", "ARCH", "HINT"}, [][]string{{
			string(n.ID), n.Name, string(n.Status), fmt.Sprintf("%t", n.Draining), n.Address, fmt.Sprintf("%d", n.ProxyPort), n.AgentVersion, n.OS, n.Arch, n.ConnectionHint,
		}})
	case "enroll-key", "enroll-keys", "key":
		if err := extraArgs(res, 0); err != nil {
			return err
		}
		body := map[string]any{}
		if res.has("ttl") {
			ttl, err := res.intValue("ttl")
			if err != nil {
				return err
			}
			body["ttl_seconds"] = ttl
		}
		client, err := a.client(true)
		if err != nil {
			return err
		}
		raw, err := client.DoJSON(context.Background(), http.MethodPost, "/nodes/enroll-keys", nil, body, a.requestOptions())
		if err != nil {
			return err
		}
		if a.global.JSON {
			return a.writeJSON(raw)
		}
		var out struct {
			Command   string    `json:"command"`
			ExpiresAt time.Time `json:"expires_at"`
		}
		if err := json.Unmarshal(raw, &out); err != nil {
			return fmt.Errorf("decode enrollment key: %w", err)
		}
		_, err = fmt.Fprintf(a.stdout, "%s\n(expires %s)\n", out.Command, formatTime(out.ExpiresAt))
		return err
	case "drain", "undrain":
		ref, err := requirePositional(res, 0, "node")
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
		raw, err := client.DoJSON(context.Background(), http.MethodPatch, "/nodes/"+pathSegment(ref), nil, map[string]any{"draining": sub == "drain"}, a.requestOptions())
		if err != nil {
			return err
		}
		return a.writeJSON(raw)
	case "hint":
		ref, err := requirePositional(res, 0, "node")
		if err != nil {
			return err
		}
		hint := res.get("hint")
		if hint == "" && len(res.args) > 1 {
			hint = res.args[1]
		}
		if len(res.args) > 2 {
			return usagef("unexpected argument %q", res.args[2])
		}
		client, err := a.client(true)
		if err != nil {
			return err
		}
		raw, err := client.DoJSON(context.Background(), http.MethodPatch, "/nodes/"+pathSegment(ref), nil, map[string]any{"connection_hint": hint}, a.requestOptions())
		if err != nil {
			return err
		}
		return a.writeJSON(raw)
	case "remove", "delete", "rm":
		ref, err := requirePositional(res, 0, "node")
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
		raw, err := client.DoJSON(context.Background(), http.MethodDelete, "/nodes/"+pathSegment(ref), nil, nil, a.requestOptions())
		if err != nil {
			return err
		}
		if a.global.JSON {
			return a.writeJSON(raw)
		}
		_, err = fmt.Fprintf(a.stdout, "removed node %s\n", ref)
		return err
	default:
		return usagef("unknown nodes subcommand %q", sub)
	}
}

func (a *App) runNodeSSH(args []string) error {
	if len(args) < 1 {
		return usagef("usage: flotilla nodes ssh <node> [-- command...]")
	}
	ref := args[0]
	extra := args[1:]
	if len(extra) > 0 && extra[0] == "--" {
		extra = extra[1:]
	}
	client, err := a.client(true)
	if err != nil {
		return err
	}
	raw, err := client.DoJSON(context.Background(), http.MethodGet, "/nodes/"+pathSegment(ref), nil, nil, a.requestOptions())
	if err != nil {
		return err
	}
	var n Node
	if err := json.Unmarshal(raw, &n); err != nil {
		return fmt.Errorf("decode node: %w", err)
	}
	if n.ConnectionHint == "" {
		return usagef("node %s has no connection hint; set one with: flotilla nodes hint %s user@host", ref, ref)
	}
	user := ""
	hostport := n.ConnectionHint
	if at := strings.LastIndex(hostport, "@"); at > 0 {
		user = hostport[:at]
		hostport = hostport[at+1:]
	}
	host := hostport
	port := ""
	if strings.Count(hostport, ":") == 1 {
		h, p, splitErr := net.SplitHostPort(hostport)
		if splitErr == nil {
			host = h
			port = p
		}
	} else if net.ParseIP(hostport) == nil {
		h, p, splitErr := net.SplitHostPort(hostport)
		if splitErr == nil {
			host = h
			port = p
		}
	}
	if host == "" || strings.HasPrefix(host, "-") || strings.HasPrefix(user, "-") {
		return usagef("node %s has an unsafe connection hint", ref)
	}
	target := host
	if user != "" {
		target = user + "@" + host
	}
	sshArgs := []string{}
	if port != "" {
		sshArgs = append(sshArgs, "-p", port)
	}
	sshArgs = append(sshArgs, target)
	sshArgs = append(sshArgs, extra...)
	cmd := exec.Command("ssh", sshArgs...)
	cmd.Stdin = a.stdin
	cmd.Stdout = a.stdout
	cmd.Stderr = a.stderr
	return cmd.Run()
}
