package gitprovider

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/loop-exchange-protocol/go-sdk/pkg/bundle"
	"github.com/loop-exchange-protocol/go-sdk/pkg/protocol"
	providerapi "github.com/loop-exchange-protocol/go-sdk/pkg/provider"
	"github.com/loop-exchange-protocol/go-sdk/pkg/spec"
)

func TestResolveRefreshesMutableBranchToImmutableRevision(t *testing.T) {
	tmp := t.TempDir()
	source := filepath.Join(tmp, "source")
	mustGit(t, "", "init", "-b", "main", source)
	if err := os.WriteFile(filepath.Join(source, "file.txt"), []byte("one"), 0o644); err != nil {
		t.Fatal(err)
	}
	commitAll(t, source, "one")
	p := New(filepath.Join(tmp, "pool"))
	selector := protocol.RefSpec{ID: "code", Path: "repositories/code", Provider: "git", Selector: protocol.RefSelector{URL: source, Ref: "main"}}
	first, err := p.Resolve(context.Background(), selector)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source, "file.txt"), []byte("two"), 0o644); err != nil {
		t.Fatal(err)
	}
	commitAll(t, source, "two")
	second, err := p.Resolve(context.Background(), selector)
	if err != nil {
		t.Fatal(err)
	}
	if first.Revision == second.Revision {
		t.Fatalf("branch did not advance from %s", first.Revision)
	}
}

func TestGitProviderExportsEmbeddedOnly(t *testing.T) {
	ctx := context.Background()
	repo := filepath.Join(t.TempDir(), "repo")
	mustGit(t, "", "init", "-b", "main", repo)
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("fixture\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	commitAll(t, repo, "fixture")
	revision := strings.TrimSpace(gitText(t, repo, "rev-parse", "HEAD"))
	ref := protocol.ResolvedRef{ID: "source", Path: "source", Provider: "git", Source: "https://example.invalid/repo.git", Revision: revision, PoolPath: repo, Materialized: repo}
	stage := t.TempDir()
	component, err := New(t.TempDir()).ExportComponent(ctx, ref, "embedded", bundle.Store{Root: stage})
	if err != nil {
		t.Fatal(err)
	}
	if component.Distribution != "embedded" || component.Embedded == nil {
		t.Fatalf("unexpected component: %#v", component)
	}
	for _, mode := range []string{"reference", "mirrored"} {
		if _, err := New(t.TempDir()).ExportComponent(ctx, ref, mode, bundle.Store{Root: t.TempDir()}); err == nil {
			t.Fatalf("export %s unexpectedly succeeded", mode)
		}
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
	if strings.Contains(ref.Source, "secret") || ref.Source != "session" {
		t.Fatalf("adopted source leaked remote credentials: %q", ref.Source)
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
	ref := protocol.ResolvedRef{ID: "source", Path: "source", Provider: "git", Contract: "v1", Source: repo, Revision: revision, PoolPath: repo, Materialized: repo}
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
	if _, err := p.Restore(ctx, component, store, providerapi.MaterializeTarget{Path: target, Workdir: tmp}); err != nil {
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
	ref := protocol.ResolvedRef{ID: "source", Path: "source", Provider: "git", Contract: "v1", Source: repo, PoolPath: repo, Materialized: repo}
	store := bundle.Store{Root: filepath.Join(tmp, "artifact")}
	p := New(filepath.Join(tmp, "pool"))
	component, err := p.ExportComponent(ctx, ref, "embedded", store)
	if err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(tmp, "restored")
	if _, err := p.Restore(ctx, component, store, providerapi.MaterializeTarget{Path: target, Workdir: tmp}); err != nil {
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
	ref := protocol.ResolvedRef{ID: "source", Path: "source", Provider: "git", Contract: "v1", Source: repo, PoolPath: repo, Materialized: repo}
	store := bundle.Store{Root: filepath.Join(tmp, "artifact")}
	p := New(filepath.Join(tmp, "pool"))
	component, err := p.ExportComponent(ctx, ref, "embedded", store)
	if err != nil {
		t.Fatal(err)
	}
	if len(component.Embedded.Revision) != 64 {
		t.Fatalf("SHA-256 revision length = %d", len(component.Embedded.Revision))
	}
	if _, err := p.Restore(ctx, component, store, providerapi.MaterializeTarget{Path: filepath.Join(tmp, "restored"), Workdir: tmp}); err != nil {
		t.Fatal(err)
	}
}

func TestRestoreRejectsReferenceDistribution(t *testing.T) {
	component := spec.Component{
		ID:           "source",
		Path:         "source",
		Provider:     "git",
		Contract:     "v1",
		Distribution: "reference",
		Reference:    &spec.Reference{Locator: "https://example.invalid/repo.git", Revision: strings.Repeat("a", 40)},
	}
	if _, err := New(t.TempDir()).Restore(context.Background(), component, bundle.Store{Root: t.TempDir()}, providerapi.MaterializeTarget{Path: filepath.Join(t.TempDir(), "target")}); err == nil {
		t.Fatal("reference Artifact unexpectedly restored")
	}
}

func TestRestoreRejectsUnknownEmbeddedPayloadRole(t *testing.T) {
	component := spec.Component{
		ID:           "source",
		Path:         "source",
		Provider:     "git",
		Contract:     "v1",
		Distribution: "embedded",
		Embedded: &spec.Embedded{
			Revision: strings.Repeat("a", 40),
			Payloads: map[string]spec.Payload{
				"base":  {MediaType: "application/vnd.git.bundle"},
				"extra": {MediaType: "application/octet-stream"},
			},
		},
	}
	if _, err := New(t.TempDir()).Restore(context.Background(), component, bundle.Store{Root: t.TempDir()}, providerapi.MaterializeTarget{Path: filepath.Join(t.TempDir(), "target")}); err == nil {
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
	ref := protocol.ResolvedRef{ID: "source", Path: "source", Provider: "git", Contract: "v1", Source: repo, PoolPath: repo, Materialized: repo}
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
		{name: "submodule", setup: func(t *testing.T, repo string) {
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
			ref := protocol.ResolvedRef{ID: "source", Path: "source", Provider: "git", Contract: "v1", Source: repo, PoolPath: repo, Materialized: repo}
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
		ID: "source", Path: "source", Provider: "git", Contract: "v1", Distribution: "embedded",
		Embedded: &spec.Embedded{Revision: revision, Payloads: map[string]spec.Payload{"base": {MediaType: "application/vnd.git.bundle", Digest: digest, Size: size}}},
	}
	marker := filepath.Join(tmp, "filter-executed")
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "filter.unsafe.smudge")
	t.Setenv("GIT_CONFIG_VALUE_0", "sh -c 'touch "+marker+"; cat'")
	if _, err := New(filepath.Join(tmp, "pool")).Restore(ctx, component, store, providerapi.MaterializeTarget{Path: filepath.Join(tmp, "restored"), Workdir: tmp}); err == nil {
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
