// Package gitprovider implements the LXP git@v1 Provider contract.
package gitprovider

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/loop-exchange-protocol/go-sdk/pkg/protocol"
	providerapi "github.com/loop-exchange-protocol/go-sdk/pkg/provider"
)

// Provider implements the LXP git@v1 Provider contract using the Git CLI.
type Provider struct {
	Root string
}

var (
	_ providerapi.Provider = Provider{}
	_ providerapi.Adopter  = Provider{}
	_ providerapi.Tracker  = Provider{}
)

// New creates a Git Provider whose immutable repository pool is stored below root.
func New(root string) Provider {
	return Provider{Root: root}
}

func (p Provider) Name() string {
	return "git"
}

func (p Provider) Contract() string { return "v1" }

func (p Provider) Match(_ context.Context, path string) (int, error) {
	root, err := os.Stat(path)
	if err != nil {
		return 0, err
	}
	if !root.IsDir() {
		return 0, nil
	}
	info, err := os.Stat(filepath.Join(path, ".git"))
	if err == nil && (info.IsDir() || info.Mode().IsRegular()) {
		return 100, nil
	}
	if os.IsNotExist(err) {
		return 0, nil
	}
	return 0, err
}

func (p Provider) Plan(_ context.Context, ref protocol.ResolvedRef) (providerapi.Plan, error) {
	actions := []string{"restore immutable Git state", "materialize a Git worktree"}
	switch ref.Distribution {
	case "reference":
		if !fullObjectID(ref.Revision) {
			return providerapi.Plan{}, fmt.Errorf("git@v1 reference requires a full object ID")
		}
		if err := validatePortableGitLocator(ref.Source); err != nil {
			return providerapi.Plan{}, fmt.Errorf("git@v1 reference locator: %w", err)
		}
		actions = []string{"fetch the locked Git revision from its reference locator", "validate Git tree policy before checkout", "materialize a detached Git worktree"}
	case "embedded":
		if !fullObjectID(ref.Revision) {
			return providerapi.Plan{}, fmt.Errorf("git@v1 embedded content requires a full object ID")
		}
		actions = []string{"verify and restore the embedded Git bundle", "validate Git tree policy before checkout", "materialize a detached Git worktree"}
	case "mirrored":
		if !fullObjectID(ref.Revision) {
			return providerapi.Plan{}, fmt.Errorf("git@v1 mirrored content requires a full object ID")
		}
		if err := validatePortableGitLocator(ref.Source); err != nil {
			return providerapi.Plan{}, fmt.Errorf("git@v1 mirrored locator: %w", err)
		}
		actions = []string{"try the locked Git reference", "fall back to the verified embedded Git bundle if the reference is unavailable", "validate Git tree policy before checkout", "materialize a detached Git worktree"}
	default:
		return providerapi.Plan{}, fmt.Errorf("git@v1 does not support distribution %q", ref.Distribution)
	}
	if lfsPointerMode(ref.Config) {
		actions = append(actions, "materialize tracked Git LFS pointer blobs without executing LFS filters")
	}
	return providerapi.Plan{Actions: actions, Requirements: ref.Requires}, nil
}

func (p Provider) Adopt(ctx context.Context, id, path, materialized string) (protocol.ResolvedRef, error) {
	revision, err := gitOutput(ctx, materialized, "rev-parse", "HEAD")
	if err != nil {
		return protocol.ResolvedRef{}, err
	}
	source := ""
	if remote, remoteErr := gitOutput(ctx, materialized, "remote", "get-url", "origin"); remoteErr == nil {
		remote = strings.TrimSpace(remote)
		if validatePortableGitLocator(remote) == nil {
			source = remote
		}
	}
	var config map[string]any
	usesLFS, err := repositoryUsesLFS(ctx, materialized)
	if err != nil {
		return protocol.ResolvedRef{}, err
	}
	if usesLFS {
		config = map[string]any{"lfs_mode": "pointer"}
	}
	return protocol.ResolvedRef{ID: id, Path: path, Provider: p.Name(), Contract: p.Contract(), Config: config, Source: source, Revision: strings.TrimSpace(revision), PoolPath: materialized, Materialized: materialized}, nil
}

func (p Provider) Add(ctx context.Context, ref protocol.ResolvedRef, paths []string) error {
	if len(paths) == 0 {
		return fmt.Errorf("git add requires at least one path")
	}
	args := append([]string{"add", "--"}, paths...)
	return runGit(ctx, ref.Materialized, args...)
}

func (p Provider) Status(ctx context.Context, ref protocol.ResolvedRef) ([]providerapi.Change, error) {
	out, err := gitOutput(ctx, ref.Materialized, "status", "--porcelain=v1", "-z", "--untracked-files=all")
	if err != nil {
		return nil, err
	}
	entries := strings.Split(out, "\x00")
	var changes []providerapi.Change
	for i := 0; i < len(entries); i++ {
		entry := entries[i]
		if entry == "" {
			continue
		}
		if len(entry) < 4 || entry[2] != ' ' {
			return nil, fmt.Errorf("Git returned malformed porcelain status")
		}
		code := entry[:2]
		changes = append(changes, providerapi.Change{Code: code, Path: entry[3:]})
		if code[0] == 'R' || code[0] == 'C' || code[1] == 'R' || code[1] == 'C' {
			i++
			if i >= len(entries) || entries[i] == "" {
				return nil, fmt.Errorf("Git returned malformed rename status")
			}
		}
	}
	return changes, nil
}

func (p Provider) Distributions() []string { return []string{"reference", "embedded", "mirrored"} }

func (p Provider) Activate(context.Context, protocol.ResolvedRef) error { return nil }

func Resolve(ctx context.Context, root string, ref protocol.RefSpec) (protocol.ResolvedRef, error) {
	return Provider{Root: root}.Resolve(ctx, ref)
}

func (p Provider) Resolve(ctx context.Context, ref protocol.RefSpec) (protocol.ResolvedRef, error) {
	if ref.Selector.URL == "" {
		return protocol.ResolvedRef{}, fmt.Errorf("git ref %q missing selector.url", ref.ID)
	}
	if err := rejectEmbeddedGitCredentials(ref.Selector.URL); err != nil {
		return protocol.ResolvedRef{}, fmt.Errorf("git ref %q: %w", ref.ID, err)
	}
	if ref.Selector.Subdir != "" {
		return protocol.ResolvedRef{}, fmt.Errorf("git subdir selectors are not supported by the MVP; use a full repository ref")
	}
	id := ref.ID
	if id == "" {
		id = shortHash(ref.Selector.URL)
	}

	poolPath := filepath.Join(p.Root, "refs", "git", shortHash(ref.Selector.URL+"@"+ref.Selector.Ref), "repo")
	if _, err := os.Stat(filepath.Join(poolPath, ".git")); errors.Is(err, os.ErrNotExist) {
		if err := os.MkdirAll(filepath.Dir(poolPath), 0o755); err != nil {
			return protocol.ResolvedRef{}, err
		}
		args := []string{"clone"}
		if ref.Selector.Depth > 0 {
			args = append(args, "--depth", fmt.Sprint(ref.Selector.Depth))
		}
		if ref.Selector.Ref != "" && !looksLikeCommit(ref.Selector.Ref) {
			args = append(args, "--branch", ref.Selector.Ref)
		}
		args = append(args, ref.Selector.URL, poolPath)
		if err := runGit(ctx, "", args...); err != nil {
			return protocol.ResolvedRef{}, err
		}
	} else if err != nil {
		return protocol.ResolvedRef{}, err
	} else {
		if err := runGit(ctx, poolPath, "fetch", "--all", "--tags", "--prune"); err != nil {
			return protocol.ResolvedRef{}, err
		}
	}

	selector := ref.Selector.Ref
	if selector == "" {
		selector = "HEAD"
	}
	if ref.Selector.Ref != "" && !looksLikeCommit(ref.Selector.Ref) {
		if _, err := gitOutput(ctx, poolPath, "rev-parse", "--verify", "refs/remotes/origin/"+ref.Selector.Ref+"^{commit}"); err == nil {
			selector = "refs/remotes/origin/" + ref.Selector.Ref
		}
	}
	revision, err := gitOutput(ctx, poolPath, "rev-parse", "--verify", selector+"^{commit}")
	if err != nil {
		return protocol.ResolvedRef{}, err
	}

	return protocol.ResolvedRef{
		ID:          id,
		Description: ref.Description,
		Path:        ref.Path,
		Provider:    "git",
		Contract:    p.Contract(),
		Config:      ref.Config,
		Source:      ref.Selector.URL,
		Revision:    strings.TrimSpace(revision),
		PoolPath:    poolPath,
		Metadata:    ref.Metadata,
		Requires:    ref.Requires,
	}, nil
}

func (p Provider) Materialize(ctx context.Context, ref protocol.ResolvedRef, target providerapi.MaterializeTarget) (protocol.ResolvedRef, error) {
	_ = runGit(ctx, p.repoRoot(ref), "worktree", "remove", "--force", target.Path)
	_ = os.RemoveAll(target.Path)
	if err := os.MkdirAll(filepath.Dir(target.Path), 0o755); err != nil {
		return protocol.ResolvedRef{}, err
	}
	if err := runGit(ctx, p.repoRoot(ref), "worktree", "prune"); err != nil {
		return protocol.ResolvedRef{}, err
	}
	revision := ref.Revision
	if revision == "" {
		revision = "HEAD"
	}
	if err := runGit(ctx, p.repoRoot(ref), "worktree", "add", "--detach", target.Path, revision); err != nil {
		return protocol.ResolvedRef{}, err
	}
	ref.Materialized = target.Path
	return ref, nil
}

func (p Provider) repoRoot(ref protocol.ResolvedRef) string {
	if _, err := os.Stat(filepath.Join(ref.PoolPath, ".git")); err == nil {
		return ref.PoolPath
	}
	return filepath.Clean(filepath.Join(ref.PoolPath, ".."))
}

func runGit(ctx context.Context, dir string, args ...string) error {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("git %s: %w\n%s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}

func gitOutput(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("git %s: %w\n%s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return string(out), nil
}

func shortHash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])[:16]
}

func looksLikeCommit(s string) bool {
	if len(s) < 7 || len(s) > 64 {
		return false
	}
	for _, r := range s {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') && (r < 'A' || r > 'F') {
			return false
		}
	}
	return true
}

func fullObjectID(s string) bool {
	return (len(s) == 40 || len(s) == 64) && looksLikeCommit(s)
}
