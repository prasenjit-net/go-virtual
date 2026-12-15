#!/usr/bin/env bash
# Runs the MCP eval tasks through Claude Code against a fresh memory-storage
# go-virtual for each task, then checks the outcome with real requests.
# Usage: test/mcp-evals/run.sh [task ...]   (default: every task)
# Needs: go, curl, and the claude CLI logged in. Not run in CI.
set -euo pipefail

repo="$(cd "$(dirname "$0")/../.." && pwd)"
work="$(mktemp -d)"
port="${MCP_EVALS_PORT:-18190}"
server="http://127.0.0.1:${port}"
token="eval-$(date +%s)-$RANDOM"
export MCP_EVALS_DIR="$repo/test/mcp-evals"

echo "building into $work"
(cd "$repo" && go build -o "$work/go-virtual" ./cmd/server && go build -o "$work/evals" ./test/mcp-evals)

"$work/evals" backend 127.0.0.1:19099 &
backend=$!
pid=""
cleanup() {
  [[ -n "$pid" ]] && kill "$pid" 2>/dev/null || true
  kill "$backend" 2>/dev/null || true
}
trap cleanup EXIT

cat >"$work/mcp.json" <<JSON
{"mcpServers": {"go-virtual": {"type": "http", "url": "$server/_mcp",
  "headers": {"Authorization": "Bearer $token"}}}}
JSON

if [[ $# -gt 0 ]]; then
  tasks="$*"
else
  tasks="$("$work/evals" list | tr '\n' ' ')"
fi

total=0; passed=0; failed=""
for task in $tasks; do
  total=$((total + 1))
  echo "=== $task"
  mkdir -p "$work/$task"
  (cd "$work/$task" && GOVIRTUAL_STORAGE_TYPE=memory GOVIRTUAL_SERVER_PORT="$port" \
    GOVIRTUAL_MCP_ENABLED=true GOVIRTUAL_MCP_TOKEN="$token" GOVIRTUAL_MCP_ALLOW_PROXY_REQUESTS=true \
    exec "$work/go-virtual" serve >server.log 2>&1) &
  pid=$!
  for _ in $(seq 50); do curl -sf "$server/_api/health" >/dev/null && break; sleep 0.2; done

  "$work/evals" setup "$task" -server "$server"
  claude -p "$("$work/evals" prompt "$task")" \
    --mcp-config "$work/mcp.json" --strict-mcp-config \
    --allowedTools "mcp__go-virtual" >"$work/$task/agent.txt" 2>&1 || true

  if "$work/evals" check "$task" -server "$server"; then
    passed=$((passed + 1))
  else
    failed="$failed $task"
    echo "   agent transcript: $work/$task/agent.txt"
  fi
  kill "$pid"; wait "$pid" 2>/dev/null || true; pid=""
done

echo
echo "passed $passed of $total"
if [[ -n "$failed" ]]; then
  echo "failed:$failed"
  exit 1
fi
