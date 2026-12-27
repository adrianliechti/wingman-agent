#!/usr/bin/env bash
set -euo pipefail

# Pin the experimental suite so CI and local results use the same requirements.
revision=9ac481c8f418471fe53cc3305990cba219f8345c
schema_revision=507bb6e52d209f2e923ac27493478d4661b2fb1b
root=$(cd "$(dirname "$0")/.." && pwd)
live=false
upstream=false
while [[ ${1:-} == --* ]]; do
  case "$1" in
    --live) live=true ;;
    --upstream) upstream=true ;;
    --help) echo "Usage: $0 [--live] [--upstream] [claude|codex|pi|server ...]"; exit 0 ;;
    *) echo "Unknown option: $1" >&2; exit 2 ;;
  esac
  shift
done
build_dir=$(mktemp -d "${TMPDIR:-/tmp}/wingman-acp-tck.XXXXXX")
trap 'rm -rf "$build_dir"' EXIT
reports=${ACP_TCK_REPORT_DIR:-$(mktemp -d "${TMPDIR:-/tmp}/wingman-acp-reports.XXXXXX")}
mkdir -p "$reports" "$build_dir/workspace"
reports=$(cd "$reports" && pwd)
tck=${ACP_TCK_DIR:-$build_dir/tck}
if [[ -z ${ACP_TCK_DIR:-} ]]; then
  mkdir -p "$tck"
  curl --retry 3 -fLsS "https://codeload.github.com/agentclientprotocol/acp-tck/tar.gz/$revision" -o "$build_dir/tck.tar.gz"
  tar -xzf "$build_dir/tck.tar.gz" -C "$tck" --strip-components=1
  # The pinned TCK ships beta.7. Follow its schema/VENDORED.md refresh
  # instructions in the temporary checkout only. Keep every test and rule
  # intact, including the independent check of the hand-maintained enum.
  if ! $upstream; then
    echo "Testing ACP TCK $revision with v2 schema $schema_revision"
    protocol="$tck/src/tck/v2"
    for file in schema.unstable.json meta.unstable.json; do
      curl --retry 3 -fLsS "https://raw.githubusercontent.com/agentclientprotocol/agent-client-protocol/$schema_revision/schema/v2/$file" -o "$protocol/schema/$file"
    done
    sed -e "s/^SCHEMA_REVISION = .*/SCHEMA_REVISION = \"$schema_revision\"/" \
        -e '/^        "usage_update",$/a\
        "token_usage",
' "$protocol/protocol.py" > "$build_dir/protocol.py"
    mv "$build_dir/protocol.py" "$protocol/protocol.py"
    (cd "$tck" && uv run --locked --group dev pytest -q -n 0 tests/v2/test_validation.py tests/v2/test_registry.py)
  fi
fi

cd "$root"
if [[ $# -eq 0 ]]; then
  set -- claude codex pi server
fi
timeout=10
test_timeout=45
cancel_prompt=ACP_CONTRACT_CANCEL
if $live; then
  go build -o "$build_dir/wingman" ./cmd/wingman
  timeout=90
  test_timeout=300
  cancel_prompt='Use a shell tool to sleep for 30 seconds, then reply DONE.'
fi
status=0
for bridge in "$@"; do
  case "$bridge" in
    claude|codex|pi|server) ;;
    *) echo "Unknown bridge: $bridge" >&2; exit 2 ;;
  esac
  tck_args=(--agent-cwd "$build_dir/workspace")
  if $live; then
    if [[ $bridge == server ]]; then
      command=("$build_dir/wingman" acp)
    else
      command=("$build_dir/wingman" acp "$bridge" --backend "${ACP_TCK_BACKEND:-native}")
    fi
  else
    go test -c -o "$build_dir/$bridge.test" "./pkg/acp/$bridge"
    command=("$build_dir/$bridge.test" '-test.run=^TestACPTCK$')
    tck_args+=(--agent-env ACP_TCK_AGENT=1)
  fi
  uv run --project "$tck" --locked acp-tck \
    --protocol-version 2 \
    "${tck_args[@]}" \
    --cancel-prompt "$cancel_prompt" \
    --timeout "$timeout" --test-timeout "$test_timeout" \
    --report-json "$reports/$bridge-v2.json" \
    -- "${command[@]}" >"$reports/$bridge-v2.log" 2>&1 || status=1
  echo "Finished $bridge ACP v2; report: $reports/$bridge-v2.json"
done
echo "ACP TCK reports: $reports"
exit "$status"
