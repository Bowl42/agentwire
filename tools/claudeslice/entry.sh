#!/bin/sh
# Runs inside the throwaway container: a fresh home, the fake model, one driven turn.
set -eu
export HOME=/tmp/home
mkdir -p "$HOME" /work
cd /work
fakemodel 127.0.0.1:8099 /out/requests.jsonl 2>/out/fakemodel.log &
sleep 1
export ANTHROPIC_BASE_URL=http://127.0.0.1:8099
export ANTHROPIC_API_KEY=sk-synthetic-not-a-key
export CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1 DISABLE_TELEMETRY=1 DISABLE_AUTOUPDATER=1 DISABLE_ERROR_REPORTING=1
driver /out 2>/out/driver.log
