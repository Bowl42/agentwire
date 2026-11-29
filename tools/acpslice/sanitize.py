#!/usr/bin/env python3
"""Reduce a captured ACP session to a fixture.

Usage: sanitize.py <capture dir> <fixture dir>

The capture comes from a real ACP agent driven by the synthetic model (run.sh), so its conversation is
synthetic, and the ACP messages carry only what the agent reports; they are kept whole. The requests the
model received hold the agent's own instructions: only their structure reaches capture.json, with no payload
text: for each request, whether it offers tools (auxiliary requests do not), how many system-instruction parts
and tool declarations it carries, each content's role and part kinds, and whether the user's text is the
prompt as sent over ACP or the prompt wrapped in more.
"""
import json, os, sys

src, dst = sys.argv[1], sys.argv[2]
os.makedirs(dst, exist_ok=True)

with open(os.path.join(src, "acp.jsonl")) as f, open(os.path.join(dst, "acp.jsonl"), "w") as out:
    for line in f:
        out.write(json.dumps(json.loads(line), ensure_ascii=False, separators=(",", ":")) + "\n")

prompts = []
for line in open(os.path.join(src, "acp.jsonl")):
    m = json.loads(line)["message"]
    if m.get("method") == "session/prompt":
        prompts += [b.get("text") for b in m["params"]["prompt"] if b.get("type") == "text"]

capture = {"agent": open(os.path.join(src, "version.txt")).read().strip(), "requests": []}
for raw in open(os.path.join(src, "requests.jsonl")):
    rec = json.loads(raw)
    body = rec["body"]
    decls = [f for t in body.get("tools") or [] for f in t.get("functionDeclarations") or []]
    entry = {"tools": len(decls), "toolsWithParameters": sum(1 for f in decls if f.get("parameters") or f.get("parametersJsonSchema")),
             "systemInstructionParts": len((body.get("systemInstruction") or {}).get("parts") or []), "contents": []}
    for c in body.get("contents") or []:
        parts = []
        for p in c.get("parts") or []:
            kind = next((k for k in ("functionCall", "functionResponse", "text") if k in p), "other")
            x = {"kind": kind}
            if kind == "text" and p.get("thought"):
                x["thought"] = True
            if kind == "text" and c.get("role") == "user":
                x["equalsPrompt"] = p["text"] in prompts
                x["containsPrompt"] = any(q and q in p["text"] for q in prompts)
            if kind in ("functionCall", "functionResponse"):
                x["name"] = p[kind].get("name")
            parts.append(x)
        entry["contents"].append({"role": c.get("role"), "parts": parts})
    capture["requests"].append(entry)
with open(os.path.join(dst, "capture.json"), "w") as f:
    json.dump(capture, f, indent=1)
    f.write("\n")

for name in ("acp.jsonl", "capture.json"):
    text = open(os.path.join(dst, name)).read()
    for forbidden in ("fake-not-a-key", "USER_REQUEST", "You are Antigravity"):
        if forbidden in text:
            raise SystemExit(f"{name} still holds {forbidden!r}")
print("fixture written to", dst)
