package runners

import (
	"context"
	"crypto/rand"
	"fmt"
	"github.com/Sparta-AI-Dev/open-factory-runtime/plugin"
	"os"
	"os/exec"
	"strings"
	"time"
)

type Local struct{}
type Docker struct {
	Image   string
	Offline bool
}

func execute(ctx context.Context, c plugin.Command, env []string) (string, error) {
	cmd := exec.CommandContext(ctx, c.Program, c.Args...)
	cmd.Dir = c.Dir
	cmd.Stdin = strings.NewReader(c.Input)
	cmd.Env = env
	cmd.WaitDelay = 3 * time.Second
	for k, v := range c.Env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	b, e := cmd.Output()
	if e != nil {
		return "", fmt.Errorf("%s: %w", c.Program, e)
	}
	return strings.TrimSpace(string(b)), nil
}
func (Local) Execute(ctx context.Context, c plugin.Command) (string, error) {
	return execute(ctx, c, []string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME"), "LANG=C.UTF-8"})
}
func (d Docker) Execute(ctx context.Context, c plugin.Command) (string, error) {
	if d.Image == "" || strings.HasPrefix(d.Image, "-") {
		return "", fmt.Errorf("invalid runner image")
	}
	name := "ofr-" + rand.Text()
	args := []string{"run", "--memory=2g", "--cpus=2", "--pids-limit=256", "--rm", "--name", name, "--cap-drop=ALL", "--security-opt=no-new-privileges", "--user", fmt.Sprintf("%d:%d", os.Getuid(), os.Getgid()), "-e", "HOME=/tmp", "-i", "-v", c.Dir + ":/work", "-w", "/work"}
	if d.Offline {
		args = append(args, "--network=none")
	}
	for k := range c.Env {
		args = append(args, "-e", k)
	}
	args = append(args, "--entrypoint", c.Program, d.Image)
	args = append(args, c.Args...)
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	out, e := execute(ctx, plugin.Command{Program: "docker", Args: args, Input: c.Input, Env: c.Env}, os.Environ())
	if e != nil {
		cleanup, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = exec.CommandContext(cleanup, "docker", "rm", "-f", name).Run()
	}
	return out, e
}
