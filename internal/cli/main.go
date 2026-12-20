package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/flotilla-paas/flotilla-core/internal/version"
)

type App struct {
	stdin    io.Reader
	stdout   io.Writer
	stderr   io.Writer
	global   globalOptions
	stored   Config
	settings Config
	cfgPath  string
}

func Main(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 1 && (args[0] == "version" || args[0] == "--version" || args[0] == "-v") {
		if _, err := fmt.Fprintf(stdout, "flotilla %s\n", version.String()); err != nil {
			return 1
		}
		return 0
	}
	global, rest, err := extractGlobals(args)
	if err != nil {
		writeErrLine(stderr, err)
		return 2
	}
	path, err := configPath(global.ConfigOverride)
	if err != nil {
		writeErrLine(stderr, err)
		return 1
	}
	stored, err := LoadConfig(path)
	if err != nil {
		writeErrLine(stderr, err)
		return 1
	}
	settings := stored
	applyEnvironmentAndGlobals(&settings, global)
	app := &App{
		stdin:    stdin,
		stdout:   stdout,
		stderr:   stderr,
		global:   global,
		stored:   stored,
		settings: settings,
		cfgPath:  path,
	}
	err = app.Run(rest)
	if err == nil {
		return 0
	}
	var usage *UsageError
	if errors.As(err, &usage) {
		writeErrLine(stderr, err)
		return 2
	}
	writeErrLine(stderr, err)
	return 1
}

func writeErrLine(w io.Writer, err error) {
	if _, werr := fmt.Fprintf(w, "error: %v\n", err); werr != nil {
		return
	}
}

func applyEnvironmentAndGlobals(settings *Config, global globalOptions) {
	if value := strings.TrimSpace(os.Getenv("FLOTILLA_API_URL")); value != "" {
		settings.APIURL = value
	}
	if value := os.Getenv("FLOTILLA_TOKEN"); value != "" {
		settings.Token = value
		settings.TokenID = ""
	}
	if value := strings.TrimSpace(os.Getenv("FLOTILLA_CA_FILE")); value != "" {
		settings.CAFile = value
	}
	if global.APIURLSet {
		settings.APIURL = global.APIURL
	}
	if global.Token != "" {
		settings.Token = global.Token
		settings.TokenID = ""
	}
	if global.CAFile != "" {
		settings.CAFile = global.CAFile
	}
}

func (a *App) Run(args []string) error {
	if len(args) == 0 {
		return a.printUsage(usageText)
	}
	if args[0] == "help" || args[0] == "--help" || args[0] == "-h" {
		return a.printUsage(usageText)
	}
	command := args[0]
	rest := args[1:]
	switch command {
	case "auth":
		return a.runAuth(rest)
	case "whoami", "status":
		return a.runWhoami(rest)
	case "projects":
		return a.runProjects(rest)
	case "environments":
		return a.runEnvironments(rest)
	case "services":
		return a.runServices(rest)
	case "nodes":
		return a.runNodes(rest)
	case "deploy":
		return a.runDeploy(rest)
	case "scale":
		return a.runScale(rest)
	case "rollback":
		return a.runRollback(rest)
	case "destroy":
		return a.runDestroy(rest)
	case "operations":
		return a.runOperations(rest)
	case "logs":
		return a.runLogs(rest)
	case "metrics":
		return a.runMetrics(rest)
	case "env", "envs":
		return a.runEnv(rest)
	case "domains":
		return a.runDomains(rest)
	case "attachments":
		return a.runAttachments(rest)
	case "tokens":
		return a.runTokens(rest)
	case "backups":
		return a.runBackups(rest)
	case "webhook":
		return a.runWebhook(rest)
	default:
		return usagef("unknown command %q", command)
	}
}

func (a *App) client(requireToken bool) (*Client, error) {
	if strings.TrimSpace(a.settings.APIURL) == "" {
		return nil, errors.New("API URL is not configured; run flotilla auth login or set FLOTILLA_API_URL")
	}
	if requireToken && strings.TrimSpace(a.settings.Token) == "" {
		return nil, errors.New("not authenticated; run flotilla auth login or set FLOTILLA_TOKEN")
	}
	return NewClient(a.settings.APIURL, a.settings.Token, a.settings.CAFile)
}

func (a *App) printUsage(line string) error {
	_, err := fmt.Fprint(a.stdout, line)
	return err
}

func (a *App) printHelp(line string) error {
	_, err := fmt.Fprintln(a.stdout, line)
	return err
}

func ignoreError(err error) {
	if err != nil {
		return
	}
}

func (a *App) requestOptions() requestOptions {
	return requestOptions{IdempotencyKey: a.global.IdempotencyKey}
}

const usageText = `usage: flotilla <command> [options]

Commands:
  auth login|logout|whoami|status
  projects list|get|create|update|delete
  environments list|get|create
  services list|get|create|update|delete
  nodes list|get|enroll-key|drain|undrain|hint|remove|ssh
  deploy <service> [--wait]
  scale <service> --replicas N [--wait]
  rollback <service> --release <release> [--wait]
  destroy <service> --yes [--purge-data] [--wait]
  operations list|get|wait|cancel
  logs <service> [--tail N] [--since T] [--filter S] [--follow]
  metrics <service> [--range 5m|1h|24h]
  env list|set|import|delete <service> [options]
  domains list|add|remove <service> [options]
  attachments list|add|remove <service> [options]
  tokens create|list|revoke [options]
  backups create|list|get|download|restore|delete [options]
  webhook show|rotate <service> [--ref branch]
  whoami | status

Global options:
  --api-url URL       override API URL (env FLOTILLA_API_URL)
  --token TOKEN       override API token (env FLOTILLA_TOKEN)
  --ca-file PATH      custom CA certificate (env FLOTILLA_CA_FILE)
  --config PATH       config file path (env FLOTILLA_CONFIG)
  --json              machine-readable JSON output
  --idempotency-key K mutation idempotency key
`
