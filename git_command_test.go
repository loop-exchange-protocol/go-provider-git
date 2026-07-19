package gitprovider

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestNonInteractiveGitEnvironmentOverridesPromptSettings(t *testing.T) {
	env := nonInteractiveGitEnvironment([]string{
		"PATH=/bin",
		"GIT_TERMINAL_PROMPT=1",
		"GCM_INTERACTIVE=Always",
		"GIT_ASKPASS=prompt-helper",
	})
	values := map[string]string{}
	for _, item := range env {
		key, value, ok := strings.Cut(item, "=")
		if ok {
			values[key] = value
		}
	}
	for key, want := range map[string]string{
		"GIT_TERMINAL_PROMPT": "0",
		"GCM_INTERACTIVE":     "Never",
		"GIT_ASKPASS":         "",
		"SSH_ASKPASS":         "",
		"SSH_ASKPASS_REQUIRE": "never",
	} {
		if got := values[key]; got != want {
			t.Fatalf("%s = %q, want %q", key, got, want)
		}
	}
}

func TestGitCommandHonorsContextDeadline(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("test uses a POSIX shell fixture")
	}
	bin := t.TempDir()
	git := filepath.Join(bin, "git")
	if err := os.WriteFile(git, []byte("#!/bin/sh\nsleep 10\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	started := time.Now()
	_, err := gitOutput(ctx, "", "version")
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("git deadline error = %v", err)
	}
	if elapsed := time.Since(started); elapsed > 3*time.Second {
		t.Fatalf("Git cancellation took %s", elapsed)
	}
}
