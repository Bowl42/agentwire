#!/bin/sh
# Runs inside the throwaway container: a fresh home, the fake model, one driven prompt and its replay.
set -eu
export HOME=/tmp/home
mkdir -p "$HOME/.gemini/antigravity-cli" /work
cd /work
echo '{"modelProvider":"gemini"}' > "$HOME/.gemini/antigravity-cli/settings.json"
echo '{"modelProvider":"gemini"}' > "$HOME/.gemini/settings.json"
agy --version > /out/version.txt
fakemodel 127.0.0.1:8096 /out/requests.jsonl 2>/out/fakemodel.log &
sleep 1
export GEMINI_API_KEY=fake-not-a-key GOOGLE_GEMINI_BASE_URL=http://127.0.0.1:8096
driver /out 2>/out/driver.log
