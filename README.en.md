# LXP Git Provider

**English** | [中文主版本](README.md)

[![CI](https://github.com/loop-exchange-protocol/provider-git/actions/workflows/ci.yml/badge.svg)](https://github.com/loop-exchange-protocol/provider-git/actions/workflows/ci.yml)

This is the official implementation of the Loop Exchange Protocol global contract `loop.exchange:git:v1`, currently written in Go, with implementation-package coordinate `loop.exchange:provider-git:0.1.0-alpha.4`. Every Git repository is an independent Component whose index selects worktree changes for the next Artifact generation; `lxp add` initializes missing submodules and recursively registers them as nested Git Components.

## Capabilities

- Match an existing repository through `.git` and adopt its repository root
- Lock the current `HEAD` to an immutable revision before Export
- Use side-effect-free `Validate` for declarations, payloads, and child boundaries, then reconcile the target root through idempotent staged `Apply`
- Route `lxp add` to the Git index and report native Git status
- Discover submodules from gitlinks; initialize a missing worktree at its gitlink-locked revision; repair parent native config for an already restored child through idempotent `git submodule init` without fetching or checking out content; route child paths to the child index and synchronize the parent gitlink when selecting a child root
- Fully support `reference`, `embedded`, and `mirrored` through the Production Profile and public CLI
- Restore from a Git bundle limited to history reachable from the current `HEAD`, plus a staged patch, after the original remote is gone
- Use a credential-free network locator and full commit ID for `reference`; try that reference first for `mirrored`, then restore an embedded fallback at the same revision
- Require the index to match `HEAD` for `reference` and `mirrored`; commit staged selection or use embedded instead
- Preserve Git index selection across Import instead of degrading it into unstaged changes
- Validate the bundle, tree, index, and attributes before checkout, then remove the temporary Artifact remote
- Exchange child locators, revisions, and payloads independently; parent bundles contain no child objects, and Export strictly validates selected gitlinks against child locked revisions
- Reject shallow repositories, submodules that cannot be initialized safely or remain unregistered, gitlink-revision mismatch, cross-symlink nested roots, escaping symlinks, and every undeclared clean/smudge filter
- Allow reference/mirrored to declare `lfs_mode: pointer`; restore materializes LFS pointer blobs without running LFS filters, and external LFS objects remain outside the fallback
- Make every Git child process inherit its Context, apply a five-minute default timeout when the caller has no deadline, and disable terminal, askpass, and Git Credential Manager interactive prompts
- Enforce the same 256 MiB embedded staged-patch limit at Export and Import; an oversized Export fails before publishing an unrestorable Artifact

The Provider does not recursively interpret arbitrary LXP markers inside its root. It interprets only native Git gitlinks and returns each child root to Core for registration. Automatic initialization checks out only the commit locked by the gitlink, proceeds one child at a time, and never advances an initialized submodule to a newer remote revision. Import initializes parent submodule config before restoring child content, and discovery repairs missing config for an existing child; neither implicitly fetches or checks out content. Symlink or non-empty target collisions fail. The Provider does not serialize local paths, extra branches/tags, or Git-untracked files as portable content. Artifacts remain trusted input; this implementation is not a sandbox for malicious repositories.

## Usage

```go
import gitprovider "github.com/loop-exchange-protocol/provider-git"

p := gitprovider.New("/var/lib/lxp")
registry.Register(p)
```

`New` returns a value implementing the `Provider`, `Adopter`, `Tracker`, `NestedDiscoverer`, and `BoundaryTracker` interfaces from the `lxp` reference implementation. The `git` executable is required at runtime. Network authentication must already be available through a non-interactive credential helper or SSH agent; the Provider never opens a credential prompt.

The same implementation also runs as an independent language-neutral Helper:

```bash
go install ./cmd/lxp-provider-git
```

```yaml
implementation:
  source: helper
  package:
    namespace: loop.exchange
    name: provider-git
    version: 0.1.0-alpha.4
  command: [lxp-provider-git]
```

The Helper performs an exact NDJSON handshake over stdin/stdout, inherits each request deadline, and exits when the Engine command ends. It executes the same Provider code as the builtin path. An Artifact carries no executable, command, or installation authority. OCI Extension Package resolution remains local EngineConfig trust policy and does not change the Git contract.

See the [Spring AI + MCP Harness](harness/spring-ai-mcp/README.en.md) for a four-Component journey using the real Spring AI, MCP Java SDK, and Spring Testing Skills repositories. The Harness directly uses the public `lxp` CLI to test online reference restore, offline reference failure, and offline mirrored fallback.

A separate CLI integration test uses parent, child, and grandchild Git remotes to cover automatic recursive submodule initialization from a plain parent clone, reference, embedded, mirrored, offline fallback, a child commit, and staged parent-gitlink selection.

## Development

```bash
go test -race ./...
go vet ./...
go build ./cmd/lxp-provider-git
```

This repository was extracted from the protocol incubation repository; see [PROVENANCE.yaml](PROVENANCE.yaml). The protocol and wire format live in [loop-exchange-protocol](https://github.com/loop-exchange-protocol/loop-exchange-protocol).
