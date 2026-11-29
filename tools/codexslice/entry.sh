#!/bin/sh
# Runs inside the throwaway container: a fresh Codex home, the fake model, one driven turn.
set -eu
export HOME=/tmp/home CODEX_HOME=/tmp/home/.codex
mkdir -p "$CODEX_HOME" /work
cd /work
cat > "$CODEX_HOME/config.toml" <<'TOML'
model = "slice-model"
model_provider = "slice"

[model_providers.slice]
name = "slice"
base_url = "http://127.0.0.1:8098/v1"
wire_api = "responses"
env_key = "SLICE_API_KEY"
request_max_retries = 0
stream_max_retries = 0
TOML
fakemodel 127.0.0.1:8098 /out/requests.jsonl 2>/out/fakemodel.log &
sleep 1
export SLICE_API_KEY=sk-synthetic-not-a-key
driver /out 2>/out/driver.log
