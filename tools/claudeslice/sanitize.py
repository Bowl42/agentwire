#!/usr/bin/env python3
"""Reduce a captured Claude Code turn to a fixture that holds no Claude Code internals.

Usage: sanitize.py <capture dir> <fixture dir>

The capture comes from a real Claude Code driven by the synthetic model (run.sh), so its conversation is
synthetic. The transcript also holds Claude Code's own request bodies and system prompt (api-request*
lines, prompt snapshots, tool and skill listings). Those are not ours to commit: such lines are dropped,
and attachment lines keep only their identity and type, so the uuid/parentUuid chain stays whole.
"""
import json, os, sys

src, dst = sys.argv[1], sys.argv[2]
os.makedirs(dst, exist_ok=True)

DROP = {"api-request", "api-request-blob", "api-request-shape", "atis-latch", "tools-used"}
KEEP_ATTACHMENT = {"type", "uuid", "parentUuid", "logicalParentUuid", "isSidechain", "sessionId", "timestamp", "cwd",
                   "version", "userType", "entrypoint"}

with open(os.path.join(src, "transcript.jsonl")) as f, open(os.path.join(dst, "transcript.jsonl"), "w") as out:
    for line in f:
        m = json.loads(line)
        if m.get("type") in DROP:
            continue
        if m.get("type") == "attachment":
            att = m.get("attachment") or {}
            m = {k: v for k, v in m.items() if k in KEEP_ATTACHMENT}
            m["attachment"] = {"type": att.get("type")}
        out.write(json.dumps(m, ensure_ascii=False, separators=(",", ":")) + "\n")

with open(os.path.join(src, "stream.jsonl")) as f, open(os.path.join(dst, "stream.jsonl"), "w") as out:
    for line in f:
        out.write(json.dumps(json.loads(line), ensure_ascii=False, separators=(",", ":")) + "\n")

# capture.json: the structure of each request the synthetic model received, with no payload text. Each block
# names the transcript line it came from (an attachment, a user line, an assistant fragment), so that what
# Claude Code added to the model's input stays checkable from the fixture alone.
lines = [json.loads(l) for l in open(os.path.join(src, "transcript.jsonl"))]
rendered = {}  # rendered text -> attachment line
for m in lines:
    if m.get("type") == "attachment":
        for r in m.get("rendered") or []:
            if isinstance(r, dict) and isinstance(r.get("content"), str):
                rendered[r["content"]] = m

def att(m): return {"attachment": m["uuid"], "attachmentType": m["attachment"]["type"]}

def user_text(t):
    for m in lines:
        if m.get("type") == "user":
            c = m["message"]["content"]
            if c == t or (isinstance(c, list) and any(b.get("type") == "text" and b.get("text") == t for b in c)):
                return {"user": m["uuid"]}
    return None

def fragment(b):
    for m in lines:
        if m.get("type") != "assistant":
            continue
        f = m["message"]["content"][0]
        if f["type"] != b["type"]:
            continue
        same = {"thinking": lambda: f.get("signature") == b.get("signature"),
                "text": lambda: f.get("text") == b.get("text"),
                "tool_use": lambda: f.get("id") == b.get("id")}.get(b["type"], lambda: False)()
        if same:
            return {"assistant": m["uuid"], "apiBlockIndex": m.get("apiBlockIndex")}
    return None

def flat(c):
    if isinstance(c, str):
        return c
    return "".join(x.get("text", "") for x in c if isinstance(x, dict))

def result(b):
    for m in lines:
        if m.get("type") != "user" or not isinstance(m["message"]["content"], list):
            continue
        for r in m["message"]["content"]:
            if r.get("type") == "tool_result" and r.get("tool_use_id") == b.get("tool_use_id"):
                sent, stored = flat(b.get("content", "")), flat(r.get("content", ""))
                if not sent.startswith(stored):
                    return None, []
                rest = sent[len(stored):]
                appended = [att(a) for t, a in rendered.items() if t in rest]
                return {"user": m["uuid"]}, appended
    return None, []

capture = {"claudeCode": next((m["version"] for m in lines if m.get("version")), None), "requests": []}
for raw in open(os.path.join(src, "requests.jsonl")):
    req = json.loads(raw)
    tools = req.get("tools") or []
    out = {"system": {"blocks": len(req.get("system") or [])},
           "tools": {"count": len(tools), "withInputSchema": sum(1 for t in tools if "input_schema" in t)},
           "messages": []}
    for msg in req["messages"]:
        content = msg["content"] if isinstance(msg["content"], list) else [{"type": "text", "text": msg["content"]}]
        blocks = []
        for b in content:
            x = {"type": b["type"]}
            if b["type"] == "text":
                src_ = att(rendered[b["text"]]) if b["text"] in rendered else user_text(b["text"]) or fragment(b)
                if not src_:
                    # Claude Code may add a character around the rendered text (observed: one newline).
                    near = [m for t, m in rendered.items() if t in b["text"] and len(b["text"]) - len(t) <= 2]
                    if len(near) == 1:
                        src_ = dict(att(near[0]), match="contained")
            elif b["type"] == "tool_result":
                src_, appended = result(b)
                x["toolUseId"] = b.get("tool_use_id")
                if appended:
                    x["appended"] = appended
            else:
                src_ = fragment(b)
            x["from"] = src_ if src_ else {"unexplained": True}
            blocks.append(x)
        out["messages"].append({"role": msg["role"], "blocks": blocks})
    capture["requests"].append(out)
with open(os.path.join(dst, "capture.json"), "w") as f:
    json.dump(capture, f, indent=1)
    f.write("\n")

for name in ("stream.jsonl", "transcript.jsonl", "capture.json"):
    text = open(os.path.join(dst, name)).read()
    for forbidden in ("sk-synthetic", "prompt_snapshot\":{", "You are Claude Code"):
        if forbidden in text:
            raise SystemExit(f"{name} still holds {forbidden!r}")
print("fixture written to", dst)
