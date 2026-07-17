# LXP Go Git Provider

**English** | [中文主版本](README.md)

This is the official Go implementation of the Loop Exchange Protocol `git@v1` Provider. It treats a Git repository as one opaque Component root and uses the Git index to select worktree changes for the next Artifact generation.

## Capabilities

- Match an existing repository through `.git` and adopt its repository root
- Resolve a branch, tag, or commit to an immutable revision
- Materialize content with a detached worktree
- Route `lxp add` to the Git index and report native Git status
- Support `embedded` distribution only in the Production Profile
- Restore from a Git bundle limited to history reachable from the current `HEAD`, plus a staged patch, after the original remote is gone
- Preserve Git index selection across Import instead of degrading it into unstaged changes
- Validate the bundle, tree, index, and attributes before checkout, then remove the temporary Artifact remote
- Reject shallow repositories, submodules/gitlinks, escaping symlinks, and clean/smudge filters including Git LFS

The Provider does not recursively interpret LXP markers inside its root and does not serialize local paths, extra branches/tags, or Git-untracked files as portable content. Artifacts remain trusted input; this implementation is not a sandbox for malicious repositories.

## Usage

```go
import gitprovider "github.com/loop-exchange-protocol/go-provider-git"

p := gitprovider.New("/var/lib/lxp")
registry.Register(p)
```

`New` returns a value implementing the Go SDK `Provider`, `Adopter`, and `Tracker` interfaces. The `git` executable is required at runtime.

## Development

```bash
go test -race ./...
go vet ./...
```

This repository was extracted from the protocol incubation repository; see [PROVENANCE.yaml](PROVENANCE.yaml). The protocol and wire format live in [loop-exchange-protocol](https://github.com/loop-exchange-protocol/loop-exchange-protocol).
