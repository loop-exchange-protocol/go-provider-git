# Repository Working Agreement

**English** | [中文](AGENTS.md)

This repository only implements the LXP `loop.exchange:git:v1` Provider. Protocol wire models and Provider interfaces come from `lxp` and must not be copied or forked here.

Preserve these invariants when changing behavior:

- Resolve Git revisions to immutable commits before export.
- Use only Git index semantics for `Add` selection.
- An embedded Artifact remains restorable after its original remote is deleted and preserves Git index selection.
- The Production Profile supports reference, embedded, and mirrored. During `lxp add`, every missing submodule is initialized at its gitlink-locked revision and recursively registered as an independent nested Component, but an initialized submodule is never advanced to a newer remote revision. Import and discovery use idempotent `git submodule init` to keep the parent native config consistent with a restored child, without fetching or checking out content. Parent bundles carry no child objects, Export verifies gitlink/child revision, failed safe initialization and unregistered submodules fail, and only declared LFS pointer mode may accept a filter attribute.
- Never execute Provider code carried by an Artifact or record secrets. The independent `lxp-provider-git` executable activates only through the stdin/stdout NDJSON Helper protocol, exactly verifies contract/implementation, inherits request deadlines, and reserves stdout for protocol messages.
- Every Git child process inherits the caller Context and uses a finite default timeout when no deadline exists. Terminal/askpass credential prompts are disabled and diagnostic output is bounded.
- Embedded staged-patch Export and Import share the same 256 MiB limit; the Provider cannot produce an Artifact it cannot restore.
- `Validate` never writes Component content. `Apply` is idempotent and retryable, cleans or rebuilds only its owned root, and never depends on Core rollback.
- `Contract()` and `Implementation()` return `loop.exchange:git:v1` and the exact package coordinate of the current release, respectively, so EngineConfig can verify its binding.

Run before committing:

```bash
gofmt -w *.go cmd/lxp-provider-git/*.go
go test -race ./...
go vet ./...
git diff --check
```

Behavior changes require tests and synchronized Chinese and English documentation. Use Conventional Commits and preserve author and `Co-authored-by` credit after public collaboration begins.
