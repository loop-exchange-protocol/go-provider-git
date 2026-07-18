package main

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
	"testing"
	"time"
)

func TestFourComponentReferenceAndMirroredJourney(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	paths := []string{
		"projects/spring-ai-examples",
		"upstream/spring-ai",
		"upstream/mcp-java-sdk",
		"skills/spring-testing-skills",
	}
	remoteBase, stop := serveFixtureRepositories(t, paths)
	workspace := filepath.Join(tmp, "publisher")
	for _, path := range paths {
		target := filepath.Join(workspace, filepath.FromSlash(path))
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			t.Fatal(err)
		}
		mustGit(t, "", "clone", remoteBase+"/"+filepath.Base(path)+".git", target)
	}
	referenceArtifact := filepath.Join(tmp, "reference.lxpz")
	mirroredArtifact := filepath.Join(tmp, "mirrored.lxpz")
	args := []string{"capture", "--workspace", workspace, "--reference-out", referenceArtifact, "--mirrored-out", mirroredArtifact}
	for _, path := range paths {
		args = append(args, "--component", path)
	}
	var output bytes.Buffer
	if err := run(ctx, args, &output, &output); err != nil {
		t.Fatalf("capture: %v\n%s", err, output.String())
	}
	referenceOnline := filepath.Join(tmp, "reference-online")
	if err := run(ctx, []string{"import", "--artifact", referenceArtifact, "--workdir", referenceOnline}, &output, &output); err != nil {
		t.Fatalf("online reference import: %v\n%s", err, output.String())
	}
	stop()
	referenceOffline := filepath.Join(tmp, "reference-offline")
	if err := run(ctx, []string{"import", "--artifact", referenceArtifact, "--workdir", referenceOffline}, &output, &output); err == nil {
		t.Fatal("offline reference import unexpectedly succeeded")
	}
	if _, err := os.Stat(referenceOffline); !os.IsNotExist(err) {
		t.Fatalf("offline reference target was not cleaned: %v", err)
	}
	mirroredOffline := filepath.Join(tmp, "mirrored-offline")
	if err := run(ctx, []string{"import", "--artifact", mirroredArtifact, "--workdir", mirroredOffline}, &output, &output); err != nil {
		t.Fatalf("offline mirrored import: %v\n%s", err, output.String())
	}
	for _, path := range paths {
		content, err := os.ReadFile(filepath.Join(mirroredOffline, filepath.FromSlash(path), "COMPONENT"))
		if err != nil || string(content) != path+"\n" {
			t.Fatalf("restored %s = %q, %v", path, content, err)
		}
	}
}

func serveFixtureRepositories(t *testing.T, paths []string) (string, func()) {
	t.Helper()
	root := t.TempDir()
	for _, path := range paths {
		source := filepath.Join(t.TempDir(), filepath.Base(path))
		mustGit(t, "", "init", "-b", "main", source)
		if err := os.WriteFile(filepath.Join(source, "COMPONENT"), []byte(path+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		mustGit(t, source, "add", "COMPONENT")
		mustGit(t, source, "-c", "user.name=LXP Test", "-c", "user.email=lxp@example.test", "commit", "-m", "fixture")
		mustGit(t, "", "clone", "--bare", source, filepath.Join(root, filepath.Base(path)+".git"))
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("git", "daemon", "--reuseaddr", "--export-all", "--base-path="+root, "--listen=127.0.0.1", fmt.Sprintf("--port=%d", port), root)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	base := fmt.Sprintf("git://127.0.0.1:%d", port)
	ready := false
	for i := 0; i < 100; i++ {
		if err := exec.Command("git", "ls-remote", base+"/"+filepath.Base(paths[0])+".git").Run(); err == nil {
			ready = true
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !ready {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		_ = cmd.Wait()
		t.Fatal("git daemon did not become ready")
	}
	var once sync.Once
	stop := func() {
		once.Do(func() {
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			_ = cmd.Wait()
		})
	}
	t.Cleanup(stop)
	return base, stop
}

func mustGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}
