#!/usr/bin/env python3
"""Reduce a captured Codex turn to a fixture that holds no Codex internals.

Usage: sanitize.py <capture dir> <fixture dir>

The capture comes from a real Codex driven by the synthetic model (run.sh), so its conversation is
synthetic. The rollout also holds Codex's own instructions: its base instructions, the developer and
environment items it adds to the model's input, and the skills body of its world state. Those texts are not
ours to commit: each is replaced by a placeholder that names its length, and the structure stays.

capture.json keeps the structure of each request the synthetic model received, with no payload text: how
its instructions compare with the rollout's base instructions, its tools (count, how many have parameters)
and each input item's type, role and the rollout line it equals, so what Codex sent stays checkable from the
fixture alone.
"""
import copy, json, os, sys

src, dst = sys.argv[1], sys.argv[2]
os.makedirs(dst, exist_ok=True)

def placeholder(text):
    return f"[omitted: {len(text.encode())} bytes of Codex's own text]"

def own(item):
    """Whether a response item is Codex's own addition (developer, or a user item not typed by the user)."""
    if item.get("type") != "message" or item.get("role") not in ("developer", "user", "system"):
        return False
    if item.get("role") in ("developer", "system"):
        return True
    meta = (item.get("internal_chat_message_metadata_passthrough") or {}).get("content_item_metadata") or []
    return any((m.get("provenance") or {}).get("type") not in ("user", None) for m in meta)

rollout = [json.loads(l) for l in open(os.path.join(src, "rollout.jsonl"))]
clean = []
for line in rollout:
    line = copy.deepcopy(line)
    p = line["payload"]
    if line["type"] == "session_meta" and isinstance(p.get("base_instructions"), dict):
        p["base_instructions"]["text"] = placeholder(p["base_instructions"].get("text", ""))
    if line["type"] == "response_item" and own(p):
        for c in p.get("content") or []:
            if isinstance(c.get("text"), str):
                c["text"] = placeholder(c["text"])
    if line["type"] == "world_state":
        skills = (p.get("state") or {}).get("host_skills")
        if isinstance(skills, dict) and isinstance(skills.get("body"), str):
            skills["body"] = placeholder(skills["body"])
    clean.append(line)
with open(os.path.join(dst, "rollout.jsonl"), "w") as out:
    for line in clean:
        out.write(json.dumps(line, ensure_ascii=False, separators=(",", ":")) + "\n")

with open(os.path.join(src, "appserver.jsonl")) as f, open(os.path.join(dst, "appserver.jsonl"), "w") as out:
    for line in f:
        out.write(json.dumps(json.loads(line), ensure_ascii=False, separators=(",", ":")) + "\n")

# capture.json
base = next((l["payload"].get("base_instructions") or {}).get("text") for l in rollout if l["type"] == "session_meta")
items = [(i, l["payload"]) for i, l in enumerate(rollout) if l["type"] == "response_item"]

def strip(item):
    x = {k: v for k, v in item.items() if k not in ("internal_chat_message_metadata_passthrough", "status")}
    return x

def rollout_line(item):
    for i, p in items:
        if item.get("id") and p.get("id") == item.get("id") and strip(p) == strip(item):
            return i
    for i, p in items:
        if strip(p) == strip(item):
            return i
    return None

def subsequence(short, long):
    it = iter(long)
    return all(ch in it for ch in short)

def instructions(item):
    """Whether an item is the instructions Codex sends: a developer message whose text is consistent with the
    rollout's base instructions with text removed (every character of it appears there, in order). How Codex
    derives it is not known."""
    texts = [c.get("text", "") for c in item.get("content") or []]
    return (item.get("role") == "developer" and len(texts) == 1 and base is not None
            and len(texts[0]) < len(base) and subsequence(texts[0], base))

capture = {"codex": next((l["payload"].get("cli_version") for l in rollout if l["type"] == "session_meta"), None),
           "requests": []}
for raw in open(os.path.join(src, "requests.jsonl")):
    req = json.loads(raw)
    tools = req.get("tools") or []
    entry = {"instructionsField": bool(req.get("instructions")),
             "tools": {"count": len(tools), "withParameters": sum(1 for t in tools if t.get("parameters"))},
             "include": req.get("include") or [],
             "input": []}
    for it in req.get("input") or []:
        x = {"type": it.get("type")}
        if it.get("role"):
            x["role"] = it["role"]
        line = rollout_line(it)
        if line is not None:
            x["rolloutLine"] = line
        elif instructions(it):
            x["instructions"] = {"consistentWithBaseInstructions": True}
        else:
            x["unexplained"] = True
        entry["input"].append(x)
    capture["requests"].append(entry)
with open(os.path.join(dst, "capture.json"), "w") as f:
    json.dump(capture, f, indent=1)
    f.write("\n")

for name in ("rollout.jsonl", "appserver.jsonl", "capture.json"):
    text = open(os.path.join(dst, name)).read()
    for forbidden in ("sk-synthetic", "<skills_instructions>", "<environment_context>"):
        if forbidden in text:
            raise SystemExit(f"{name} still holds {forbidden!r}")
print("fixture written to", dst)
