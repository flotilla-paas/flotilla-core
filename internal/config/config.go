package config

import (
	"os"
	"path/filepath"
	"strings"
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

	PublicDomain        string
	LegacyCookieDomains []string
	ConsoleOrigin       string
	CORSOrigins         []string
	TrustedProxies      []string
	TrustedProxySecret  string
	LocalTest           bool
}

func Default() Config {
	root := envOr("FLOTILLA_ROOT", "/var/lib/flotilla")
	localTest := envBool("FLOTILLA_LOCAL_TEST") || envBool("FLOTILLA_LOCAL_TEST_MODE")
	defaultDomain := "flotilla.local"
	if localTest {
		defaultDomain = "flotilla.test"
	}
	publicSuffix := envOr("FLOTILLA_PUBLIC_SUFFIX", defaultDomain)
	publicDomain := envOr("FLOTILLA_PUBLIC_DOMAIN", publicSuffix)
	consoleOrigin := envOr("FLOTILLA_CONSOLE_ORIGIN", "https://console."+publicDomain)
	return Config{
		Root:                root,
		DBPath:              filepath.Join(root, "data", "flotilla.db"),
		KeyPath:             filepath.Join(root, "data", "secret.key"),
		DeployDir:           filepath.Join(root, "deploy"),
		NginxConfDir:        envOr("FLOTILLA_NGINX_CONF_DIR", "/etc/nginx/conf.d"),
		ListenAddr:          envOr("FLOTILLA_LISTEN", "127.0.0.1:8099"),
		PublicSuffix:        publicSuffix,
		InternalSuffix:      envOr("FLOTILLA_INTERNAL_SUFFIX", "vm.internal"),
		IngressMode:         envOr("FLOTILLA_INGRESS_MODE", "generic"),
		PublicDomain:        publicDomain,
		LegacyCookieDomains: NormalizeCookieDomains(publicDomain, os.Getenv("FLOTILLA_COOKIE_DOMAIN")),
		ConsoleOrigin:       consoleOrigin,
		CORSOrigins:         envList("FLOTILLA_CORS_ORIGINS", []string{"https://" + publicDomain, consoleOrigin}),
		TrustedProxies:      envList("FLOTILLA_TRUSTED_PROXIES", nil),
		TrustedProxySecret:  strings.TrimSpace(os.Getenv("FLOTILLA_TRUSTED_PROXY_SECRET")),
		LocalTest:           localTest,
	}
}

func NormalizeCookieDomains(values ...string) []string {
	var out []string
	seen := map[string]struct{}{}
	for _, raw := range values {
		domain := strings.TrimSpace(raw)
		if domain == "" {
			continue
		}
		domain = "." + strings.TrimPrefix(domain, ".")
		key := strings.ToLower(domain)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, domain)
	}
	return out
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func envBool(k string) bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(k))) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

func envList(k string, def []string) []string {
	raw := strings.TrimSpace(os.Getenv(k))
	if raw == "" {
		return def
	}
	var out []string
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part != "" {
			out = append(out, part)
		}
	}
	return out
}
