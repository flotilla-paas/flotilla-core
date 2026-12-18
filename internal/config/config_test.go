package config

import (
	"reflect"
	"testing"
)

func clearAuthEnv(t *testing.T) {
	t.Helper()
	for _, key := range []string{
		"FLOTILLA_PUBLIC_DOMAIN",
		"FLOTILLA_PUBLIC_SUFFIX",
		"FLOTILLA_COOKIE_DOMAIN",
		"FLOTILLA_CONSOLE_ORIGIN",
		"FLOTILLA_CORS_ORIGINS",
		"FLOTILLA_TRUSTED_PROXIES",
		"FLOTILLA_TRUSTED_PROXY_SECRET",
		"FLOTILLA_LOCAL_TEST",
		"FLOTILLA_LOCAL_TEST_MODE",
	} {
		t.Setenv(key, "")
	}
}

func TestAuthConfigDefaultsFromPublicDomain(t *testing.T) {
	clearAuthEnv(t)
	t.Setenv("FLOTILLA_PUBLIC_DOMAIN", "example.com")
	t.Setenv("FLOTILLA_PUBLIC_SUFFIX", "example.com")
	t.Setenv("FLOTILLA_COOKIE_DOMAIN", ".example.com")
	cfg := Default()
	if cfg.PublicDomain != "example.com" || cfg.PublicSuffix != "example.com" {
		t.Fatalf("public domain/suffix = %q/%q", cfg.PublicDomain, cfg.PublicSuffix)
	}
	if !reflect.DeepEqual(cfg.LegacyCookieDomains, []string{".example.com"}) {
		t.Fatalf("legacy cookie domains = %v", cfg.LegacyCookieDomains)
	}
	if cfg.ConsoleOrigin != "https://console.example.com" {
		t.Fatalf("console origin = %q", cfg.ConsoleOrigin)
	}
	want := []string{"https://example.com", "https://console.example.com"}
	if !reflect.DeepEqual(cfg.CORSOrigins, want) {
		t.Fatalf("cors origins = %v, want %v", cfg.CORSOrigins, want)
	}
}

func TestLegacyCookieDomainsIncludeExplicitPriorOverride(t *testing.T) {
	clearAuthEnv(t)
	t.Setenv("FLOTILLA_PUBLIC_DOMAIN", "flotilla.example.com")
	t.Setenv("FLOTILLA_COOKIE_DOMAIN", ".example.com")
	cfg := Default()
	want := []string{".flotilla.example.com", ".example.com"}
	if !reflect.DeepEqual(cfg.LegacyCookieDomains, want) {
		t.Fatalf("legacy cookie domains = %v, want %v", cfg.LegacyCookieDomains, want)
	}
}

func TestTrustedProxiesParsing(t *testing.T) {
	clearAuthEnv(t)
	t.Setenv("FLOTILLA_TRUSTED_PROXIES", "127.0.0.1, 10.0.0.0/8")
	cfg := Default()
	want := []string{"127.0.0.1", "10.0.0.0/8"}
	if !reflect.DeepEqual(cfg.TrustedProxies, want) {
		t.Fatalf("trusted proxies = %v, want %v", cfg.TrustedProxies, want)
	}
}

func TestTrustedProxySecretParsing(t *testing.T) {
	clearAuthEnv(t)
	t.Setenv("FLOTILLA_TRUSTED_PROXY_SECRET", "  top-secret  ")
	cfg := Default()
	if cfg.TrustedProxySecret != "top-secret" {
		t.Fatalf("trusted proxy secret = %q", cfg.TrustedProxySecret)
	}
}

func TestLocalTestModeAndExplicitCORS(t *testing.T) {
	clearAuthEnv(t)
	t.Setenv("FLOTILLA_LOCAL_TEST", "true")
	t.Setenv("FLOTILLA_CORS_ORIGINS", "https://one.test, https://two.test")
	cfg := Default()
	if !cfg.LocalTest || cfg.PublicDomain != "flotilla.test" || cfg.PublicSuffix != "flotilla.test" {
		t.Fatalf("local test config = %+v", cfg)
	}
	want := []string{"https://one.test", "https://two.test"}
	if !reflect.DeepEqual(cfg.CORSOrigins, want) {
		t.Fatalf("cors origins = %v, want %v", cfg.CORSOrigins, want)
	}
}
