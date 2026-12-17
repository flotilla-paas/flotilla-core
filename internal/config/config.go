package config

import (
	"os"
	"path/filepath"
)

// Config holds runtime configuration for the Flotilla control plane.
type Config struct {
	// Root is the base directory for all Flotilla state (DB, key, deploy files).
	Root string
	// DBPath is the SQLite database file path.
	DBPath string
	// KeyPath is the envelope-encryption master key file path (0600).
	KeyPath string
	// DeployDir holds generated nginx vhosts (symlinked into /etc/nginx/conf.d).
	DeployDir string
	// NginxConfDir is where vhosts are symlinked for nginx to pick up.
	NginxConfDir string
	// ListenAddr is the control-plane REST/SSE bind address.
	ListenAddr string
	// PublicSuffix is the public DNS suffix for allocated subdomains.
	PublicSuffix string
	// InternalSuffix is the nginx server_name suffix (native hostname convention).
	InternalSuffix string
	IngressMode    string
}

func Default() Config {
	root := envOr("FLOTILLA_ROOT", "/var/lib/flotilla")
	return Config{
		Root:           root,
		DBPath:         filepath.Join(root, "data", "flotilla.db"),
		KeyPath:        filepath.Join(root, "data", "secret.key"),
		DeployDir:      filepath.Join(root, "deploy"),
		NginxConfDir:   envOr("FLOTILLA_NGINX_CONF_DIR", "/etc/nginx/conf.d"),
		ListenAddr:     envOr("FLOTILLA_LISTEN", "127.0.0.1:8099"),
		PublicSuffix:   envOr("FLOTILLA_PUBLIC_SUFFIX", "flotilla.local"),
		InternalSuffix: envOr("FLOTILLA_INTERNAL_SUFFIX", "vm.internal"),
		IngressMode:    envOr("FLOTILLA_INGRESS_MODE", "generic"),
	}
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
