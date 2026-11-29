#!/bin/sh
# Runs inside the throwaway container: a fresh pi home, the fake model, one driven prompt.
set -eu
export HOME=/tmp/home PI_OFFLINE=1
mkdir -p "$HOME/.pi/agent/extensions" /work
cd /work
cp /opt/slice/slice.ts "$HOME/.pi/agent/extensions/slice.ts"
cat > "$HOME/.pi/agent/models.json" <<'JSON'
{"providers": {"slice": {"name": "slice", "baseUrl": "http://127.0.0.1:8097", "api": "anthropic-messages",
  "apiKey": "sk-synthetic-not-a-key",
  "models": [{"id": "slice-model", "reasoning": true, "contextWindow": 200000, "maxTokens": 8192,
    "cost": {"input": 3, "output": 15, "cacheRead": 0.3, "cacheWrite": 3.75}}]}}}
JSON
fakemodel 127.0.0.1:8097 /out/requests.jsonl 2>/out/fakemodel.log &
sleep 1
driver /out 2>/out/driver.log
