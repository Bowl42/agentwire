#!/usr/bin/env python3
"""Reduce a captured pi session to a fixture that holds no pi internals.

Usage: sanitize.py <capture dir> <fixture dir>

The capture comes from a real pi driven by the synthetic model (run.sh), so its conversation is synthetic.
pi's system messages hold pi's own prompt (content, sections) and tool definitions (descriptions,
parameter schemas). Those are not ours to commit: wherever a system message appears, in the RPC records and
in the session file, each such text is replaced by a placeholder that names its length.

capture.json keeps the structure of each request the synthetic model received, with no payload text: whether
its system prompt is the session's system message rendered as pi renders it, whether its tools are the
system message's toolsAdded, and each message block's role, type and the session entry it came from (or the
context edit whose replacement it carries).
"""
import copy, json, os, sys

src, dst = sys.argv[1], sys.argv[2]
os.makedirs(dst, exist_ok=True)

def placeholder(text):
    return f"[omitted: {len(text.encode())} bytes of pi's own text]"

def scrub(v):
    """Replace pi's own texts in every system message inside v."""
    if isinstance(v, list):
        return [scrub(x) for x in v]
    if not isinstance(v, dict):
        return v
    v = {k: scrub(x) for k, x in v.items()}
    if v.get("role") == "system":
        if isinstance(v.get("content"), str) and v["content"]:
            v["content"] = placeholder(v["content"])
        if isinstance(v.get("sections"), dict):
            v["sections"] = {k: (placeholder(x) if isinstance(x, str) else x) for k, x in v["sections"].items()}
        for t in v.get("toolsAdded") or []:
            if isinstance(t.get("description"), str):
                t["description"] = placeholder(t["description"])
            if "parameters" in t:
                t["parameters"] = {"type": "object", "description": placeholder(json.dumps(t["parameters"]))}
    return v

for name in ("rpc.jsonl", "session.jsonl"):
    with open(os.path.join(src, name)) as f, open(os.path.join(dst, name), "w") as out:
        for line in f:
            out.write(json.dumps(scrub(json.loads(line)), ensure_ascii=False, separators=(",", ":")) + "\n")

# capture.json
session = [json.loads(l) for l in open(os.path.join(src, "session.jsonl"))]
messages = [e for e in session if e.get("type") == "message"]
edits = [e for e in session if e.get("type") == "context_edit"]
system = [e["message"] for e in messages if e["message"].get("role") == "system"]

def rendered(m):
    content = m.get("content")
    if isinstance(content, list):
        content = "".join(c.get("text", "") for c in content)
    parts = [content] if content else []
    parts += [x for x in (m.get("sections") or {}).values() if isinstance(x, str)]
    return "\n\n".join(parts)

def texts(content):
    if isinstance(content, str):
        return [content]
    return [c.get("text") for c in content if isinstance(c, dict)]

def source(role, block):
    t = block.get("type")
    for e in messages:
        m = e["message"]
        if role == "user" and t == "text" and m.get("role") == "user" and block.get("text") in texts(m.get("content")):
            return {"entry": e["id"]}
        if role == "assistant" and m.get("role") == "assistant":
            for c in m.get("content") or []:
                if (t == "thinking" and c.get("type") == "thinking" and c.get("thinkingSignature") == block.get("signature")) \
                        or (t == "text" and c.get("type") == "text" and c.get("text") == block.get("text")) \
                        or (t == "tool_use" and c.get("type") == "toolCall" and c.get("id") == block.get("id")):
                    return {"entry": e["id"]}
        if t == "tool_result" and m.get("role") == "toolResult" and m.get("toolCallId") == block.get("tool_use_id"):
            sent = texts(block.get("content")) if not isinstance(block.get("content"), str) else [block["content"]]
            for ed in edits:
                if ed.get("targetId") == e["id"] and texts((ed.get("replacement") or {}).get("content") or []) == sent:
                    return {"entry": e["id"], "contextEdit": ed["id"]}
            if texts(m.get("content")) == sent:
                return {"entry": e["id"]}
    return {"unexplained": True}

capture = {"requests": []}
for raw in open(os.path.join(src, "requests.jsonl")):
    req = json.loads(raw)
    sent_system = "".join(b.get("text", "") for b in req.get("system") or [])
    added = [t for m in system for t in (m.get("toolsAdded") or [])]
    tools = req.get("tools") or []
    same_tools = len(tools) == len(added) and all(
        t.get("name") == a.get("name") and t.get("description") == a.get("description")
        and t.get("input_schema") == a.get("parameters") for t, a in zip(tools, added))
    entry = {"system": {"blocks": len(req.get("system") or []),
                        "equalsSystemMessage": bool(system) and sent_system == rendered(system[0])},
             "tools": {"count": len(tools), "equalToolsAdded": same_tools},
             "messages": []}
    for m in req.get("messages") or []:
        content = m["content"] if isinstance(m["content"], list) else [{"type": "text", "text": m["content"]}]
        entry["messages"].append({"role": m["role"],
                                  "blocks": [dict({"type": b.get("type")}, **source(m["role"], b)) for b in content]})
    capture["requests"].append(entry)
with open(os.path.join(dst, "capture.json"), "w") as f:
    json.dump(capture, f, indent=1)
    f.write("\n")

for name in ("rpc.jsonl", "session.jsonl", "capture.json"):
    text = open(os.path.join(dst, name)).read()
    for forbidden in ("sk-synthetic", "You are a coding assistant running inside pi", "<rules>"):
        if forbidden in text:
            raise SystemExit(f"{name} still holds {forbidden!r}")
print("fixture written to", dst)
