package dogfood

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDogfoodAssets(t *testing.T) {
	root := filepath.Join("..", "..", "examples", "dogfood")
	required := []string{
		"website/Dockerfile",
		"website/index.html",
		"docs/Dockerfile",
		"docs/index.html",
		"status/Dockerfile",
		"status/index.html",
		"demo/Dockerfile",
		"demo/app.py",
		"README.md",
	}
	for _, rel := range required {
		if _, err := os.Stat(filepath.Join(root, rel)); err != nil {
			t.Fatalf("missing dogfood asset %s: %v", rel, err)
		}
	}
	website, err := os.ReadFile(filepath.Join(root, "website", "index.html"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(website), "api.") || !strings.Contains(string(website), "/login") {
		t.Fatalf("website login link is not domain-relative: %s", website)
	}
	demo, err := os.ReadFile(filepath.Join(root, "demo", "app.py"))
	if err != nil {
		t.Fatal(err)
	}
	for _, wanted := range []string{"/health", "DATABASE_URL", "database_reachable"} {
		if !strings.Contains(string(demo), wanted) {
			t.Fatalf("demo app missing %q", wanted)
		}
	}
	dockerfile, err := os.ReadFile(filepath.Join(root, "demo", "Dockerfile"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(dockerfile), "python:3.12-alpine") {
		t.Fatalf("demo Dockerfile runtime = %s", dockerfile)
	}
}
