// Package build turns a git repo into an immutable, locally-tagged image.
// If the repo (or build subdir) has a Dockerfile it is built with Docker/BuildKit;
// otherwise Nixpacks provides a zero-config build for Node/Python/Go and more.
package build

import (
        "context"
        "fmt"
        "io"
        "os"
        "os/exec"
        "path/filepath"
        "strings"
)

// Builder builds images from git sources.
type Builder struct{}

// New returns a Builder.
func New() *Builder { return &Builder{} }

// Request describes a build.
type Request struct {
        RepoURL   string
        GitRef    string
        BuildPath string // optional subdirectory within the repo
        Image     string // target image:tag (immutable, release-id based)
        StartCmd  string // optional start command (passed to nixpacks)
}

// Result is the build outcome.
type Result struct {
        Image     string
        GitCommit string
        Builder   string // "dockerfile" or "nixpacks"
}

// Build clones the repo, selects a build strategy, and produces the image.
// All build output is written to logw (never injected with secrets).
func (b *Builder) Build(ctx context.Context, req Request, logw io.Writer) (*Result, error) {
        dir, err := os.MkdirTemp("", "flotilla-build-*")
        if err != nil {
                return nil, err
        }
        defer os.RemoveAll(dir)

        // The control plane runs as root and may clone repositories owned by another
        // user (e.g. a local path, or a working copy prepared elsewhere). Git's
        // "dubious ownership" guard rejects those, and safe.directory is only honored
        // from a real config file (not -c or env-injected config). Point
        // GIT_CONFIG_GLOBAL at a managed file that trusts any path, while leaving the
        // system config (which carries the GitHub/GitLab credential helpers) intact.
        gitEnv, cleanup, err := gitConfigEnv()
        if err != nil {
                return nil, err
        }
        defer cleanup()

        fmt.Fprintf(logw, "==> Cloning %s (ref %s)\n", req.RepoURL, orDefault(req.GitRef, "default"))
        args := []string{"clone", "--depth", "1"}
        if req.GitRef != "" {
                args = append(args, "--branch", req.GitRef)
        }
        args = append(args, req.RepoURL, dir)
        if err := runCmdEnv(ctx, "", gitEnv, logw, "git", args...); err != nil {
                return nil, fmt.Errorf("git clone: %w", err)
        }

        commit, _ := gitCommit(ctx, dir, gitEnv)
        fmt.Fprintf(logw, "==> Commit %s\n", commit)

        buildCtx := dir
        if req.BuildPath != "" {
                buildCtx = filepath.Join(dir, req.BuildPath)
        }

        hasDockerfile := fileExists(filepath.Join(buildCtx, "Dockerfile"))
        var builder string
        if hasDockerfile {
                builder = "dockerfile"
                fmt.Fprintf(logw, "==> Dockerfile detected; building with BuildKit\n")
                env := append(os.Environ(), "DOCKER_BUILDKIT=1")
                if err := runCmdEnv(ctx, buildCtx, env, logw, "docker", "build", "-t", req.Image, "."); err != nil {
                        return nil, fmt.Errorf("docker build: %w", err)
                }
        } else {
                builder = "nixpacks"
                fmt.Fprintf(logw, "==> No Dockerfile; using Nixpacks zero-config build\n")
                nargs := []string{"build", buildCtx, "--name", req.Image}
                if req.StartCmd != "" {
                        nargs = append(nargs, "--start-cmd", req.StartCmd)
                }
                if err := runCmd(ctx, "", logw, "nixpacks", nargs...); err != nil {
                        return nil, fmt.Errorf("nixpacks build: %w", err)
                }
        }

        fmt.Fprintf(logw, "==> Built image %s via %s\n", req.Image, builder)
        return &Result{Image: req.Image, GitCommit: commit, Builder: builder}, nil
}

func gitCommit(ctx context.Context, dir string, env []string) (string, error) {
        cmd := exec.CommandContext(ctx, "git", "-C", dir, "rev-parse", "--short", "HEAD")
        cmd.Env = env
        out, err := cmd.Output()
        return strings.TrimSpace(string(out)), err
}

// gitConfigEnv returns an environment for git commands that trusts any
// repository path (safe.directory=*) via a managed GIT_CONFIG_GLOBAL file, while
// preserving GIT_CONFIG_SYSTEM (the credential helpers). The returned cleanup
// removes the temporary config file.
func gitConfigEnv() ([]string, func(), error) {
        f, err := os.CreateTemp("", "flotilla-gitconfig-*")
        if err != nil {
                return nil, func() {}, err
        }
        if _, err := f.WriteString("[safe]\n\tdirectory = *\n"); err != nil {
                f.Close()
                os.Remove(f.Name())
                return nil, func() {}, err
        }
        f.Close()
        env := append(os.Environ(), "GIT_CONFIG_GLOBAL="+f.Name())
        return env, func() { os.Remove(f.Name()) }, nil
}

func runCmd(ctx context.Context, dir string, logw io.Writer, name string, args ...string) error {
        return runCmdEnv(ctx, dir, os.Environ(), logw, name, args...)
}

func runCmdEnv(ctx context.Context, dir string, env []string, logw io.Writer, name string, args ...string) error {
        cmd := exec.CommandContext(ctx, name, args...)
        cmd.Dir = dir
        cmd.Env = env
        cmd.Stdout = logw
        cmd.Stderr = logw
        return cmd.Run()
}

func fileExists(p string) bool {
        _, err := os.Stat(p)
        return err == nil
}

func orDefault(s, d string) string {
        if s == "" {
                return d
        }
        return s
}
