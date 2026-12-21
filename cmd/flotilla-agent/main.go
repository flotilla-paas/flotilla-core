package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"

	"github.com/flotilla-paas/flotilla-core/internal/backend"
	"github.com/flotilla-paas/flotilla-core/internal/fleet"
	"github.com/flotilla-paas/flotilla-core/internal/version"
)

func ignoreWrite(_ int, err error) {}

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	switch os.Args[1] {
	case "version", "--version", "-v":
		if _, err := fmt.Fprintf(os.Stdout, "flotilla-agent %s\n", version.String()); err != nil {
			os.Exit(1)
		}
	case "enroll":
		if err := runEnroll(os.Args[2:]); err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			os.Exit(1)
		}
	case "run":
		if err := runAgent(os.Args[2:]); err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			os.Exit(1)
		}
	case "help", "--help", "-h":
		usage()
	default:
		fmt.Fprintf(os.Stderr, "error: unknown command %q\n", os.Args[1])
		usage()
		os.Exit(2)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: flotilla-agent <enroll|run|version> [options]")
	fmt.Fprintln(os.Stderr, "  enroll <enrollment-key> [--name NAME] [--address HOST] [--proxy-listen ADDR] [--config PATH] [--no-start]")
	fmt.Fprintln(os.Stderr, "  run [--config PATH]")
}

func runEnroll(args []string) error {
	cfgPath := fleet.DefaultAgentConfigPath()
	opts := fleet.EnrollOptions{ProxyListen: "0.0.0.0:18080"}
	key := ""
	noStart := false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--config":
			i++
			if i >= len(args) {
				return errors.New("--config requires a value")
			}
			cfgPath = args[i]
		case strings.HasPrefix(arg, "--config="):
			cfgPath = strings.TrimPrefix(arg, "--config=")
		case arg == "--name":
			i++
			if i >= len(args) {
				return errors.New("--name requires a value")
			}
			opts.Name = args[i]
		case strings.HasPrefix(arg, "--name="):
			opts.Name = strings.TrimPrefix(arg, "--name=")
		case arg == "--address":
			i++
			if i >= len(args) {
				return errors.New("--address requires a value")
			}
			opts.Address = args[i]
		case strings.HasPrefix(arg, "--address="):
			opts.Address = strings.TrimPrefix(arg, "--address=")
		case arg == "--proxy-listen":
			i++
			if i >= len(args) {
				return errors.New("--proxy-listen requires a value")
			}
			opts.ProxyListen = args[i]
		case strings.HasPrefix(arg, "--proxy-listen="):
			opts.ProxyListen = strings.TrimPrefix(arg, "--proxy-listen=")
		case arg == "--no-start":
			noStart = true
		case strings.HasPrefix(arg, "-"):
			return fmt.Errorf("unknown option %s", arg)
		default:
			if key != "" {
				return fmt.Errorf("unexpected argument %q", arg)
			}
			key = arg
		}
	}
	if key == "" {
		return errors.New("enrollment key is required")
	}
	cfg, err := fleet.EnrollAgent(context.Background(), key, opts)
	if err != nil {
		return err
	}
	if err := fleet.SaveAgentConfig(cfgPath, cfg); err != nil {
		return fmt.Errorf("save agent config: %w", err)
	}
	ignoreWrite(fmt.Fprintf(os.Stdout, "enrolled node %s; config written to %s\n", cfg.NodeID, cfgPath))
	if noStart {
		return nil
	}
	if _, err := os.Stat("/run/systemd/system"); err == nil {
		if _, err := exec.LookPath("systemctl"); err == nil {
			enableCmd := exec.Command("systemctl", "enable", "flotilla-agent")
			enableOut, enableErr := enableCmd.CombinedOutput()
			restartCmd := exec.Command("systemctl", "restart", "flotilla-agent")
			restartOut, restartErr := restartCmd.CombinedOutput()
			if enableErr != nil || restartErr != nil {
				if enableErr != nil {
					fmt.Fprintf(os.Stderr, "warning: could not enable flotilla-agent service: %v: %s\n", enableErr, strings.TrimSpace(string(enableOut)))
				}
				if restartErr != nil {
					fmt.Fprintf(os.Stderr, "warning: could not restart flotilla-agent service: %v: %s\n", restartErr, strings.TrimSpace(string(restartOut)))
				}
				ignoreWrite(fmt.Fprintln(os.Stdout, "start or restart it manually with: systemctl restart flotilla-agent"))
				return nil
			}
			ignoreWrite(fmt.Fprintln(os.Stdout, "flotilla-agent service enabled and restarted"))
			return nil
		}
	}
	ignoreWrite(fmt.Fprintln(os.Stdout, "start flotilla-agent with: flotilla-agent run"))
	return nil
}

func runAgent(args []string) error {
	cfgPath := fleet.DefaultAgentConfigPath()
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--config":
			i++
			if i >= len(args) {
				return errors.New("--config requires a value")
			}
			cfgPath = args[i]
		case strings.HasPrefix(arg, "--config="):
			cfgPath = strings.TrimPrefix(arg, "--config=")
		case arg == "--help" || arg == "-h":
			usage()
			return nil
		default:
			return fmt.Errorf("unknown option %s", arg)
		}
	}
	cfg, err := fleet.LoadAgentConfig(cfgPath)
	if err != nil {
		return err
	}
	if override := strings.TrimSpace(os.Getenv("FLOTILLA_AGENT_PROXY_LISTEN")); override != "" {
		cfg.ProxyListen = override
	}
	logger := log.New(os.Stdout, "flotilla-agent ", log.LstdFlags|log.Lmsgprefix)
	logf := func(f string, a ...any) { logger.Printf(f, a...) }
	proxy, err := fleet.NewLocalProxy(cfg.ProxyListen, logf)
	if err != nil {
		return fmt.Errorf("agent proxy: %w", err)
	}
	proxy.Start()
	defer proxy.Close()
	db, err := backend.NewDockerBackend(proxy, logf)
	if err != nil {
		return fmt.Errorf("docker backend: %w", err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			logf("close docker backend: %v", err)
		}
	}()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		<-sig
		cancel()
	}()
	logf("agent %s starting; control-plane=%s proxy-listen=%s", cfg.NodeID, cfg.Endpoint, cfg.ProxyListen)
	fleet.RunAgent(ctx, cfg, db, logf)
	return nil
}
