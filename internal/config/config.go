package config

import (
	"os"
	"path/filepath"
)

type Config struct {
	Root string

	DBPath string

	KeyPath string

	DeployDir string

	NginxConfDir string

	ListenAddr string

	PublicSuffix string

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
