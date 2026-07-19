# Spring AI + MCP four-component Harness

**English** | [中文](README.md)

This Harness uses four real upstream repositories at locked revisions. It does not generate a “Spring AI-style” fixture:

```text
publisher/
├── projects/spring-ai-examples/
├── upstream/spring-ai/
├── upstream/mcp-java-sdk/
└── skills/spring-testing-skills/
```

[`repositories.lock`](repositories.lock) records each URL, revision, and materialization path. The primary project, Spring AI integration, MCP Java SDK, and testing Skill pack have independent Git ownership and therefore form four sibling LXP Components.

## Run

Prerequisites are Bash, Git, Go 1.22+, tar, an adjacent `lxp` repository, and network access to GitHub. The first run creates four complete Git mirrors below `${XDG_CACHE_HOME:-$HOME/.cache}/lxp-spring-ai-mcp`. The Spring AI repository and mirrored Artifact are large, so duration and disk use depend on network speed and Git history size.

```bash
./harness/spring-ai-mcp/run.sh
```

Environment variables:

- `LXP_HARNESS_CACHE`: upstream Git mirror cache;
- `LXP_HARNESS_ROOT`: output directory for this run;
- `LXP_HARNESS_PORT`: temporary Git daemon port, default `19418`;
- `LXP_REPOSITORY_ROOT`: path to the `lxp` repository, defaulting to adjacent `../lxp`.

The Harness verifies this sequence:

1. construct four local Git remotes from locked revisions of the real upstreams;
2. create `reference.lxpz` with locators and revisions but no payload objects;
3. import the reference Artifact while its remotes are online;
4. create `mirrored.lxpz` with the same references and embedded fallbacks;
5. remove the publisher and remotes, then verify reference import fails and preserves its `importing` retry state;
6. under the same offline condition, restore all four repositories from the mirrored Artifact payloads;
7. verify every restored `HEAD` exactly matches its locked revision.

## Boundaries

This is a real distribution Harness for the Production `lxp` CLI. It builds the public CLI and completes the journey only through `lxp init/add/export/import`, with no test-only entry point.

Spring AI uses Git LFS. Reference and mirrored Components declare `config.lfs_mode: pointer`; restore disables LFS filters and materializes only the tracked LFS pointer blobs in the Git tree. External LFS objects are not placed in the Artifact and are outside the mirrored fallback. Embedded continues to reject every clean/smudge filter.

`v1alpha1` makes no compatibility promise and only targets trusted Artifacts, locators, and locally installed Providers. The temporary `git://127.0.0.1` locators exist only to demonstrate a controlled reference outage and mirrored fallback; they are not Registry or publication addresses.
