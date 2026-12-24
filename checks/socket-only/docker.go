package main

import (
	"bytes"
	"context"
	"errors"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/stevenpelley/msb-jig/sandbox"
)

// dockerBackend is the control: a container with no network and the
// socket's folder mounted. It implements what this check uses.
type dockerBackend struct{}

func docker(ctx context.Context, stdin []byte, args ...string) (string, int, error) {
	cmd := exec.CommandContext(ctx, "docker", args...)
	cmd.Stdin = bytes.NewReader(stdin)
	out, err := cmd.CombinedOutput()
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return string(out), ee.ExitCode(), nil
	}
	return string(out), 0, err
}

// must is docker, with a failing command an error.
func must(ctx context.Context, stdin []byte, args ...string) (string, error) {
	out, code, err := docker(ctx, stdin, args...)
	if err == nil && code != 0 {
		err = errors.New("docker " + args[0] + ": " + strings.TrimSpace(out))
	}
	return out, err
}

func (dockerBackend) Exists(ctx context.Context, name string) (bool, error) {
	out, err := must(ctx, nil, "ps", "-aq", "--filter", "name=^"+name+"$")
	return strings.TrimSpace(out) != "", err
}

func (dockerBackend) Remove(ctx context.Context, name string) error {
	_, _, err := docker(ctx, nil, "rm", "-f", name)
	return err
}

func (d dockerBackend) Open(ctx context.Context, s sandbox.Spec) (sandbox.Guest, bool, error) {
	ok, err := d.Exists(ctx, s.Name)
	if err != nil {
		return nil, false, err
	}
	if ok {
		_, err = must(ctx, nil, "start", s.Name)
	} else {
		_, err = must(ctx, nil, "run", "-d", "--init", "--name", s.Name, "--network", "none", "--cap-add", "NET_ADMIN", "--cap-add", "SYS_ADMIN",
			"-v", filepath.Dir(s.VsockSocket)+":/broker", s.Image, "sleep", "infinity")
	}
	return dockerGuest(s.Name), !ok, err
}

type dockerGuest string

func (g dockerGuest) Exists(ctx context.Context, p string) (bool, error) {
	_, code, err := docker(ctx, nil, "exec", string(g), "test", "-e", p)
	return code == 0, err
}

func (g dockerGuest) ReadFile(ctx context.Context, p string) (string, error) {
	return must(ctx, nil, "exec", string(g), "cat", p)
}

func (g dockerGuest) WriteFile(ctx context.Context, p string, data []byte) error {
	_, err := must(ctx, data, "exec", "-i", string(g), "sh", "-c", `cat >"$0"`, p)
	return err
}

func (g dockerGuest) RemoveAll(ctx context.Context, p string) error {
	_, err := must(ctx, nil, "exec", string(g), "rm", "-rf", p)
	return err
}

func (g dockerGuest) Run(ctx context.Context, script string) (string, int, error) {
	return docker(ctx, nil, "exec", string(g), "sh", "-c", script)
}

func (g dockerGuest) Job(ctx context.Context, script string) (int, error) {
	_, code, err := g.Run(ctx, script)
	return code, err
}

func (g dockerGuest) Stop(ctx context.Context, timeout time.Duration) error {
	_, err := must(ctx, nil, "stop", "-t", strconv.Itoa(int(timeout.Seconds())), string(g))
	return err
}

func (g dockerGuest) Kill(ctx context.Context) error {
	_, err := must(ctx, nil, "kill", string(g))
	return err
}

func (g dockerGuest) Wait(ctx context.Context) (string, error) {
	return must(ctx, nil, "wait", string(g))
}

func (dockerGuest) Close() error { return nil }
