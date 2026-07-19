package gitprovider

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"sync"
	"time"
)

const (
	defaultGitCommandTimeout = 5 * time.Minute
	gitCommandWaitDelay      = 2 * time.Second
	maxGitDiagnosticBytes    = 1 << 20
)

type boundedOutput struct {
	mu        sync.Mutex
	data      []byte
	limit     int
	truncated bool
}

func (w *boundedOutput) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	remaining := w.limit - len(w.data)
	if remaining > 0 {
		if remaining > len(p) {
			remaining = len(p)
		}
		w.data = append(w.data, p[:remaining]...)
	}
	if remaining < len(p) {
		w.truncated = true
	}
	return len(p), nil
}

func (w *boundedOutput) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	value := strings.TrimSpace(string(w.data))
	if w.truncated {
		value += "\n[Git output truncated]"
	}
	return value
}

func newGitCommand(ctx context.Context, dir string, args ...string) (*exec.Cmd, context.Context, context.CancelFunc) {
	if ctx == nil {
		ctx = context.Background()
	}
	commandCtx := ctx
	var cancel context.CancelFunc
	if _, bounded := ctx.Deadline(); bounded {
		commandCtx, cancel = context.WithCancel(ctx)
	} else {
		commandCtx, cancel = context.WithTimeout(ctx, defaultGitCommandTimeout)
	}
	cmd := exec.CommandContext(commandCtx, "git", args...)
	cmd.Dir = dir
	cmd.Env = nonInteractiveGitEnvironment(cmd.Environ())
	cmd.WaitDelay = gitCommandWaitDelay
	return cmd, commandCtx, cancel
}

func nonInteractiveGitEnvironment(env []string) []string {
	for key, value := range map[string]string{
		"GIT_TERMINAL_PROMPT": "0",
		"GCM_INTERACTIVE":     "Never",
		"GIT_ASKPASS":         "",
		"SSH_ASKPASS":         "",
		"SSH_ASKPASS_REQUIRE": "never",
	} {
		env = setEnvironment(env, key, value)
	}
	return env
}

func setEnvironment(env []string, key, value string) []string {
	for i, item := range env {
		name, _, ok := strings.Cut(item, "=")
		if ok && strings.EqualFold(name, key) {
			env[i] = key + "=" + value
			return env
		}
	}
	return append(env, key+"="+value)
}

func gitCommandError(ctx context.Context, args []string, err error, output string) error {
	if ctx.Err() != nil {
		return fmt.Errorf("git %s: %w", strings.Join(args, " "), ctx.Err())
	}
	if output == "" {
		return fmt.Errorf("git %s: %w", strings.Join(args, " "), err)
	}
	return fmt.Errorf("git %s: %w\n%s", strings.Join(args, " "), err, output)
}

func runGit(ctx context.Context, dir string, args ...string) error {
	cmd, commandCtx, cancel := newGitCommand(ctx, dir, args...)
	defer cancel()
	output := &boundedOutput{limit: maxGitDiagnosticBytes}
	cmd.Stdout, cmd.Stderr = output, output
	if err := cmd.Run(); err != nil {
		return gitCommandError(commandCtx, args, err, output.String())
	}
	return nil
}

func gitOutput(ctx context.Context, dir string, args ...string) (string, error) {
	return gitOutputInput(ctx, dir, nil, args...)
}

func gitOutputInput(ctx context.Context, dir string, input io.Reader, args ...string) (string, error) {
	cmd, commandCtx, cancel := newGitCommand(ctx, dir, args...)
	defer cancel()
	var stdout bytes.Buffer
	diagnostic := &boundedOutput{limit: maxGitDiagnosticBytes}
	cmd.Stdin = input
	cmd.Stdout = &stdout
	cmd.Stderr = diagnostic
	err := cmd.Run()
	if err != nil {
		return "", gitCommandError(commandCtx, args, err, diagnostic.String())
	}
	return stdout.String(), nil
}
