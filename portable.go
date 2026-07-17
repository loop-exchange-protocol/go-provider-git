package gitprovider

import (
	"archive/tar"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/loop-exchange-protocol/go-sdk/pkg/bundle"
	"github.com/loop-exchange-protocol/go-sdk/pkg/protocol"
	providerapi "github.com/loop-exchange-protocol/go-sdk/pkg/provider"
	"github.com/loop-exchange-protocol/go-sdk/pkg/spec"
)

type portableGit struct {
	Reference spec.Reference
	Base      spec.Payload
	State     *spec.Payload
}

func (p Provider) exportPortable(ctx context.Context, ref protocol.ResolvedRef, store bundle.Store) (portableGit, error) {
	repo := p.repoRoot(ref)
	if err := validatePortableRepository(ctx, ref.Materialized, "HEAD"); err != nil {
		return portableGit{}, err
	}
	revision, err := gitOutput(ctx, ref.Materialized, "rev-parse", "HEAD")
	if err != nil {
		return portableGit{}, err
	}
	revision = strings.TrimSpace(revision)

	tmp, err := os.MkdirTemp("", "lxp-git-export-")
	if err != nil {
		return portableGit{}, err
	}
	defer os.RemoveAll(tmp)
	basePath := filepath.Join(tmp, "repository.bundle")
	if err := runGit(ctx, repo, "bundle", "create", basePath, "HEAD"); err != nil {
		return portableGit{}, err
	}
	baseDigest, baseSize, err := store.PutFile(basePath)
	if err != nil {
		return portableGit{}, err
	}

	statePath := filepath.Join(tmp, "state.tar")
	hasState, err := writeGitState(ctx, ref.Materialized, statePath)
	if err != nil {
		return portableGit{}, err
	}
	var state *spec.Payload
	if hasState {
		digest, size, err := store.PutFile(statePath)
		if err != nil {
			return portableGit{}, err
		}
		state = &spec.Payload{MediaType: "application/vnd.loop.git-worktree-state.v1+tar", Digest: digest, Size: size}
	}
	return portableGit{Reference: spec.Reference{Locator: portableGitLocator(ref), Revision: revision}, Base: spec.Payload{MediaType: "application/vnd.git.bundle", Digest: baseDigest, Size: baseSize}, State: state}, nil
}

func (p Provider) ExportComponent(ctx context.Context, ref protocol.ResolvedRef, mode string, store bundle.Store) (spec.Component, error) {
	if mode != "embedded" {
		return spec.Component{}, fmt.Errorf("git@v1 production profile supports embedded distribution only")
	}
	legacy, err := p.exportPortable(ctx, ref, store)
	if err != nil {
		return spec.Component{}, err
	}
	result := spec.Component{ID: ref.ID, Description: ref.Description, Path: ref.Path, Provider: "git", Contract: "v1", Config: ref.Config, Distribution: "embedded", Requires: ref.Requires, Metadata: ref.Metadata}
	payloads := map[string]spec.Payload{"base": legacy.Base}
	if legacy.State != nil {
		payloads["state"] = *legacy.State
	}
	result.Embedded = &spec.Embedded{Revision: legacy.Reference.Revision, Payloads: payloads}
	return result, nil
}

func (p Provider) Restore(ctx context.Context, component spec.Component, store bundle.Store, target providerapi.MaterializeTarget) (protocol.ResolvedRef, error) {
	if component.Distribution != "embedded" || component.Embedded == nil || component.Reference != nil {
		return protocol.ResolvedRef{}, fmt.Errorf("git@v1 production profile restores embedded content only")
	}
	if !fullObjectID(component.Embedded.Revision) {
		return protocol.ResolvedRef{}, fmt.Errorf("Git component %q requires a full embedded object ID", component.ID)
	}
	base, ok := component.Embedded.Payloads["base"]
	if !ok || base.MediaType != "application/vnd.git.bundle" {
		return protocol.ResolvedRef{}, fmt.Errorf("Git component %q requires one application/vnd.git.bundle base payload", component.ID)
	}
	if len(component.Embedded.Payloads) > 2 {
		return protocol.ResolvedRef{}, fmt.Errorf("Git component %q contains unsupported payload roles", component.ID)
	}
	for role := range component.Embedded.Payloads {
		if role != "base" && role != "state" {
			return protocol.ResolvedRef{}, fmt.Errorf("Git component %q contains unsupported payload role %q", component.ID, role)
		}
	}
	portable := portableGit{Reference: spec.Reference{Revision: component.Embedded.Revision}, Base: base}
	if state, ok := component.Embedded.Payloads["state"]; ok {
		if state.MediaType != "application/vnd.loop.git-worktree-state.v1+tar" {
			return protocol.ResolvedRef{}, fmt.Errorf("Git component %q has an unsupported state payload", component.ID)
		}
		portable.State = &state
	}
	return p.importPortable(ctx, component, portable, store, target.Path)
}

func portableGitLocator(ref protocol.ResolvedRef) string {
	if filepath.IsAbs(ref.Source) || strings.HasPrefix(ref.Source, "file://") {
		return "lxp:ref/" + ref.ID
	}
	return ref.Source
}

func (p Provider) importPortable(ctx context.Context, component spec.Component, in portableGit, store bundle.Store, target string) (protocol.ResolvedRef, error) {
	basePath, err := store.Path(in.Base.Digest)
	if err != nil {
		return protocol.ResolvedRef{}, err
	}
	f, err := store.Open(in.Base.Digest)
	if err != nil {
		return protocol.ResolvedRef{}, err
	}
	f.Close()
	verifyRoot, err := os.MkdirTemp("", "lxp-git-verify-")
	if err != nil {
		return protocol.ResolvedRef{}, err
	}
	defer os.RemoveAll(verifyRoot)
	initArgs := []string{"init", "--bare"}
	if len(in.Reference.Revision) == 64 {
		initArgs = append(initArgs, "--object-format=sha256")
	}
	initArgs = append(initArgs, verifyRoot)
	if err := runGit(ctx, "", initArgs...); err != nil {
		return protocol.ResolvedRef{}, err
	}
	if err := runGit(ctx, verifyRoot, "bundle", "verify", basePath); err != nil {
		return protocol.ResolvedRef{}, err
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return protocol.ResolvedRef{}, err
	}
	if err := runGit(ctx, "", "clone", "--no-checkout", basePath, target); err != nil {
		return protocol.ResolvedRef{}, err
	}
	if err := runGit(ctx, target, "remote", "remove", "origin"); err != nil {
		return protocol.ResolvedRef{}, err
	}
	if err := runGit(ctx, target, "read-tree", in.Reference.Revision); err != nil {
		return protocol.ResolvedRef{}, err
	}
	if err := validatePortableRepository(ctx, target, in.Reference.Revision); err != nil {
		return protocol.ResolvedRef{}, err
	}
	if err := runGit(ctx, target, "checkout", "--detach", "--force", in.Reference.Revision); err != nil {
		return protocol.ResolvedRef{}, err
	}
	if in.State != nil {
		if err := restoreGitState(ctx, target, *in.State, store); err != nil {
			return protocol.ResolvedRef{}, err
		}
	}
	if err := validatePortableRepository(ctx, target, in.Reference.Revision); err != nil {
		return protocol.ResolvedRef{}, err
	}
	return protocol.ResolvedRef{ID: component.ID, Description: component.Description, Path: component.Path, Provider: "git", Contract: component.Contract, Config: component.Config, Revision: in.Reference.Revision, PoolPath: target, Materialized: target, Metadata: component.Metadata, Requires: component.Requires}, nil
}

func writeGitState(ctx context.Context, root, outPath string) (bool, error) {
	diff, err := gitOutput(ctx, root, "diff", "--binary", "--cached", "HEAD")
	if err != nil {
		return false, err
	}
	if len(diff) == 0 {
		return false, nil
	}
	out, err := os.Create(outPath)
	if err != nil {
		return false, err
	}
	tw := tar.NewWriter(out)
	if len(diff) > 0 {
		if err := writeTarBytes(tw, "diff.patch", []byte(diff), 0o600); err != nil {
			out.Close()
			return false, err
		}
	}
	if err := tw.Close(); err != nil {
		out.Close()
		return false, err
	}
	return true, out.Close()
}

func restoreGitState(ctx context.Context, root string, payload spec.Payload, store bundle.Store) error {
	f, err := store.Open(payload.Digest)
	if err != nil {
		return err
	}
	defer f.Close()
	tr := tar.NewReader(f)
	seenPatch := false
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		if h.Name == "diff.patch" {
			if seenPatch || h.Typeflag != tar.TypeReg || h.Size < 0 || h.Size > 256<<20 {
				return fmt.Errorf("invalid git patch entry")
			}
			seenPatch = true
			cmd := execGitApply(ctx, root, tr)
			if err := cmd; err != nil {
				return err
			}
			continue
		}
		return fmt.Errorf("unexpected git state entry %q", h.Name)
	}
	if !seenPatch {
		return fmt.Errorf("git state payload is missing diff.patch")
	}
	return nil
}

func splitNUL(value string) []string {
	var out []string
	for _, item := range strings.Split(value, "\x00") {
		if item != "" {
			out = append(out, item)
		}
	}
	return out
}

func findEmptyGitDirs(root string) ([]string, error) {
	var out []string
	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if path == root {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		if rel == ".git" {
			if info.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if !info.IsDir() {
			return nil
		}
		entries, err := os.ReadDir(path)
		if err != nil {
			return err
		}
		if len(entries) == 0 {
			out = append(out, filepath.ToSlash(rel))
		}
		return nil
	})
	return out, err
}

func validateGitLink(path, target string) error {
	if target == "" || filepath.IsAbs(filepath.FromSlash(target)) {
		return fmt.Errorf("git symlink %q has unsafe target %q", path, target)
	}
	resolved := filepath.Clean(filepath.Join(filepath.Dir(filepath.FromSlash(path)), filepath.FromSlash(target)))
	if resolved == ".." || strings.HasPrefix(resolved, ".."+string(filepath.Separator)) {
		return fmt.Errorf("git symlink %q escapes worktree", path)
	}
	return nil
}

func validatePortableRepository(ctx context.Context, root, revision string) error {
	shallow, err := gitOutput(ctx, root, "rev-parse", "--is-shallow-repository")
	if err != nil {
		return err
	}
	if strings.TrimSpace(shallow) == "true" {
		return fmt.Errorf("embedded export does not support shallow Git repositories")
	}
	if err := validateGitEntries(ctx, root, revision); err != nil {
		return err
	}
	if err := validateGitEntries(ctx, root, "--index"); err != nil {
		return err
	}
	paths, err := gitOutput(ctx, root, "ls-files", "-z")
	if err != nil {
		return err
	}
	if paths == "" {
		return nil
	}
	for _, args := range [][]string{
		{"check-attr", "-z", "--stdin", "filter"},
		{"check-attr", "--cached", "-z", "--stdin", "filter"},
	} {
		attrs, err := gitOutputInput(ctx, root, strings.NewReader(paths), args...)
		if err != nil {
			return err
		}
		fields := splitNUL(attrs)
		if len(fields)%3 != 0 {
			return fmt.Errorf("Git returned an invalid attribute response")
		}
		for i := 0; i < len(fields); i += 3 {
			value := fields[i+2]
			if value != "unspecified" && value != "unset" {
				return fmt.Errorf("embedded export rejects filtered Git path %q", fields[i])
			}
		}
	}
	return nil
}

func validateGitEntries(ctx context.Context, root, source string) error {
	var output string
	var err error
	if source == "--index" {
		output, err = gitOutput(ctx, root, "ls-files", "--stage", "-z")
	} else {
		output, err = gitOutput(ctx, root, "ls-tree", "-r", "-z", source)
	}
	if err != nil {
		return err
	}
	for _, entry := range splitNUL(output) {
		meta, path, ok := strings.Cut(entry, "\t")
		if !ok {
			return fmt.Errorf("Git returned an invalid tree entry")
		}
		fields := strings.Fields(meta)
		if len(fields) < 3 {
			return fmt.Errorf("Git returned an invalid tree entry for %q", path)
		}
		mode := fields[0]
		object := fields[2]
		if source == "--index" {
			object = fields[1]
		}
		switch mode {
		case "160000":
			return fmt.Errorf("embedded export rejects Git submodule %q; register it as a separate Component", path)
		case "120000":
			target, err := gitOutput(ctx, root, "cat-file", "blob", object)
			if err != nil {
				return err
			}
			if err := validateGitLink(path, target); err != nil {
				return err
			}
		}
	}
	return nil
}

func gitOutputInput(ctx context.Context, dir string, input io.Reader, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir, cmd.Stdin = dir, input
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("git %s: %w\n%s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return string(out), nil
}

func execGitApply(ctx context.Context, root string, patch io.Reader) error {
	cmd := exec.CommandContext(ctx, "git", "apply", "--binary", "--index", "-")
	cmd.Dir, cmd.Stdin = root, patch
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("git apply: %w\n%s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func writeTarBytes(tw *tar.Writer, name string, data []byte, mode int64) error {
	if err := tw.WriteHeader(&tar.Header{Name: name, Mode: mode, Size: int64(len(data)), Typeflag: tar.TypeReg}); err != nil {
		return err
	}
	_, err := tw.Write(data)
	return err
}
