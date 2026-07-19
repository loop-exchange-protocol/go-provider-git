package gitprovider

import (
	"archive/tar"
	"context"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/loop-exchange-protocol/lxp/pkg/bundle"
	"github.com/loop-exchange-protocol/lxp/pkg/protocol"
	providerapi "github.com/loop-exchange-protocol/lxp/pkg/provider"
	"github.com/loop-exchange-protocol/lxp/pkg/spec"
)

type portableGit struct {
	Reference spec.Reference
	Base      spec.Payload
	State     *spec.Payload
}

const maxGitStatePatchSize = int64(256 << 20)

func componentFor(ref protocol.ResolvedRef, distribution string) spec.Component {
	return spec.Component{ID: ref.ID, Description: ref.Description, Path: ref.Path, Provider: GitContract, Config: ref.Config, Distribution: distribution, Requires: ref.Requires, Metadata: ref.Metadata}
}

func (p Provider) referenceDescriptor(ctx context.Context, ref protocol.ResolvedRef) (spec.Reference, error) {
	revision, err := gitOutput(ctx, ref.Materialized, "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil {
		return spec.Reference{}, err
	}
	revision = strings.TrimSpace(revision)
	if !fullObjectID(revision) {
		return spec.Reference{}, fmt.Errorf("%s reference requires a full object ID", GitContract.String())
	}
	indexTree, err := gitIndexTree(ctx, ref.Materialized)
	if err != nil {
		return spec.Reference{}, err
	}
	if err := validatePortableRepository(ctx, ref.Materialized, revision, lfsPointerMode(ref.Config), ref.Children, true); err != nil {
		return spec.Reference{}, err
	}
	revisionTree, err := gitOutput(ctx, ref.Materialized, "rev-parse", "--verify", revision+"^{tree}")
	if err != nil {
		return spec.Reference{}, err
	}
	if indexTree != strings.TrimSpace(revisionTree) {
		return spec.Reference{}, fmt.Errorf("%s reference and mirrored export require an index matching HEAD; commit selected changes or use embedded", GitContract.String())
	}
	locator, err := portableGitLocator(ref)
	if err != nil {
		return spec.Reference{}, err
	}
	if err := verifyReachableRevision(ctx, ref.Materialized, locator, revision); err != nil {
		return spec.Reference{}, err
	}
	if err := requireUnchangedExportState(ctx, ref.Materialized, revision, indexTree); err != nil {
		return spec.Reference{}, err
	}
	return spec.Reference{Locator: locator, Revision: revision}, nil
}

func (p Provider) exportEmbedded(ctx context.Context, ref protocol.ResolvedRef, store bundle.Store, includeState, allowLFSPointers bool) (portableGit, error) {
	repo := p.repoRoot(ref)
	revision, err := gitOutput(ctx, ref.Materialized, "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil {
		return portableGit{}, err
	}
	revision = strings.TrimSpace(revision)
	indexTree, err := gitIndexTree(ctx, ref.Materialized)
	if err != nil {
		return portableGit{}, err
	}
	if err := validatePortableRepository(ctx, ref.Materialized, revision, allowLFSPointers, ref.Children, true); err != nil {
		return portableGit{}, err
	}

	tmp, err := os.MkdirTemp("", "lxp-git-export-")
	if err != nil {
		return portableGit{}, err
	}
	defer os.RemoveAll(tmp)
	basePath := filepath.Join(tmp, "repository.bundle")
	if err := runGit(ctx, repo, "bundle", "create", basePath, "HEAD"); err != nil {
		return portableGit{}, err
	}
	heads, err := gitOutput(ctx, repo, "bundle", "list-heads", basePath)
	if err != nil {
		return portableGit{}, err
	}
	headFields := strings.Fields(heads)
	if len(headFields) != 2 || headFields[0] != revision || headFields[1] != "HEAD" {
		return portableGit{}, fmt.Errorf("Git HEAD changed while creating the portable bundle")
	}
	baseDigest, baseSize, err := store.PutFile(basePath)
	if err != nil {
		return portableGit{}, err
	}

	var state *spec.Payload
	if includeState {
		statePath := filepath.Join(tmp, "state.tar")
		hasState, err := writeGitState(ctx, ref.Materialized, statePath)
		if err != nil {
			return portableGit{}, err
		}
		if hasState {
			digest, size, err := store.PutFile(statePath)
			if err != nil {
				return portableGit{}, err
			}
			state = &spec.Payload{MediaType: "application/vnd.loop.git-worktree-state.v1+tar", Digest: digest, Size: size}
		}
	}
	if err := requireUnchangedExportState(ctx, ref.Materialized, revision, indexTree); err != nil {
		return portableGit{}, err
	}
	return portableGit{Reference: spec.Reference{Revision: revision}, Base: spec.Payload{MediaType: "application/vnd.git.bundle", Digest: baseDigest, Size: baseSize}, State: state}, nil
}

func gitIndexTree(ctx context.Context, root string) (string, error) {
	tree, err := gitOutput(ctx, root, "write-tree")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(tree), nil
}

func requireUnchangedExportState(ctx context.Context, root, revision, indexTree string) error {
	current, err := gitOutput(ctx, root, "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil {
		return err
	}
	if strings.TrimSpace(current) != revision {
		return fmt.Errorf("Git HEAD changed during export; retry from a stable worktree")
	}
	currentIndexTree, err := gitIndexTree(ctx, root)
	if err != nil {
		return err
	}
	if currentIndexTree != indexTree {
		return fmt.Errorf("Git index changed during export; retry from a stable worktree")
	}
	return nil
}

func (p Provider) ExportComponent(ctx context.Context, ref protocol.ResolvedRef, mode string, store bundle.Store) (spec.Component, error) {
	switch mode {
	case "reference":
		reference, err := p.referenceDescriptor(ctx, ref)
		if err != nil {
			return spec.Component{}, err
		}
		result := componentFor(ref, mode)
		result.Reference = &reference
		return result, nil
	case "embedded":
		portable, err := p.exportEmbedded(ctx, ref, store, true, false)
		if err != nil {
			return spec.Component{}, err
		}
		result := componentFor(ref, mode)
		payloads := map[string]spec.Payload{"base": portable.Base}
		if portable.State != nil {
			payloads["state"] = *portable.State
		}
		result.Embedded = &spec.Embedded{Revision: portable.Reference.Revision, Payloads: payloads}
		return result, nil
	case "mirrored":
		reference, err := p.referenceDescriptor(ctx, ref)
		if err != nil {
			return spec.Component{}, err
		}
		portable, err := p.exportEmbedded(ctx, ref, store, false, lfsPointerMode(ref.Config))
		if err != nil {
			return spec.Component{}, err
		}
		if reference.Revision != portable.Reference.Revision {
			return spec.Component{}, fmt.Errorf("Git HEAD changed while exporting mirrored component %q", ref.ID)
		}
		result := componentFor(ref, mode)
		result.Reference = &reference
		result.Embedded = &spec.Embedded{Revision: reference.Revision, Payloads: map[string]spec.Payload{"base": portable.Base}}
		return result, nil
	default:
		return spec.Component{}, fmt.Errorf("%s does not support distribution %q", GitContract.String(), mode)
	}
}

func (p Provider) Validate(ctx context.Context, component spec.Component, store bundle.Store, target providerapi.ApplyTarget) error {
	if component.Provider != GitContract {
		return fmt.Errorf("Git Provider cannot satisfy contract %s", component.Provider.String())
	}
	for _, child := range target.Children {
		if child.Provider != GitContract {
			return fmt.Errorf("Git child %q requires contract %s", child.Path, GitContract.String())
		}
	}
	switch component.Distribution {
	case "reference":
		if component.Reference == nil || component.Embedded != nil || !fullObjectID(component.Reference.Revision) {
			return fmt.Errorf("Git component %q has an invalid reference distribution", component.ID)
		}
		if component.Reference.Subdir != "" {
			return fmt.Errorf("Git component %q does not support reference subdir", component.ID)
		}
		return validatePortableGitLocator(component.Reference.Locator)
	case "embedded":
		portable, err := embeddedPortable(component, true)
		if err != nil {
			return err
		}
		return p.validateEmbedded(ctx, component, portable, store, target.Children)
	case "mirrored":
		if component.Reference == nil || component.Embedded == nil || component.Reference.Revision != component.Embedded.Revision {
			return fmt.Errorf("Git component %q has an invalid mirrored distribution", component.ID)
		}
		if err := validatePortableGitLocator(component.Reference.Locator); err != nil {
			return err
		}
		portable, err := embeddedPortable(component, false)
		if err != nil {
			return err
		}
		return p.validateEmbedded(ctx, component, portable, store, target.Children)
	default:
		return fmt.Errorf("%s does not support distribution %q", GitContract.String(), component.Distribution)
	}
}

func (p Provider) validateEmbedded(ctx context.Context, component spec.Component, portable portableGit, store bundle.Store, children []protocol.ChildComponent) error {
	validationRoot, err := os.MkdirTemp("", "lxp-git-validate-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(validationRoot)
	_, err = p.importPortable(ctx, component, portable, store, filepath.Join(validationRoot, "repository"), children)
	return err
}

func (p Provider) Apply(ctx context.Context, component spec.Component, store bundle.Store, target providerapi.ApplyTarget) (protocol.ResolvedRef, error) {
	if err := os.MkdirAll(filepath.Dir(target.Path), 0o755); err != nil {
		return protocol.ResolvedRef{}, err
	}
	stageRoot, err := os.MkdirTemp(filepath.Dir(target.Path), ".lxp-git-apply-")
	if err != nil {
		return protocol.ResolvedRef{}, err
	}
	defer os.RemoveAll(stageRoot)
	stagedTarget := filepath.Join(stageRoot, "repository")
	observed, err := p.applyFresh(ctx, component, store, providerapi.ApplyTarget{Workdir: target.Workdir, Path: stagedTarget, Children: target.Children})
	if err != nil {
		return protocol.ResolvedRef{}, err
	}
	if err := replaceTargetPreservingChildren(target.Path, stagedTarget, target.Children); err != nil {
		return protocol.ResolvedRef{}, err
	}
	if err := initializeDeclaredSubmoduleConfigs(ctx, target.Path, target.Children); err != nil {
		return protocol.ResolvedRef{}, err
	}
	observed.PoolPath = target.Path
	observed.Materialized = target.Path
	return observed, nil
}

func (p Provider) applyFresh(ctx context.Context, component spec.Component, store bundle.Store, target providerapi.ApplyTarget) (protocol.ResolvedRef, error) {
	switch component.Distribution {
	case "reference":
		if component.Reference == nil || component.Embedded != nil {
			return protocol.ResolvedRef{}, fmt.Errorf("Git component %q has an invalid reference distribution", component.ID)
		}
		return p.importReference(ctx, component, *component.Reference, target.Path, target.Children)
	case "embedded":
		if component.Embedded == nil || component.Reference != nil {
			return protocol.ResolvedRef{}, fmt.Errorf("Git component %q has an invalid embedded distribution", component.ID)
		}
		portable, err := embeddedPortable(component, true)
		if err != nil {
			return protocol.ResolvedRef{}, err
		}
		return p.importPortable(ctx, component, portable, store, target.Path, target.Children)
	case "mirrored":
		if component.Reference == nil || component.Embedded == nil {
			return protocol.ResolvedRef{}, fmt.Errorf("Git component %q has an invalid mirrored distribution", component.ID)
		}
		if component.Reference.Revision != component.Embedded.Revision {
			return protocol.ResolvedRef{}, fmt.Errorf("Git component %q has mismatched mirrored revisions", component.ID)
		}
		portable, err := embeddedPortable(component, false)
		if err != nil {
			return protocol.ResolvedRef{}, err
		}
		if err := p.validateEmbedded(ctx, component, portable, store, target.Children); err != nil {
			return protocol.ResolvedRef{}, fmt.Errorf("validate mirrored fallback: %w", err)
		}
		materialized, referenceErr := p.importReference(ctx, component, *component.Reference, target.Path, target.Children)
		if referenceErr == nil {
			return materialized, nil
		}
		if err := os.RemoveAll(target.Path); err != nil {
			return protocol.ResolvedRef{}, fmt.Errorf("clean failed mirrored reference restore: %w", err)
		}
		materialized, embeddedErr := p.importPortable(ctx, component, portable, store, target.Path, target.Children)
		if embeddedErr != nil {
			return protocol.ResolvedRef{}, fmt.Errorf("mirrored reference restore failed: %v; embedded fallback failed: %w", referenceErr, embeddedErr)
		}
		if err := runGit(ctx, target.Path, "remote", "add", "origin", component.Reference.Locator); err != nil {
			return protocol.ResolvedRef{}, fmt.Errorf("restore mirrored origin: %w", err)
		}
		materialized.Source = component.Reference.Locator
		materialized.Distribution = "mirrored"
		return materialized, nil
	default:
		return protocol.ResolvedRef{}, fmt.Errorf("%s does not support distribution %q", GitContract.String(), component.Distribution)
	}
}

func replaceTargetPreservingChildren(target, staged string, children []protocol.ChildComponent) error {
	info, err := os.Lstat(target)
	if os.IsNotExist(err) {
		return os.Rename(staged, target)
	}
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return fmt.Errorf("Git target %q is not a safe directory", target)
	}
	type movedChild struct{ source, staged string }
	var moved []movedChild
	restore := func() {
		for i := len(moved) - 1; i >= 0; i-- {
			_ = os.MkdirAll(filepath.Dir(moved[i].source), 0o755)
			_ = os.Rename(moved[i].staged, moved[i].source)
		}
	}
	for _, child := range children {
		source := filepath.Join(target, filepath.FromSlash(child.Path))
		childInfo, err := os.Lstat(source)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			restore()
			return err
		}
		if childInfo.Mode()&os.ModeSymlink != 0 || !childInfo.IsDir() {
			restore()
			return fmt.Errorf("Git child target %q is not a safe directory", child.Path)
		}
		destination := filepath.Join(staged, filepath.FromSlash(child.Path))
		if err := os.RemoveAll(destination); err != nil {
			restore()
			return err
		}
		if err := os.MkdirAll(filepath.Dir(destination), 0o755); err != nil {
			restore()
			return err
		}
		if err := os.Rename(source, destination); err != nil {
			restore()
			return err
		}
		moved = append(moved, movedChild{source: source, staged: destination})
	}
	if err := os.RemoveAll(target); err != nil {
		restore()
		return err
	}
	if err := os.Rename(staged, target); err != nil {
		_ = os.MkdirAll(target, 0o755)
		restore()
		return err
	}
	return nil
}

func embeddedPortable(component spec.Component, allowState bool) (portableGit, error) {
	if component.Embedded == nil || !fullObjectID(component.Embedded.Revision) {
		return portableGit{}, fmt.Errorf("Git component %q requires a full embedded object ID", component.ID)
	}
	base, ok := component.Embedded.Payloads["base"]
	if !ok || base.MediaType != "application/vnd.git.bundle" {
		return portableGit{}, fmt.Errorf("Git component %q requires one application/vnd.git.bundle base payload", component.ID)
	}
	limit := 1
	if allowState {
		limit = 2
	}
	if len(component.Embedded.Payloads) > limit {
		return portableGit{}, fmt.Errorf("Git component %q contains unsupported payload roles", component.ID)
	}
	portable := portableGit{Reference: spec.Reference{Revision: component.Embedded.Revision}, Base: base}
	for role, payload := range component.Embedded.Payloads {
		switch role {
		case "base":
		case "state":
			if !allowState || payload.MediaType != "application/vnd.loop.git-worktree-state.v1+tar" {
				return portableGit{}, fmt.Errorf("Git component %q has an unsupported state payload", component.ID)
			}
			portable.State = &payload
		default:
			return portableGit{}, fmt.Errorf("Git component %q contains unsupported payload role %q", component.ID, role)
		}
	}
	return portable, nil
}

func portableGitLocator(ref protocol.ResolvedRef) (string, error) {
	if err := validatePortableGitLocator(ref.Source); err != nil {
		return "", fmt.Errorf("Git component %q has no portable reference locator: %w", ref.ID, err)
	}
	return ref.Source, nil
}

func validatePortableGitLocator(locator string) error {
	if locator == "" {
		return fmt.Errorf("locator is empty")
	}
	if strings.ContainsAny(locator, "\x00\r\n\t ") || strings.ContainsAny(locator, "?#") {
		return fmt.Errorf("locator contains unsupported characters")
	}
	if strings.Contains(locator, "://") {
		parsed, err := url.Parse(locator)
		if err != nil {
			return fmt.Errorf("invalid locator")
		}
		if parsed.RawQuery != "" || parsed.Fragment != "" || parsed.Host == "" || parsed.Path == "" || parsed.Path == "/" {
			return fmt.Errorf("locator must contain only a network host and repository path")
		}
		switch parsed.Scheme {
		case "https", "git":
			if parsed.User != nil {
				return fmt.Errorf("locator must not contain user information")
			}
		case "ssh":
			if parsed.User != nil {
				if _, hasPassword := parsed.User.Password(); hasPassword {
					return fmt.Errorf("locator must not contain credentials")
				}
			}
		default:
			return fmt.Errorf("unsupported locator scheme %q", parsed.Scheme)
		}
		return nil
	}
	if filepath.IsAbs(filepath.FromSlash(locator)) || strings.Contains(locator, "\\") {
		return fmt.Errorf("local filesystem locators are not portable")
	}
	left, right, ok := strings.Cut(locator, ":")
	if !ok || left == "" || right == "" || strings.Contains(left, "/") {
		return fmt.Errorf("locator is not a supported network Git URL")
	}
	host := left
	if _, candidate, found := strings.Cut(left, "@"); found {
		host = candidate
	}
	if host == "" || strings.ContainsAny(host, "@:") {
		return fmt.Errorf("locator has an invalid SSH host")
	}
	return nil
}

func rejectEmbeddedGitCredentials(locator string) error {
	if !strings.Contains(locator, "://") {
		return nil
	}
	parsed, err := url.Parse(locator)
	if err != nil {
		return fmt.Errorf("invalid selector URL")
	}
	if parsed.RawQuery != "" {
		return fmt.Errorf("selector URL query parameters are not allowed")
	}
	if parsed.User != nil {
		if parsed.Scheme != "ssh" || parsed.User.String() == "" {
			return fmt.Errorf("selector URL must not contain credentials")
		}
		if _, hasPassword := parsed.User.Password(); hasPassword {
			return fmt.Errorf("selector URL must not contain credentials")
		}
	}
	return nil
}

func verifyReachableRevision(ctx context.Context, repository, locator, revision string) error {
	refs, err := gitOutput(ctx, "", "ls-remote", locator)
	if err != nil {
		return fmt.Errorf("verify Git reference: %w", err)
	}
	for _, line := range strings.Split(refs, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 || !fullObjectID(fields[0]) {
			continue
		}
		if fields[0] == revision {
			return nil
		}
		if _, err := gitOutput(ctx, repository, "cat-file", "-e", fields[0]+"^{commit}"); err != nil {
			continue
		}
		args := []string{"merge-base", "--is-ancestor", revision, fields[0] + "^{commit}"}
		cmd, commandCtx, cancel := newGitCommand(ctx, repository, args...)
		err := cmd.Run()
		commandErr := commandCtx.Err()
		cancel()
		if commandErr != nil {
			return gitCommandError(commandCtx, args, err, "")
		}
		if err == nil {
			return nil
		}
	}
	return fmt.Errorf("Git reference revision %s is not reachable from an advertised remote ref", revision)
}

func (p Provider) importReference(ctx context.Context, component spec.Component, reference spec.Reference, target string, children []protocol.ChildComponent) (out protocol.ResolvedRef, err error) {
	if !fullObjectID(reference.Revision) {
		return protocol.ResolvedRef{}, fmt.Errorf("Git component %q requires a full reference object ID", component.ID)
	}
	if reference.Subdir != "" {
		return protocol.ResolvedRef{}, fmt.Errorf("Git component %q does not support reference subdir", component.ID)
	}
	if err := validatePortableGitLocator(reference.Locator); err != nil {
		return protocol.ResolvedRef{}, fmt.Errorf("Git component %q has an invalid reference locator: %w", component.ID, err)
	}
	defer func() {
		if err != nil {
			_ = os.RemoveAll(target)
		}
	}()
	if err = os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return protocol.ResolvedRef{}, err
	}
	if err = runGit(ctx, "", "clone", "--no-checkout", reference.Locator, target); err != nil {
		return protocol.ResolvedRef{}, err
	}
	if _, err = gitOutput(ctx, target, "cat-file", "-e", reference.Revision+"^{commit}"); err != nil {
		return protocol.ResolvedRef{}, fmt.Errorf("reference does not contain locked revision: %w", err)
	}
	if err = runGit(ctx, target, "read-tree", reference.Revision); err != nil {
		return protocol.ResolvedRef{}, err
	}
	allowLFSPointers := lfsPointerMode(component.Config)
	if err = validatePortableRepository(ctx, target, reference.Revision, allowLFSPointers, children, true); err != nil {
		return protocol.ResolvedRef{}, err
	}
	if err = checkoutGit(ctx, target, reference.Revision, allowLFSPointers); err != nil {
		return protocol.ResolvedRef{}, err
	}
	head, headErr := gitOutput(ctx, target, "rev-parse", "HEAD")
	if headErr != nil {
		return protocol.ResolvedRef{}, headErr
	}
	if strings.TrimSpace(head) != reference.Revision {
		return protocol.ResolvedRef{}, fmt.Errorf("reference checkout did not materialize locked revision")
	}
	if err = initializeDeclaredSubmoduleConfigs(ctx, target, children); err != nil {
		return protocol.ResolvedRef{}, err
	}
	return protocol.ResolvedRef{ID: component.ID, Description: component.Description, Path: component.Path, Provider: GitContract, Distribution: component.Distribution, Config: component.Config, Source: reference.Locator, Revision: reference.Revision, PoolPath: target, Materialized: target, Metadata: component.Metadata, Requires: component.Requires}, nil
}

func (p Provider) importPortable(ctx context.Context, component spec.Component, in portableGit, store bundle.Store, target string, children []protocol.ChildComponent) (protocol.ResolvedRef, error) {
	allowLFSPointers := component.Distribution == "mirrored" && lfsPointerMode(component.Config)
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
	if err := validatePortableRepository(ctx, target, in.Reference.Revision, allowLFSPointers, children, in.State == nil); err != nil {
		return protocol.ResolvedRef{}, err
	}
	if err := checkoutGit(ctx, target, in.Reference.Revision, allowLFSPointers); err != nil {
		return protocol.ResolvedRef{}, err
	}
	if in.State != nil {
		if err := restoreGitState(ctx, target, *in.State, store); err != nil {
			return protocol.ResolvedRef{}, err
		}
	}
	if err := validatePortableRepository(ctx, target, in.Reference.Revision, allowLFSPointers, children, true); err != nil {
		return protocol.ResolvedRef{}, err
	}
	if err := initializeDeclaredSubmoduleConfigs(ctx, target, children); err != nil {
		return protocol.ResolvedRef{}, err
	}
	return protocol.ResolvedRef{ID: component.ID, Description: component.Description, Path: component.Path, Provider: GitContract, Distribution: component.Distribution, Config: component.Config, Revision: in.Reference.Revision, PoolPath: target, Materialized: target, Metadata: component.Metadata, Requires: component.Requires}, nil
}

func writeGitState(ctx context.Context, root, outPath string) (bool, error) {
	return writeGitStateWithLimit(ctx, root, outPath, maxGitStatePatchSize)
}

type sizeLimitedWriter struct {
	dst      io.Writer
	limit    int64
	written  int64
	exceeded bool
}

func (w *sizeLimitedWriter) Write(p []byte) (int, error) {
	original := len(p)
	remaining := w.limit - w.written
	if remaining <= 0 {
		w.exceeded = w.exceeded || original > 0
		return original, nil
	}
	if int64(len(p)) > remaining {
		p = p[:remaining]
		w.exceeded = true
	}
	n, err := w.dst.Write(p)
	w.written += int64(n)
	if err != nil {
		return n, err
	}
	return original, nil
}

func writeGitStateWithLimit(ctx context.Context, root, outPath string, limit int64) (hasState bool, err error) {
	if limit < 0 {
		return false, fmt.Errorf("Git staged patch limit must not be negative")
	}
	diffPath := outPath + ".patch"
	diff, err := os.OpenFile(diffPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return false, err
	}
	defer os.Remove(diffPath)
	writer := &sizeLimitedWriter{dst: diff, limit: limit}
	args := []string{"diff", "--binary", "--cached", "HEAD"}
	cmd, commandCtx, cancel := newGitCommand(ctx, root, args...)
	defer cancel()
	output := &boundedOutput{limit: maxGitDiagnosticBytes}
	cmd.Stdout, cmd.Stderr = writer, output
	commandErr := cmd.Run()
	closeErr := diff.Close()
	if commandErr != nil {
		return false, gitCommandError(commandCtx, args, commandErr, output.String())
	}
	if closeErr != nil {
		return false, closeErr
	}
	if writer.exceeded {
		return false, fmt.Errorf("Git staged patch exceeds the %d MiB import limit", maxGitStatePatchSize>>20)
	}
	if writer.written == 0 {
		return false, nil
	}
	in, err := os.Open(diffPath)
	if err != nil {
		return false, err
	}
	defer in.Close()
	out, err := os.OpenFile(outPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return false, err
	}
	defer func() {
		if err != nil {
			_ = os.Remove(outPath)
		}
	}()
	tw := tar.NewWriter(out)
	if err = tw.WriteHeader(&tar.Header{Name: "diff.patch", Mode: 0o600, Size: writer.written, Typeflag: tar.TypeReg}); err == nil {
		_, err = io.Copy(tw, in)
	}
	if closeTarErr := tw.Close(); err == nil {
		err = closeTarErr
	}
	if closeOutErr := out.Close(); err == nil {
		err = closeOutErr
	}
	if err != nil {
		return false, err
	}
	return true, nil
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
			if seenPatch || h.Typeflag != tar.TypeReg || h.Size < 0 || h.Size > maxGitStatePatchSize {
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

func lfsPointerMode(config map[string]any) bool {
	mode, ok := config["lfs_mode"].(string)
	return ok && mode == "pointer"
}

func repositoryUsesLFS(ctx context.Context, root string) (bool, error) {
	paths, err := gitOutput(ctx, root, "ls-files", "-z")
	if err != nil || paths == "" {
		return false, err
	}
	attrs, err := gitOutputInput(ctx, root, strings.NewReader(paths), "check-attr", "--cached", "-z", "--stdin", "filter")
	if err != nil {
		return false, err
	}
	fields := splitNUL(attrs)
	if len(fields)%3 != 0 {
		return false, fmt.Errorf("Git returned an invalid attribute response")
	}
	for i := 0; i < len(fields); i += 3 {
		if fields[i+2] == "lfs" {
			return true, nil
		}
	}
	return false, nil
}

func checkoutGit(ctx context.Context, root, revision string, allowLFSPointers bool) error {
	args := []string{"checkout", "--detach", "--force", revision}
	if allowLFSPointers {
		args = append([]string{"-c", "filter.lfs.process=", "-c", "filter.lfs.smudge=cat", "-c", "filter.lfs.required=false"}, args...)
	}
	return runGit(ctx, root, args...)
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

func validatePortableRepository(ctx context.Context, root, revision string, allowLFSPointers bool, children []protocol.ChildComponent, enforceSelectedChildren bool) error {
	shallow, err := gitOutput(ctx, root, "rev-parse", "--is-shallow-repository")
	if err != nil {
		return err
	}
	if strings.TrimSpace(shallow) == "true" {
		return fmt.Errorf("%s exchange does not support shallow Git repositories", GitContract.String())
	}
	if err := validateGitEntries(ctx, root, revision, children, false); err != nil {
		return err
	}
	if err := validateGitEntries(ctx, root, "--index", children, enforceSelectedChildren); err != nil {
		return err
	}
	paths, err := gitOutput(ctx, root, "ls-files", "-z")
	if err != nil {
		return err
	}
	if paths == "" {
		return nil
	}
	var ownedPaths []string
	for _, path := range splitNUL(paths) {
		if _, nested := nestedChildForPath(children, path); !nested {
			ownedPaths = append(ownedPaths, path)
		}
	}
	if len(ownedPaths) == 0 {
		return nil
	}
	paths = strings.Join(ownedPaths, "\x00") + "\x00"
	for _, check := range []struct {
		args          []string
		validateBlobs bool
	}{
		{args: []string{"check-attr", "-z", "--stdin", "filter"}},
		{args: []string{"check-attr", "--cached", "-z", "--stdin", "filter"}, validateBlobs: true},
	} {
		attrs, err := gitOutputInput(ctx, root, strings.NewReader(paths), check.args...)
		if err != nil {
			return err
		}
		fields := splitNUL(attrs)
		if len(fields)%3 != 0 {
			return fmt.Errorf("Git returned an invalid attribute response")
		}
		for i := 0; i < len(fields); i += 3 {
			value := fields[i+2]
			if value != "unspecified" && value != "unset" && !(allowLFSPointers && value == "lfs") {
				return fmt.Errorf("%s exchange rejects filtered Git path %q", GitContract.String(), fields[i])
			}
			if check.validateBlobs && value == "lfs" {
				if err := validateTrackedLFSPointer(ctx, root, fields[i]); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func validateTrackedLFSPointer(ctx context.Context, root, path string) error {
	entry, err := gitOutput(ctx, root, "ls-files", "--stage", "-z", "--", path)
	if err != nil {
		return err
	}
	entries := splitNUL(entry)
	if len(entries) != 1 {
		return fmt.Errorf("Git LFS path %q does not resolve to one index entry", path)
	}
	meta, indexedPath, ok := strings.Cut(entries[0], "\t")
	fields := strings.Fields(meta)
	if !ok || indexedPath != path || len(fields) != 3 || fields[2] != "0" {
		return fmt.Errorf("Git LFS path %q has an unsupported index entry", path)
	}
	blob, err := gitOutput(ctx, root, "cat-file", "blob", fields[1])
	if err != nil {
		return err
	}
	lines := strings.Split(strings.TrimSuffix(blob, "\n"), "\n")
	if len(lines) != 3 || lines[0] != "version https://git-lfs.github.com/spec/v1" || !strings.HasPrefix(lines[1], "oid sha256:") {
		return fmt.Errorf("Git LFS path %q is not a canonical pointer blob", path)
	}
	oid := strings.TrimPrefix(lines[1], "oid sha256:")
	if len(oid) != 64 || !looksLikeCommit(oid) || !strings.HasPrefix(lines[2], "size ") {
		return fmt.Errorf("Git LFS path %q is not a canonical pointer blob", path)
	}
	if _, err := strconv.ParseUint(strings.TrimPrefix(lines[2], "size "), 10, 64); err != nil {
		return fmt.Errorf("Git LFS path %q is not a canonical pointer blob", path)
	}
	return nil
}

func validateGitEntries(ctx context.Context, root, source string, children []protocol.ChildComponent, enforceSelectedChildren bool) error {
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
		if child, nested := nestedChildForPath(children, path); nested {
			if path == child.Path && mode == "160000" {
				if child.Provider != GitContract {
					return fmt.Errorf("Git submodule %q requires a %s child Component", path, GitContract.String())
				}
				if source == "--index" && enforceSelectedChildren && child.Revision != object {
					return fmt.Errorf("Git submodule %q selects revision %s but child Component %q exports %s", path, object, child.ID, child.Revision)
				}
				continue
			}
			return fmt.Errorf("Git path %q overlaps nested Component %q; the parent must leave the child subtree unowned", path, child.ID)
		}
		switch mode {
		case "160000":
			return fmt.Errorf("Git submodule %q has no nested child Component; initialize and register it with lxp add", path)
		case "120000":
			for _, child := range children {
				if strings.HasPrefix(child.Path, path+"/") {
					return fmt.Errorf("nested Component %q crosses Git symlink %q", child.ID, path)
				}
			}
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

func execGitApply(ctx context.Context, root string, patch io.Reader) error {
	args := []string{"apply", "--binary", "--index", "-"}
	cmd, commandCtx, cancel := newGitCommand(ctx, root, args...)
	defer cancel()
	cmd.Dir, cmd.Stdin = root, patch
	output := &boundedOutput{limit: maxGitDiagnosticBytes}
	cmd.Stdout, cmd.Stderr = output, output
	err := cmd.Run()
	if err != nil {
		return gitCommandError(commandCtx, args, err, output.String())
	}
	return nil
}
