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

type Builder struct{}

func New() *Builder { return &Builder{} }

type Request struct {
	RepoURL   string
	GitRef    string
	BuildPath string
	Image     string
	StartCmd  string
}

type Result struct {
	Image       string
	ImageDigest string
	GitCommit   string
	Builder     string
}

func (b *Builder) Build(ctx context.Context, req Request, logw io.Writer) (res *Result, err error) {
	dir, err := os.MkdirTemp("", "flotilla-build-*")
	if err != nil {
		return nil, err
	}
	defer func() {
		if rmErr := os.RemoveAll(dir); rmErr != nil && err == nil {
			err = fmt.Errorf("remove build dir: %w", rmErr)
		}
	}()
	gitEnv, cleanup, err := gitConfigEnv()
	if err != nil {
		return nil, err
	}
	defer func() {
		if rmErr := cleanup(); rmErr != nil && err == nil {
			err = fmt.Errorf("remove git config: %w", rmErr)
		}
	}()
	if err := writeLog(logw, "==> Cloning %s (ref %s)\n", req.RepoURL, orDefault(req.GitRef, "default")); err != nil {
		return nil, err
	}
	args := []string{"clone", "--depth", "1"}
	if req.GitRef != "" {
		args = append(args, "--branch", req.GitRef)
	}
	args = append(args, req.RepoURL, dir)
	if err := runCmdEnv(ctx, "", gitEnv, logw, "git", args...); err != nil {
		return nil, fmt.Errorf("git clone: %w", err)
	}

	commit, err := gitCommit(ctx, dir, gitEnv)
	if err != nil {
		return nil, fmt.Errorf("git commit: %w", err)
	}
	if err := writeLog(logw, "==> Commit %s\n", commit); err != nil {
		return nil, err
	}

	buildCtx := dir
	if req.BuildPath != "" {
		buildCtx = filepath.Join(dir, req.BuildPath)
	}

	hasDockerfile := fileExists(filepath.Join(buildCtx, "Dockerfile"))
	var builder string
	if hasDockerfile {
		builder = "dockerfile"
		if err := writeLog(logw, "==> Dockerfile detected; building with BuildKit\n"); err != nil {
			return nil, err
		}
		env := append(os.Environ(), "DOCKER_BUILDKIT=1")
		if err := runCmdEnv(ctx, buildCtx, env, logw, "docker", "build", "-t", req.Image, "."); err != nil {
			return nil, fmt.Errorf("docker build: %w", err)
		}
	} else {
		builder = "nixpacks"
		if err := writeLog(logw, "==> No Dockerfile; using Nixpacks zero-config build\n"); err != nil {
			return nil, err
		}
		nargs := []string{"build", buildCtx, "--name", req.Image}
		if req.StartCmd != "" {
			nargs = append(nargs, "--start-cmd", req.StartCmd)
		}
		if err := runCmd(ctx, "", logw, "nixpacks", nargs...); err != nil {
			return nil, fmt.Errorf("nixpacks build: %w", err)
		}
	}

	digest, err := imageDigest(ctx, req.Image)
	if err != nil {
		if logErr := writeLog(logw, "==> Image digest unavailable: %v\n", err); logErr != nil {
			return nil, logErr
		}
	}
	if err := writeLog(logw, "==> Built image %s via %s\n", req.Image, builder); err != nil {
		return nil, err
	}
	return &Result{Image: req.Image, ImageDigest: digest, GitCommit: commit, Builder: builder}, nil
}

func imageDigest(ctx context.Context, image string) (string, error) {
	out, err := exec.CommandContext(ctx, "docker", "image", "inspect", "--format", "{{.Id}}", image).Output()
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

func writeLog(logw io.Writer, format string, args ...any) error {
	_, err := fmt.Fprintf(logw, format, args...)
	return err
}

func gitCommit(ctx context.Context, dir string, env []string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", "-C", dir, "rev-parse", "--short", "HEAD")
	cmd.Env = env
	out, err := cmd.Output()
	return strings.TrimSpace(string(out)), err
}

func gitConfigEnv() ([]string, func() error, error) {
	f, err := os.CreateTemp("", "flotilla-gitconfig-*")
	if err != nil {
		return nil, func() error { return nil }, err
	}
	name := f.Name()
	if _, err := f.WriteString("[safe]\n\tdirectory = *\n"); err != nil {
		closeErr := f.Close()
		rmErr := os.Remove(name)
		if closeErr != nil {
			return nil, func() error { return nil }, fmt.Errorf("%w (close: %v)", err, closeErr)
		}
		if rmErr != nil {
			return nil, func() error { return nil }, fmt.Errorf("%w (remove: %v)", err, rmErr)
		}
		return nil, func() error { return nil }, err
	}
	if err := f.Close(); err != nil {
		if rmErr := os.Remove(name); rmErr != nil {
			return nil, func() error { return nil }, fmt.Errorf("%w (remove: %v)", err, rmErr)
		}
		return nil, func() error { return nil }, err
	}
	env := append(os.Environ(), "GIT_CONFIG_GLOBAL="+name)
	return env, func() error { return os.Remove(name) }, nil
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
