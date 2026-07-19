#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
REPO_ROOT=$(cd -- "$SCRIPT_DIR/../.." && pwd)
LXP_ROOT=${LXP_REPOSITORY_ROOT:-"$REPO_ROOT/../lxp"}
LOCK_FILE="$SCRIPT_DIR/repositories.lock"
CACHE_ROOT=${LXP_HARNESS_CACHE:-"${XDG_CACHE_HOME:-$HOME/.cache}/lxp-spring-ai-mcp"}
RUN_ROOT=${LXP_HARNESS_ROOT:-$(mktemp -d "${TMPDIR:-/tmp}/lxp-spring-ai-mcp.XXXXXX")}
PORT=${LXP_HARNESS_PORT:-19418}
REMOTES="$RUN_ROOT/remotes"
WORKSPACE="$RUN_ROOT/publisher"
ARTIFACTS="$RUN_ROOT/artifacts"
REFERENCE_IMPORT="$RUN_ROOT/reference-online"
REFERENCE_OFFLINE="$RUN_ROOT/reference-offline"
MIRRORED_IMPORT="$RUN_ROOT/mirrored-offline"
LXP_BIN="$RUN_ROOT/bin/lxp"
DAEMON_PID=""

cleanup() {
  if [[ -n "$DAEMON_PID" ]] && kill -0 "$DAEMON_PID" 2>/dev/null; then
    kill "$DAEMON_PID" 2>/dev/null || true
    wait "$DAEMON_PID" 2>/dev/null || true
  fi
}
trap cleanup EXIT

for command in git go tar; do
  command -v "$command" >/dev/null || {
    echo "missing required executable: $command" >&2
    exit 1
  }
done

[[ -f "$LXP_ROOT/cmd/lxp/go.mod" ]] || {
  echo "lxp repository not found at $LXP_ROOT; set LXP_REPOSITORY_ROOT" >&2
  exit 1
}

mkdir -p "$CACHE_ROOT" "$REMOTES" "$WORKSPACE" "$ARTIFACTS" "$(dirname -- "$LXP_BIN")"

while IFS='|' read -r name upstream revision component_path; do
  [[ -z "$name" || "$name" == \#* ]] && continue
  cache="$CACHE_ROOT/$name.git"
  remote="$REMOTES/$name.git"
  if [[ ! -d "$cache" ]]; then
    git clone --mirror "$upstream" "$cache"
  else
    git --git-dir="$cache" fetch --prune origin '+refs/heads/*:refs/heads/*' '+refs/tags/*:refs/tags/*'
  fi
  git --git-dir="$cache" cat-file -e "$revision^{commit}"
  git clone --bare --shared "$cache" "$remote"
  git --git-dir="$remote" update-ref refs/heads/lxp-harness "$revision"
  git --git-dir="$remote" symbolic-ref HEAD refs/heads/lxp-harness
done < "$LOCK_FILE"

git daemon --reuseaddr --export-all --base-path="$REMOTES" --listen=127.0.0.1 --port="$PORT" "$REMOTES" &
DAEMON_PID=$!

probe="git://127.0.0.1:$PORT/spring-ai-examples.git"
for ((attempt = 0; attempt < 100; attempt++)); do
  if git ls-remote "$probe" >/dev/null 2>&1; then
    break
  fi
  if ! kill -0 "$DAEMON_PID" 2>/dev/null; then
    echo "git daemon exited before becoming ready" >&2
    exit 1
  fi
  sleep 0.05
done
git ls-remote "$probe" >/dev/null

component_args=()
while IFS='|' read -r name upstream revision component_path; do
  [[ -z "$name" || "$name" == \#* ]] && continue
  target="$WORKSPACE/$component_path"
  mkdir -p "$(dirname -- "$target")"
  GIT_LFS_SKIP_SMUDGE=1 git clone "git://127.0.0.1:$PORT/$name.git" "$target"
  GIT_LFS_SKIP_SMUDGE=1 git -C "$target" checkout --detach "$revision"
  actual=$(git -C "$target" rev-parse HEAD)
  [[ "$actual" == "$revision" ]] || {
    echo "$name resolved to $actual, expected $revision" >&2
    exit 1
  }
  component_args+=("$component_path")
done < "$LOCK_FILE"

(cd "$LXP_ROOT/cmd/lxp" && go build -o "$LXP_BIN" .)
"$LXP_BIN" init "$WORKSPACE"
(cd "$WORKSPACE" && "$LXP_BIN" add "${component_args[@]}")

REFERENCE_ARTIFACT="$ARTIFACTS/reference.lxpz"
MIRRORED_ARTIFACT="$ARTIFACTS/mirrored.lxpz"
(cd "$WORKSPACE" && "$LXP_BIN" export --distribution reference "$REFERENCE_ARTIFACT")
(cd "$WORKSPACE" && "$LXP_BIN" export --distribution mirrored "$MIRRORED_ARTIFACT")

if tar -tzf "$REFERENCE_ARTIFACT" | grep '^objects/sha256/' >/dev/null; then
  echo "reference Artifact unexpectedly contains payload objects" >&2
  exit 1
fi
tar -tzf "$MIRRORED_ARTIFACT" | grep '^objects/sha256/' >/dev/null || {
  echo "mirrored Artifact is missing fallback payload objects" >&2
  exit 1
}

"$LXP_BIN" import "$REFERENCE_ARTIFACT" "$REFERENCE_IMPORT"

kill "$DAEMON_PID"
wait "$DAEMON_PID" 2>/dev/null || true
DAEMON_PID=""
rm -rf "$WORKSPACE" "$REMOTES"

if "$LXP_BIN" import "$REFERENCE_ARTIFACT" "$REFERENCE_OFFLINE"; then
  echo "reference import unexpectedly succeeded after its remote was removed" >&2
  exit 1
fi
RETRY_MANIFEST="$REFERENCE_OFFLINE/.lxp/sessions/work/manifest.yaml"
[[ -f "$RETRY_MANIFEST" ]] || {
  echo "failed reference import did not preserve retry state" >&2
  exit 1
}
grep -q 'import_state: importing' "$RETRY_MANIFEST" || {
  echo "failed reference import did not remain importing" >&2
  exit 1
}

"$LXP_BIN" import "$MIRRORED_ARTIFACT" "$MIRRORED_IMPORT"

while IFS='|' read -r name upstream revision component_path; do
  [[ -z "$name" || "$name" == \#* ]] && continue
  for imported in "$REFERENCE_IMPORT" "$MIRRORED_IMPORT"; do
    actual=$(git -C "$imported/$component_path" rev-parse HEAD)
    [[ "$actual" == "$revision" ]] || {
      echo "$imported/$component_path restored $actual, expected $revision" >&2
      exit 1
    }
  done
done < "$LOCK_FILE"

echo "Harness passed"
echo "run_root: $RUN_ROOT"
echo "reference_online: $REFERENCE_IMPORT"
echo "mirrored_offline: $MIRRORED_IMPORT"
