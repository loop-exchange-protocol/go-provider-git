# LXP Go Git Provider

**English** | [中文主版本](README.md)

This is the official Go implementation of the Loop Exchange Protocol `git@v1` Provider. It treats a Git repository as one opaque Component root and uses the Git index to select worktree changes for the next Artifact generation.

## Capabilities

- Match an existing repository through `.git` and adopt its repository root
- Resolve a branch, tag, or commit to an immutable revision
- Materialize content with a detached worktree
- Route `lxp add` to the Git index and report native Git status
- Support `embedded` only in the Production Profile, while the Go Provider API also implements experimental `reference` and `mirrored` distributions
- Restore from a Git bundle limited to history reachable from the current `HEAD`, plus a staged patch, after the original remote is gone
- Use a credential-free network locator and full commit ID for `reference`; try that reference first for `mirrored`, then restore an embedded fallback at the same revision
- Require the index to match `HEAD` for `reference` and `mirrored`; commit staged selection or use embedded instead
- Preserve Git index selection across Import instead of degrading it into unstaged changes
- Validate the bundle, tree, index, and attributes before checkout, then remove the temporary Artifact remote
- Reject shallow repositories, submodules/gitlinks, escaping symlinks, and every undeclared clean/smudge filter
- Allow experimental modes to declare `lfs_mode: pointer`; restore materializes LFS pointer blobs without running LFS filters, and external LFS objects remain outside the fallback

The Provider does not recursively interpret LXP markers inside its root and does not serialize local paths, extra branches/tags, or Git-untracked files as portable content. Artifacts remain trusted input; this implementation is not a sandbox for malicious repositories.

## Usage

```go
import gitprovider "github.com/loop-exchange-protocol/go-provider-git"

p := gitprovider.New("/var/lib/lxp")
registry.Register(p)
```

`New` returns a value implementing the Go SDK `Provider`, `Adopter`, and `Tracker` interfaces. The `git` executable is required at runtime.

See the [Spring AI + MCP Harness](harness/spring-ai-mcp/README.en.md) for a four-Component journey using the real Spring AI, MCP Java SDK, and Spring Testing Skills repositories. The Harness uses the Go Engine API to test online reference restore, offline reference failure, and offline mirrored fallback. It does not expand the Production CLI surface.

## Development

```bash
go test -race ./...
go vet ./...
```

This repository was extracted from the protocol incubation repository; see [PROVENANCE.yaml](PROVENANCE.yaml). The protocol and wire format live in [loop-exchange-protocol](https://github.com/loop-exchange-protocol/loop-exchange-protocol).
