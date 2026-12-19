package reconciler

import (
	"context"
	"reflect"
	"testing"

	"github.com/flotilla-paas/flotilla-core/internal/store"
)

func TestParseImageStartCmd(t *testing.T) {
	cases := []struct {
		name    string
		raw     string
		want    []string
		wantErr bool
	}{
		{name: "flag only", raw: "--port=18080", want: []string{"--port=18080"}},
		{name: "multi arg", raw: "python3 -m http.server 18080", want: []string{"python3", "-m", "http.server", "18080"}},
		{name: "quotes", raw: `sh -c 'echo "hello world"'`, want: []string{"sh", "-c", `echo "hello world"`}},
		{name: "escaped space", raw: `echo hello\ world`, want: []string{"echo", "hello world"}},
		{name: "empty", raw: "   ", wantErr: true},
		{name: "unterminated", raw: `sh -c "echo`, wantErr: true},
		{name: "trailing escape", raw: `echo hi\`, wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseImageStartCmd(tc.raw)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("parseImageStartCmd(%q) = %v, want error", tc.raw, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseImageStartCmd(%q): %v", tc.raw, err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("parseImageStartCmd(%q) = %v, want %v", tc.raw, got, tc.want)
			}
		})
	}
}

func TestBuildIntentImageStartCmdIsCMDOverrideNotShell(t *testing.T) {
	ctx := context.Background()
	ctrl, be := newTestController(t)
	p, err := ctrl.CreateProject(ctx, "Start Cmd")
	if err != nil {
		t.Fatalf("create project: %v", err)
	}
	envs, err := ctrl.Store().ListEnvironments(ctx, p.ID)
	if err != nil {
		t.Fatalf("list environments: %v", err)
	}
	sv, err := ctrl.CreateService(ctx, CreateServiceInput{
		ProjectID:     p.ID,
		EnvironmentID: envs[0].ID,
		Name:          "whoami",
		Type:          store.TypeWeb,
		Source:        store.SourceImage,
		Image:         "traefik/whoami:latest",
		StartCmd:      "--port=18080",
		ContainerPort: 18080,
		HealthPath:    "/",
	})
	if err != nil {
		t.Fatalf("create service: %v", err)
	}
	if _, err := ctrl.Deploy(ctx, sv.ID); err != nil {
		t.Fatalf("deploy: %v", err)
	}
	want := []string{"--port=18080"}
	if !reflect.DeepEqual(be.reconcileIntent.Command, want) {
		t.Fatalf("intent command = %#v, want %#v", be.reconcileIntent.Command, want)
	}
}
