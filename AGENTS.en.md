# Repository Working Agreement

**English** | [中文](AGENTS.md)

This repository only implements the LXP `git@v1` Provider. Protocol wire models and Provider interfaces come from `go-sdk` and must not be copied or forked here.

Preserve these invariants when changing behavior:

- Resolve Git revisions to immutable commits before export.
- Use only Git index semantics for `Add` selection.
- An embedded Artifact remains restorable after its original remote is deleted and preserves Git index selection.
- The Production Profile permits embedded only and carries no extra refs, submodules, filters, or escaping symlinks.
- Never execute Provider code carried by an Artifact or record secrets.

Run before committing:

```bash
gofmt -w *.go
go test -race ./...
go vet ./...
git diff --check
```

Behavior changes require tests and synchronized Chinese and English documentation. Use Conventional Commits and preserve author and `Co-authored-by` credit after public collaboration begins.
