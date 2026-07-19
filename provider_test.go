package gitprovider

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/loop-exchange-protocol/lxp/pkg/bundle"
	"github.com/loop-exchange-protocol/lxp/pkg/protocol"
	providerapi "github.com/loop-exchange-protocol/lxp/pkg/provider"
	"github.com/loop-exchange-protocol/lxp/pkg/spec"
)

func TestGitProviderExportsAndRestoresReferenceAndMirrored(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	repo := filepath.Join(tmp, "repo")
	mustGit(t, "", "init", "-b", "main", repo)
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("fixture\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	commitAll(t, repo, "fixture")
	remote, stop := serveGitRepository(t, repo)
	mustGit(t, repo, "remote", "add", "origin", remote)
	p := New(filepath.Join(tmp, "pool"))
	ref, err := p.Adopt(ctx, "source", "source", repo)
	if err != nil {
		t.Fatal(err)
	}
	if ref.Source != remote {
		t.Fatalf("adopted source = %q, want %q", ref.Source, remote)
	}
	store := bundle.Store{Root: filepath.Join(tmp, "artifact")}
	reference, err := p.ExportComponent(ctx, ref, "reference", store)
	if err != nil {
		t.Fatal(err)
	}
	if reference.Reference == nil || reference.Embedded != nil || reference.Reference.Locator != remote {
		t.Fatalf("unexpected reference component: %#v", reference)
	}
	mirrored, err := p.ExportComponent(ctx, ref, "mirrored", store)
	if err != nil {
		t.Fatal(err)
	}
	if mirrored.Reference == nil || mirrored.Embedded == nil || mirrored.Reference.Revision != mirrored.Embedded.Revision {
		t.Fatalf("unexpected mirrored component: %#v", mirrored)
	}
	if len(mirrored.Embedded.Payloads) != 1 || mirrored.Embedded.Payloads["base"].MediaType != "application/vnd.git.bundle" {
		t.Fatalf("unexpected mirrored payloads: %#v", mirrored.Embedded.Payloads)
	}

	referenceTarget := filepath.Join(tmp, "reference-restored")
	if _, err := p.Apply(ctx, reference, store, providerapi.ApplyTarget{Path: referenceTarget, Workdir: tmp}); err != nil {
		t.Fatal(err)
	}
	if got := gitText(t, referenceTarget, "remote", "get-url", "origin"); strings.TrimSpace(got) != remote {
		t.Fatalf("reference origin = %q", got)
	}
	if _, err := p.Apply(ctx, reference, store, providerapi.ApplyTarget{Path: referenceTarget, Workdir: tmp}); err != nil {
		t.Fatalf("idempotent reference Apply: %v", err)
	}

	stop()
	failedTarget := filepath.Join(tmp, "reference-unavailable")
	if _, err := p.Apply(ctx, reference, store, providerapi.ApplyTarget{Path: failedTarget, Workdir: tmp}); err == nil {
		t.Fatal("unavailable reference unexpectedly restored")
	}
	if _, err := os.Stat(failedTarget); !os.IsNotExist(err) {
		t.Fatalf("failed reference target was not cleaned: %v", err)
	}
	mirroredTarget := filepath.Join(tmp, "mirrored-restored")
	restored, err := p.Apply(ctx, mirrored, store, providerapi.ApplyTarget{Path: mirroredTarget, Workdir: tmp})
	if err != nil {
		t.Fatal(err)
	}
	if restored.Source != remote || restored.Distribution != "mirrored" {
		t.Fatalf("unexpected mirrored restored ref: %#v", restored)
	}
	content, err := os.ReadFile(filepath.Join(mirroredTarget, "README.md"))
	if err != nil || string(content) != "fixture\n" {
		t.Fatalf("mirrored fallback content = %q, %v", content, err)
	}
	if got := gitText(t, mirroredTarget, "remote", "get-url", "origin"); strings.TrimSpace(got) != remote {
		t.Fatalf("mirrored fallback origin = %q", got)
	}
}

func TestStatusParsesRenameAsOneChange(t *testing.T) {
	repo := filepath.Join(t.TempDir(), "repo")
	mustGit(t, "", "init", "-b", "main", repo)
	if err := os.WriteFile(filepath.Join(repo, "old.txt"), []byte("content\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	commitAll(t, repo, "base")
	mustGit(t, repo, "mv", "old.txt", "new.txt")
	changes, err := New(t.TempDir()).Status(context.Background(), protocol.ResolvedRef{Materialized: repo})
	if err != nil {
		t.Fatal(err)
	}
	if len(changes) != 1 || changes[0].Path != "new.txt" || !strings.Contains(changes[0].Code, "R") {
		t.Fatalf("rename status = %#v", changes)
	}
}

func TestAdoptDoesNotPersistCredentialedRemote(t *testing.T) {
	repo := filepath.Join(t.TempDir(), "repo")
	mustGit(t, "", "init", "-b", "main", repo)
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("content\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	commitAll(t, repo, "base")
	mustGit(t, repo, "remote", "add", "origin", "https://user:secret@example.invalid/repo.git")
	ref, err := New(t.TempDir()).Adopt(context.Background(), "source", "source", repo)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(ref.Source, "secret") || ref.Source != "" {
		t.Fatalf("adopted source leaked remote credentials: %q", ref.Source)
	}
}

func TestReferenceAndMirroredRejectSelectedIndexState(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	repo := filepath.Join(tmp, "repo")
	mustGit(t, "", "init", "-b", "main", repo)
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("base\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	commitAll(t, repo, "base")
	remote, _ := serveGitRepository(t, repo)
	mustGit(t, repo, "remote", "add", "origin", remote)
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("selected\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mustGit(t, repo, "add", "README.md")
	ref, err := New(filepath.Join(tmp, "pool")).Adopt(ctx, "source", "source", repo)
	if err != nil {
		t.Fatal(err)
	}
	for _, distribution := range []string{"reference", "mirrored"} {
		if _, err := New(filepath.Join(tmp, "pool")).ExportComponent(ctx, ref, distribution, bundle.Store{Root: filepath.Join(tmp, distribution)}); err == nil {
			t.Fatalf("%s export unexpectedly accepted staged state", distribution)
		}
	}
}

func TestReferenceAndMirroredPreserveDeclaredLFSPointersWithoutRunningFilters(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	repo := filepath.Join(tmp, "repo")
	mustGit(t, "", "init", "-b", "main", repo)
	if err := os.WriteFile(filepath.Join(repo, ".gitattributes"), []byte("*.bin filter=lfs diff=lfs merge=lfs -text\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	pointer := "version https://git-lfs.github.com/spec/v1\noid sha256:" + strings.Repeat("a", 64) + "\nsize 1\n"
	if err := os.WriteFile(filepath.Join(repo, "model.bin"), []byte(pointer), 0o644); err != nil {
		t.Fatal(err)
	}
	commitAll(t, repo, "lfs pointer")
	remote, stop := serveGitRepository(t, repo)
	mustGit(t, repo, "remote", "add", "origin", remote)
	p := New(filepath.Join(tmp, "pool"))
	ref, err := p.Adopt(ctx, "source", "source", repo)
	if err != nil {
		t.Fatal(err)
	}
	if !lfsPointerMode(ref.Config) {
		t.Fatalf("LFS pointer mode was not declared: %#v", ref.Config)
	}
	if _, err := p.ExportComponent(ctx, ref, "embedded", bundle.Store{Root: filepath.Join(tmp, "embedded")}); err == nil {
		t.Fatal("Production embedded export unexpectedly accepted LFS")
	}
	store := bundle.Store{Root: filepath.Join(tmp, "artifact")}
	reference, err := p.ExportComponent(ctx, ref, "reference", store)
	if err != nil {
		t.Fatal(err)
	}
	mirrored, err := p.ExportComponent(ctx, ref, "mirrored", store)
	if err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(tmp, "filter-executed")
	t.Setenv("GIT_CONFIG_COUNT", "2")
	t.Setenv("GIT_CONFIG_KEY_0", "filter.lfs.smudge")
	t.Setenv("GIT_CONFIG_VALUE_0", "sh -c 'touch "+marker+"; cat'")
	t.Setenv("GIT_CONFIG_KEY_1", "filter.lfs.required")
	t.Setenv("GIT_CONFIG_VALUE_1", "true")
	if _, err := p.Apply(ctx, reference, store, providerapi.ApplyTarget{Path: filepath.Join(tmp, "reference-restored"), Workdir: tmp}); err != nil {
		t.Fatal(err)
	}
	stop()
	mirroredTarget := filepath.Join(tmp, "mirrored-restored")
	if _, err := p.Apply(ctx, mirrored, store, providerapi.ApplyTarget{Path: mirroredTarget, Workdir: tmp}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("LFS filter executed: %v", err)
	}
	content, err := os.ReadFile(filepath.Join(mirroredTarget, "model.bin"))
	if err != nil || string(content) != pointer {
		t.Fatalf("restored LFS pointer = %q, %v", content, err)
	}
}

func TestReferenceAndMirroredRejectNonPointerLFSBlob(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	repo := filepath.Join(tmp, "repo")
	mustGit(t, "", "init", "-b", "main", repo)
	if err := os.WriteFile(filepath.Join(repo, ".gitattributes"), []byte("*.bin filter=lfs diff=lfs merge=lfs -text\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "model.bin"), []byte("not an LFS pointer\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mustGit(t, repo, "config", "filter.lfs.process", "")
	mustGit(t, repo, "config", "filter.lfs.clean", "cat")
	mustGit(t, repo, "config", "filter.lfs.smudge", "cat")
	mustGit(t, repo, "config", "filter.lfs.required", "false")
	commitAll(t, repo, "invalid lfs blob")
	remote, _ := serveGitRepository(t, repo)
	mustGit(t, repo, "remote", "add", "origin", remote)
	p := New(filepath.Join(tmp, "pool"))
	ref, err := p.Adopt(ctx, "source", "source", repo)
	if err != nil {
		t.Fatal(err)
	}
	for _, distribution := range []string{"reference", "mirrored"} {
		if _, err := p.ExportComponent(ctx, ref, distribution, bundle.Store{Root: filepath.Join(tmp, distribution)}); err == nil {
			t.Fatalf("%s export unexpectedly accepted a non-pointer LFS blob", distribution)
		}
	}
}

func TestMirroredRestoreRejectsRevisionMismatch(t *testing.T) {
	component := spec.Component{
		ID: "source", Path: "source", Provider: GitContract, Distribution: "mirrored",
		Reference: &spec.Reference{Locator: "https://example.invalid/repo.git", Revision: strings.Repeat("a", 40)},
		Embedded: &spec.Embedded{Revision: strings.Repeat("b", 40), Payloads: map[string]spec.Payload{
			"base": {MediaType: "application/vnd.git.bundle"},
		}},
	}
	if _, err := New(t.TempDir()).Apply(context.Background(), component, bundle.Store{Root: t.TempDir()}, providerapi.ApplyTarget{Path: filepath.Join(t.TempDir(), "target")}); err == nil {
		t.Fatal("mismatched mirrored revisions unexpectedly restored")
	}
}

func TestEmbeddedRestoreSurvivesDeletedSource(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	repo := filepath.Join(tmp, "repo")
	mustGit(t, "", "init", "-b", "main", repo)
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("base\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	commitAll(t, repo, "base")
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("selected\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mustGit(t, repo, "add", "README.md")

	revision := strings.TrimSpace(gitText(t, repo, "rev-parse", "HEAD"))
	ref := protocol.ResolvedRef{ID: "source", Path: "source", Provider: GitContract, Source: repo, Revision: revision, PoolPath: repo, Materialized: repo}
	store := bundle.Store{Root: filepath.Join(tmp, "artifact")}
	p := New(filepath.Join(tmp, "pool"))
	component, err := p.ExportComponent(ctx, ref, "embedded", store)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(repo); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(tmp, "restored")
	if _, err := p.Apply(ctx, component, store, providerapi.ApplyTarget{Path: target, Workdir: tmp}); err != nil {
		t.Fatal(err)
	}
	content, err := os.ReadFile(filepath.Join(target, "README.md"))
	if err != nil {
		t.Fatal(err)
	}
	if string(content) != "selected\n" {
		t.Fatalf("restored content = %q", content)
	}
	if diff := gitText(t, target, "diff", "--cached", "--name-only"); strings.TrimSpace(diff) != "README.md" {
		t.Fatalf("restored index selection = %q", diff)
	}
	if diff := gitText(t, target, "diff", "--name-only"); diff != "" {
		t.Fatalf("restored worktree has unstaged changes: %q", diff)
	}
	if remotes := gitText(t, target, "remote"); remotes != "" {
		t.Fatalf("restored repository retained temporary remote: %q", remotes)
	}
}

func TestValidateEmbeddedPerformsFullRehearsal(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	repo := filepath.Join(tmp, "repo")
	mustGit(t, "", "init", "-b", "main", repo)
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("base\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	commitAll(t, repo, "base")
	store := bundle.Store{Root: filepath.Join(tmp, "artifact")}
	p := New(filepath.Join(tmp, "pool"))
	ref := protocol.ResolvedRef{ID: "source", Path: "source", Provider: GitContract, Source: repo, PoolPath: repo, Materialized: repo}
	component, err := p.ExportComponent(ctx, ref, "embedded", store)
	if err != nil {
		t.Fatal(err)
	}
	target := providerapi.ApplyTarget{Path: filepath.Join(tmp, "unused-target"), Workdir: tmp}
	if err := p.Validate(ctx, component, store, target); err != nil {
		t.Fatalf("valid embedded component: %v", err)
	}

	missingRevision := component
	missingRevision.Embedded = &spec.Embedded{Revision: strings.Repeat("f", 40), Payloads: component.Embedded.Payloads}
	if err := p.Validate(ctx, missingRevision, store, target); err == nil {
		t.Fatal("bundle missing declared revision unexpectedly validated")
	}

	malformedState := component
	payloads := make(map[string]spec.Payload, len(component.Embedded.Payloads)+1)
	for role, payload := range component.Embedded.Payloads {
		payloads[role] = payload
	}
	digest, size, err := store.PutBytes([]byte("not a tar archive"))
	if err != nil {
		t.Fatal(err)
	}
	payloads["state"] = spec.Payload{MediaType: "application/vnd.loop.git-worktree-state.v1+tar", Digest: digest, Size: size}
	malformedState.Embedded = &spec.Embedded{Revision: component.Embedded.Revision, Payloads: payloads}
	if err := p.Validate(ctx, malformedState, store, target); err == nil {
		t.Fatal("malformed staged state unexpectedly validated")
	}

	regularChild := target
	regularChild.Children = []protocol.ChildComponent{{ID: "readme", Path: "README.md", Provider: GitContract, Revision: component.Embedded.Revision}}
	if err := p.Validate(ctx, component, store, regularChild); err == nil {
		t.Fatal("regular Git path unexpectedly validated as child boundary")
	}
}

func TestEmbeddedNestedSubmoduleRestoresWithoutOriginalRepositories(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	childRepo := filepath.Join(tmp, "child")
	mustGit(t, "", "init", "-b", "main", childRepo)
	if err := os.WriteFile(filepath.Join(childRepo, "child.txt"), []byte("nested\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	commitAll(t, childRepo, "child")

	parentRepo := filepath.Join(tmp, "parent")
	mustGit(t, "", "init", "-b", "main", parentRepo)
	if err := os.WriteFile(filepath.Join(parentRepo, "README.md"), []byte("parent\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	commitAll(t, parentRepo, "parent")
	mustGit(t, parentRepo, "-c", "protocol.file.allow=always", "submodule", "add", childRepo, "deps/child")
	commitAll(t, parentRepo, "submodule")

	p := New(filepath.Join(tmp, "pool"))
	parentRef, err := p.Adopt(ctx, "parent", "source", parentRepo)
	if err != nil {
		t.Fatal(err)
	}
	childPath := filepath.Join(parentRepo, "deps", "child")
	childRef, err := p.Adopt(ctx, "child", "source/deps/child", childPath)
	if err != nil {
		t.Fatal(err)
	}
	store := bundle.Store{Root: filepath.Join(tmp, "artifact")}
	childComponent, err := p.ExportComponent(ctx, childRef, "embedded", store)
	if err != nil {
		t.Fatal(err)
	}
	parentRef.Children = []protocol.ChildComponent{{ID: childComponent.ID, Path: "deps/child", Provider: GitContract, Revision: childComponent.Embedded.Revision}}
	parentComponent, err := p.ExportComponent(ctx, parentRef, "embedded", store)
	if err != nil {
		t.Fatal(err)
	}

	if err := os.RemoveAll(parentRepo); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(childRepo); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(tmp, "restored")
	children := parentRef.Children
	if _, err := p.Apply(ctx, parentComponent, store, providerapi.ApplyTarget{Path: target, Workdir: tmp, Children: children}); err != nil {
		t.Fatal(err)
	}
	if active := strings.TrimSpace(gitText(t, target, "config", "--bool", "--get", "submodule.deps/child.active")); active != "true" {
		t.Fatalf("restored parent submodule active config = %q", active)
	}
	if _, err := p.Apply(ctx, childComponent, store, providerapi.ApplyTarget{Path: filepath.Join(target, "deps", "child"), Workdir: tmp}); err != nil {
		t.Fatal(err)
	}
	content, err := os.ReadFile(filepath.Join(target, "deps", "child", "child.txt"))
	if err != nil || string(content) != "nested\n" {
		t.Fatalf("restored nested content = %q, %v", content, err)
	}
	if _, err := p.Apply(ctx, parentComponent, store, providerapi.ApplyTarget{Path: target, Workdir: tmp, Children: children}); err != nil {
		t.Fatalf("retry parent Apply: %v", err)
	}
	content, err = os.ReadFile(filepath.Join(target, "deps", "child", "child.txt"))
	if err != nil || string(content) != "nested\n" {
		t.Fatalf("retry parent Apply did not preserve child = %q, %v", content, err)
	}
	if status := strings.TrimSpace(gitText(t, target, "status", "--porcelain")); status != "" {
		t.Fatalf("restored parent status = %q", status)
	}
	submoduleStatus := gitText(t, target, "submodule", "status", "--", "deps/child")
	if submoduleStatus == "" || submoduleStatus[0] != ' ' {
		t.Fatalf("restored parent submodule status = %q", submoduleStatus)
	}
}

func TestDiscoverChildrenInitializesSubmoduleAtLockedRevision(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	childUpstream := filepath.Join(tmp, "child-upstream")
	mustGit(t, "", "init", "-b", "main", childUpstream)
	if err := os.WriteFile(filepath.Join(childUpstream, "child.txt"), []byte("child\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	commitAll(t, childUpstream, "child")
	childRevision := strings.TrimSpace(gitText(t, childUpstream, "rev-parse", "HEAD"))
	childRemote, stopChild := serveGitRepository(t, childUpstream)
	defer stopChild()

	parentUpstream := filepath.Join(tmp, "parent-upstream")
	mustGit(t, "", "init", "-b", "main", parentUpstream)
	if err := os.WriteFile(filepath.Join(parentUpstream, "README.md"), []byte("parent\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	commitAll(t, parentUpstream, "parent")
	mustGit(t, parentUpstream, "submodule", "add", childRemote, "deps/child")
	commitAll(t, parentUpstream, "submodule")
	parentRemote, stopParent := serveGitRepository(t, parentUpstream)
	defer stopParent()

	clone := filepath.Join(tmp, "clone")
	mustGit(t, "", "clone", parentRemote, clone)
	gitDir := filepath.Join(clone, "deps", "child", ".git")
	if _, err := os.Stat(gitDir); !os.IsNotExist(err) {
		t.Fatalf("submodule unexpectedly initialized before discovery: %v", err)
	}
	children, err := New(filepath.Join(tmp, "pool")).DiscoverChildren(ctx, protocol.ResolvedRef{Materialized: clone})
	if err != nil {
		t.Fatal(err)
	}
	if len(children) != 1 || children[0] != "deps/child" {
		t.Fatalf("discovered children = %#v", children)
	}
	if revision := strings.TrimSpace(gitText(t, filepath.Join(clone, "deps", "child"), "rev-parse", "HEAD")); revision != childRevision {
		t.Fatalf("initialized revision = %s, want %s", revision, childRevision)
	}
	childWorktree := filepath.Join(clone, "deps", "child")
	if err := os.WriteFile(filepath.Join(childWorktree, "child.txt"), []byte("local child\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	commitAll(t, childWorktree, "local child")
	localRevision := strings.TrimSpace(gitText(t, childWorktree, "rev-parse", "HEAD"))
	mustGit(t, clone, "config", "--remove-section", "submodule.deps/child")
	if _, err := New(filepath.Join(tmp, "pool")).DiscoverChildren(ctx, protocol.ResolvedRef{Materialized: clone}); err != nil {
		t.Fatal(err)
	}
	if active := strings.TrimSpace(gitText(t, clone, "config", "--bool", "--get", "submodule.deps/child.active")); active != "true" {
		t.Fatalf("discovery did not repair parent submodule config: %q", active)
	}
	if revision := strings.TrimSpace(gitText(t, childWorktree, "rev-parse", "HEAD")); revision != localRevision {
		t.Fatalf("discovery advanced initialized child from %s to %s", localRevision, revision)
	}
}

func TestInspectChildRootRejectsUnsafeInitializationTarget(t *testing.T) {
	for _, tt := range []struct {
		name  string
		setup func(*testing.T, string)
	}{
		{name: "non-empty", setup: func(t *testing.T, target string) {
			if err := os.MkdirAll(target, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(target, "unowned.txt"), []byte("keep\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "symlink", setup: func(t *testing.T, target string) {
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(t.TempDir(), target); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			tt.setup(t, filepath.Join(root, "deps", "child"))
			if _, err := inspectChildRoot(root, "deps/child"); err == nil {
				t.Fatal("unsafe initialization target unexpectedly accepted")
			}
		})
	}
}

func TestSubmoduleRequiresRegisteredChildAtMatchingRevision(t *testing.T) {
	ctx := context.Background()
	repo := filepath.Join(t.TempDir(), "repo")
	mustGit(t, "", "init", "-b", "main", repo)
	if err := os.WriteFile(filepath.Join(repo, "base.txt"), []byte("base\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	commitAll(t, repo, "base")
	revision := strings.TrimSpace(gitText(t, repo, "rev-parse", "HEAD"))
	mustGit(t, repo, "update-index", "--add", "--cacheinfo", "160000,"+revision+",vendor/module")
	ref := protocol.ResolvedRef{ID: "source", Path: "source", Provider: GitContract, PoolPath: repo, Materialized: repo}
	p := New(t.TempDir())
	if _, err := p.DiscoverChildren(ctx, ref); err == nil || !strings.Contains(err.Error(), "initialize Git submodule") {
		t.Fatalf("unregistered submodule discovery error = %v", err)
	}
	if _, err := p.ExportComponent(ctx, ref, "embedded", bundle.Store{Root: t.TempDir()}); err == nil || !strings.Contains(err.Error(), "no nested child Component") {
		t.Fatalf("unregistered submodule error = %v", err)
	}
	ref.Children = []protocol.ChildComponent{{ID: "module", Path: "vendor/module", Provider: GitContract, Revision: strings.Repeat("b", 40)}}
	if _, err := p.ExportComponent(ctx, ref, "embedded", bundle.Store{Root: t.TempDir()}); err == nil || !strings.Contains(err.Error(), "exports") {
		t.Fatalf("mismatched child revision error = %v", err)
	}
}

func TestEmbeddedRestorePreservesSafeSymlink(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	repo := filepath.Join(tmp, "repo")
	mustGit(t, "", "init", "-b", "main", repo)
	if err := os.WriteFile(filepath.Join(repo, "target.txt"), []byte("target\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("target.txt", filepath.Join(repo, "link.txt")); err != nil {
		t.Fatal(err)
	}
	commitAll(t, repo, "safe symlink")
	ref := protocol.ResolvedRef{ID: "source", Path: "source", Provider: GitContract, Source: repo, PoolPath: repo, Materialized: repo}
	store := bundle.Store{Root: filepath.Join(tmp, "artifact")}
	p := New(filepath.Join(tmp, "pool"))
	component, err := p.ExportComponent(ctx, ref, "embedded", store)
	if err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(tmp, "restored")
	if _, err := p.Apply(ctx, component, store, providerapi.ApplyTarget{Path: target, Workdir: tmp}); err != nil {
		t.Fatal(err)
	}
	link, err := os.Readlink(filepath.Join(target, "link.txt"))
	if err != nil || link != "target.txt" {
		t.Fatalf("restored symlink = %q, %v", link, err)
	}
}

func TestEmbeddedRestoreSupportsSHA256Repository(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	repo := filepath.Join(tmp, "repo")
	cmd := exec.Command("git", "init", "--object-format=sha256", "-b", "main", repo)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Skipf("installed Git does not support SHA-256 repositories: %v: %s", err, out)
	}
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("sha256\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	commitAll(t, repo, "sha256")
	ref := protocol.ResolvedRef{ID: "source", Path: "source", Provider: GitContract, Source: repo, PoolPath: repo, Materialized: repo}
	store := bundle.Store{Root: filepath.Join(tmp, "artifact")}
	p := New(filepath.Join(tmp, "pool"))
	component, err := p.ExportComponent(ctx, ref, "embedded", store)
	if err != nil {
		t.Fatal(err)
	}
	if len(component.Embedded.Revision) != 64 {
		t.Fatalf("SHA-256 revision length = %d", len(component.Embedded.Revision))
	}
	if _, err := p.Apply(ctx, component, store, providerapi.ApplyTarget{Path: filepath.Join(tmp, "restored"), Workdir: tmp}); err != nil {
		t.Fatal(err)
	}
}

func TestRestoreRejectsCredentialedReferenceLocator(t *testing.T) {
	component := spec.Component{
		ID:           "source",
		Path:         "source",
		Provider:     GitContract,
		Distribution: "reference",
		Reference:    &spec.Reference{Locator: "https://user:secret@example.invalid/repo.git", Revision: strings.Repeat("a", 40)},
	}
	if _, err := New(t.TempDir()).Apply(context.Background(), component, bundle.Store{Root: t.TempDir()}, providerapi.ApplyTarget{Path: filepath.Join(t.TempDir(), "target")}); err == nil {
		t.Fatal("credentialed reference locator unexpectedly restored")
	}
}

func TestRestoreRejectsUnknownEmbeddedPayloadRole(t *testing.T) {
	component := spec.Component{
		ID:           "source",
		Path:         "source",
		Provider:     GitContract,
		Distribution: "embedded",
		Embedded: &spec.Embedded{
			Revision: strings.Repeat("a", 40),
			Payloads: map[string]spec.Payload{
				"base":  {MediaType: "application/vnd.git.bundle"},
				"extra": {MediaType: "application/octet-stream"},
			},
		},
	}
	if _, err := New(t.TempDir()).Apply(context.Background(), component, bundle.Store{Root: t.TempDir()}, providerapi.ApplyTarget{Path: filepath.Join(t.TempDir(), "target")}); err == nil {
		t.Fatal("unknown embedded payload role unexpectedly restored")
	}
}

func TestEmbeddedBundleContainsOnlyCurrentHead(t *testing.T) {
	ctx := context.Background()
	repo := filepath.Join(t.TempDir(), "repo")
	mustGit(t, "", "init", "-b", "main", repo)
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	commitAll(t, repo, "main")
	mustGit(t, repo, "branch", "private-history")
	ref := protocol.ResolvedRef{ID: "source", Path: "source", Provider: GitContract, Source: repo, PoolPath: repo, Materialized: repo}
	store := bundle.Store{Root: t.TempDir()}
	component, err := New(t.TempDir()).ExportComponent(ctx, ref, "embedded", store)
	if err != nil {
		t.Fatal(err)
	}
	base := component.Embedded.Payloads["base"]
	path, err := store.Path(base.Digest)
	if err != nil {
		t.Fatal(err)
	}
	heads := gitText(t, repo, "bundle", "list-heads", path)
	if strings.Contains(heads, "private-history") || !strings.Contains(heads, "HEAD") {
		t.Fatalf("unexpected bundle heads: %q", heads)
	}
}

func TestEmbeddedExportRejectsPatchLargerThanImportLimit(t *testing.T) {
	repo := filepath.Join(t.TempDir(), "repo")
	mustGit(t, "", "init", "-b", "main", repo)
	path := filepath.Join(repo, "selected.txt")
	if err := os.WriteFile(path, []byte("base\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	commitAll(t, repo, "base")
	if err := os.WriteFile(path, []byte(strings.Repeat("selected\n", 64)), 0o644); err != nil {
		t.Fatal(err)
	}
	mustGit(t, repo, "add", "selected.txt")
	out := filepath.Join(t.TempDir(), "state.tar")
	if _, err := writeGitStateWithLimit(context.Background(), repo, out, 64); err == nil || !strings.Contains(err.Error(), "exceeds") {
		t.Fatalf("oversized staged patch error = %v", err)
	}
	if _, err := os.Stat(out); !os.IsNotExist(err) {
		t.Fatalf("oversized state payload was left behind: %v", err)
	}
}

func TestEmbeddedRejectsNonPortableGitFeatures(t *testing.T) {
	tests := []struct {
		name  string
		setup func(*testing.T, string)
	}{
		{name: "filter", setup: func(t *testing.T, repo string) {
			if err := os.WriteFile(filepath.Join(repo, ".gitattributes"), []byte("*.txt filter=lfs\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			commitAll(t, repo, "attributes")
		}},
		{name: "staged-filter", setup: func(t *testing.T, repo string) {
			path := filepath.Join(repo, ".gitattributes")
			if err := os.WriteFile(path, []byte("*.txt filter=lfs\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			mustGit(t, repo, "add", ".gitattributes")
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "unregistered-submodule", setup: func(t *testing.T, repo string) {
			revision := strings.TrimSpace(gitText(t, repo, "rev-parse", "HEAD"))
			mustGit(t, repo, "update-index", "--add", "--cacheinfo", "160000,"+revision+",vendor/module")
		}},
		{name: "escaping-symlink", setup: func(t *testing.T, repo string) {
			if err := os.Symlink("../escape", filepath.Join(repo, "escape-link")); err != nil {
				t.Fatal(err)
			}
			mustGit(t, repo, "add", "escape-link")
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := filepath.Join(t.TempDir(), "repo")
			mustGit(t, "", "init", "-b", "main", repo)
			if err := os.WriteFile(filepath.Join(repo, "base.txt"), []byte("base\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			commitAll(t, repo, "base")
			tt.setup(t, repo)
			ref := protocol.ResolvedRef{ID: "source", Path: "source", Provider: GitContract, Source: repo, PoolPath: repo, Materialized: repo}
			if _, err := New(t.TempDir()).ExportComponent(context.Background(), ref, "embedded", bundle.Store{Root: t.TempDir()}); err == nil {
				t.Fatal("non-portable repository unexpectedly exported")
			}
		})
	}
}

func TestRestoreRejectsFilterBeforeCheckout(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	repo := filepath.Join(tmp, "repo")
	mustGit(t, "", "init", "-b", "main", repo)
	if err := os.WriteFile(filepath.Join(repo, ".gitattributes"), []byte("*.txt filter=unsafe\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "content.txt"), []byte("content\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	commitAll(t, repo, "filtered")
	revision := strings.TrimSpace(gitText(t, repo, "rev-parse", "HEAD"))
	bundlePath := filepath.Join(tmp, "repository.bundle")
	mustGit(t, repo, "bundle", "create", bundlePath, "HEAD")
	store := bundle.Store{Root: filepath.Join(tmp, "artifact")}
	digest, size, err := store.PutFile(bundlePath)
	if err != nil {
		t.Fatal(err)
	}
	component := spec.Component{
		ID: "source", Path: "source", Provider: GitContract, Distribution: "embedded",
		Embedded: &spec.Embedded{Revision: revision, Payloads: map[string]spec.Payload{"base": {MediaType: "application/vnd.git.bundle", Digest: digest, Size: size}}},
	}
	marker := filepath.Join(tmp, "filter-executed")
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "filter.unsafe.smudge")
	t.Setenv("GIT_CONFIG_VALUE_0", "sh -c 'touch "+marker+"; cat'")
	if _, err := New(filepath.Join(tmp, "pool")).Apply(ctx, component, store, providerapi.ApplyTarget{Path: filepath.Join(tmp, "restored"), Workdir: tmp}); err == nil {
		t.Fatal("filtered Artifact unexpectedly restored")
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("filter ran before rejection: %v", err)
	}
}

func commitAll(t *testing.T, dir, msg string) {
	t.Helper()
	mustGit(t, dir, "add", ".")
	mustGit(t, dir, "-c", "user.name=LXP Test", "-c", "user.email=lxp@example.test", "commit", "-m", msg)
}
func mustGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func gitText(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

func serveGitRepository(t *testing.T, source string) (string, func()) {
	t.Helper()
	root := t.TempDir()
	repository := filepath.Join(root, "repository.git")
	mustGit(t, "", "clone", "--bare", source, repository)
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
	remote := fmt.Sprintf("git://127.0.0.1:%d/repository.git", port)
	ready := false
	for i := 0; i < 100; i++ {
		probe := exec.Command("git", "ls-remote", remote)
		if probeErr := probe.Run(); probeErr == nil {
			ready = true
			break
		}
		if cmd.ProcessState != nil && cmd.ProcessState.Exited() {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !ready {
		_ = cmd.Process.Kill()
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
	return remote, stop
}
