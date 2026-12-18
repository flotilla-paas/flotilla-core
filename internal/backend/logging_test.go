package backend

import "testing"

func TestManagedHostConfigLogRotation(t *testing.T) {
	hc := managedHostConfig()
	if hc.LogConfig.Type != "json-file" {
		t.Fatalf("log driver = %q, want json-file", hc.LogConfig.Type)
	}
	if hc.LogConfig.Config["max-size"] != "10m" {
		t.Fatalf("max-size = %q, want 10m", hc.LogConfig.Config["max-size"])
	}
	if hc.LogConfig.Config["max-file"] != "5" {
		t.Fatalf("max-file = %q, want 5", hc.LogConfig.Config["max-file"])
	}
	if hc.RestartPolicy.Name != "unless-stopped" {
		t.Fatalf("restart policy = %q, want unless-stopped", hc.RestartPolicy.Name)
	}
}
