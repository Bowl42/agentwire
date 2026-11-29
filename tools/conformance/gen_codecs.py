#!/usr/bin/env python3
"""Write the synthetic codec vectors (conformance/codecs/<codec>/).

Usage: gen_codecs.py conformance/codecs. Change the vectors here, not by hand.
"""
import json, os, sys

out = sys.argv[1]

def notify(update, session="sess_1"):
    return {"jsonrpc": "2.0", "method": "session/update", "params": {"sessionId": session, "update": update}}
def chunk(kind, content, mid=None, **k):
    u = {"sessionUpdate": kind, "content": content, **k}
    if mid is not None:
        u["messageId"] = mid
    return notify(u)
def text(s, **k): return {"type": "text", "text": s, **k}

acp = {}
long_id = "msg_" + "x" * 296  # 300 bytes: over the 200-byte n: bound, within the 1279-byte native bound
acp["long-message-id"] = {
    "description": "A messageId too long for n: becomes a derived id with native.id kept, and is written back as itself.",
    "spec": ["neutral.md §2.3", "codecs.md §2.3"],
    "in": [chunk("agent_message_chunk", text("Hel"), long_id), chunk("agent_message_chunk", text("lo"), long_id)],
    "expectLog": {"entities": {"message": {"idPrefix": "d:", "nativeId": long_id}}}}
acp["message-without-id"] = {
    "description": "Chunks without messageId get a derived id marked idAbsent, and are written back without one.",
    "spec": ["neutral.md §2.3", "codecs.md §2.1", "codecs.md §2.3"],
    "in": [chunk("agent_message_chunk", text("a")), chunk("agent_message_chunk", text("b"))],
    "expectLog": {"entities": {"message": {"idPrefix": "d:", "nativeIdAbsent": True}}}}
acp["resource-link-annotations"] = {
    "description": "A resource link keeps its annotations, including a fractional priority, through the round trip.",
    "spec": ["neutral.md §6.1"],
    "in": [chunk("user_message_chunk", {"type": "resource_link", "uri": "file:///w/a.txt", "name": "a.txt",
                                         "title": "A", "mimeType": "text/plain", "size": 12,
                                         "annotations": {"audience": ["user"], "priority": 0.5}}, "m1")]}
acp["embedded-text-vs-blob"] = {
    "description": "An embedded text resource and a blob resource with identical bytes keep their own forms.",
    "spec": ["neutral.md §6.1"],
    "in": [chunk("user_message_chunk", {"type": "resource", "resource": {"uri": "file:///w/a.txt", "mimeType": "text/plain", "text": "hi"}}, "m1"),
           chunk("user_message_chunk", {"type": "resource", "resource": {"uri": "file:///w/a.txt", "mimeType": "text/plain", "blob": "aGk="}}, "m1")]}
acp["nested-extras"] = {
    "description": "_meta at every level (the update, a content block, its annotations) comes back in place, nested values intact.",
    "spec": ["neutral.md §19", "codecs.md §2.3"],
    "in": [chunk("agent_message_chunk", text("x", annotations={"priority": 1, "_meta": {"io.example/a": {"b": [1, {"c": None}]}}},
                                              _meta={"io.example/block": {"deep": {"er": True}}}),
                 "m1", _meta={"io.example/update": {"k": "v"}})]}
acp["chunk-boundaries"] = {
    "description": "Three text chunks of one message stay three chunks: ACP gives no evidence of continuation.",
    "spec": ["neutral.md §6.1", "codecs.md §2.2"],
    "in": [chunk("agent_message_chunk", text(s), "m1") for s in ("a", "b", "c")],
    "expectLog": {"entities": {"message": {"contentEntries": 3}}}}

acp["thought-chunk"] = {
    "description": "A thought chunk's text becomes a reasoning Part and comes back as a text block of a thought chunk.",
    "spec": ["neutral.md §6.1", "codecs.md §2.2"],
    "in": [chunk("agent_thought_chunk", text("thinking"), "t1")]}
acp["image-with-uri"] = {
    "description": "An image block keeps its data, MIME type and uri through the round trip.",
    "spec": ["neutral.md §6.1"],
    "in": [chunk("user_message_chunk", {"type": "image", "data": "iVBORw0KGgo=", "mimeType": "image/png",
                                         "uri": "file:///w/i.png"}, "m1")]}
acp["unmapped-updates"] = {
    "description": "A session update this codec does not know is kept whole as a raw update and written back unchanged.",
    "spec": ["neutral.md §15", "codecs.md §2.3"],
    "in": [notify({"sessionUpdate": "future_update", "anything": {"n": 1}}),
           chunk("agent_message_chunk", text("done"), "m1")]}

# ---- the full exchange: both sides (codecs.md §2.2)
def client(m): return {"from": "client", "message": m}
def agent(m): return {"from": "agent", "message": m}
def req(id_, method, params): return {"jsonrpc": "2.0", "id": id_, "method": method, "params": params}
def res(id_, result): return {"jsonrpc": "2.0", "id": id_, "result": result}
def prompt_req(id_, blocks, mid="u1"):
    p = {"sessionId": "sess_1", "prompt": blocks}
    if mid:
        p["messageId"] = mid
    return client(req(id_, "session/prompt", p))
setup = [
    client(req(0, "initialize", {"protocolVersion": 1, "clientCapabilities": {"fs": {"readTextFile": False, "writeTextFile": False},
                                                                           "terminal": False}})),
    agent(res(0, {"protocolVersion": 1, "agentCapabilities": {"loadSession": True}, "agentInfo": {"name": "test-agent", "version": "0.0.0"}})),
    client(req(1, "session/new", {"cwd": "/w", "mcpServers": []})),
    agent(res(1, {"sessionId": "sess_1", "modes": {"currentModeId": "ask", "availableModes": [{"id": "ask", "name": "Ask"}, {"id": "code", "name": "Code"}]},
                 "configOptions": [{"id": "model", "name": "Model", "category": "model", "type": "select", "currentValue": "m1",
                                    "options": [{"value": "m1", "name": "M1"}]}]})),
]
acp["setup-messages"] = {
    "description": "initialize and session/new, both sides, come back unchanged; the agent info, modes and configuration read from them are not written twice.",
    "spec": ["codecs.md §2.2", "codecs.md §2.3"],
    "in": setup + [prompt_req(2, [text("hi")]), agent(chunk("agent_message_chunk", text("hello"), "a1")),
                   agent(res(2, {"stopReason": "end_turn"}))]}
acp["prompt-turn"] = {
    "description": "A prompt request and its response are a turn and its user message: the request's JSON-RPC id is the turn's correlation and comes back as the request's and the response's id, with the response's usage.",
    "spec": ["codecs.md §2.2"],
    "in": [prompt_req(7, [text("read a"), {"type": "resource_link", "uri": "file:///w/a.txt", "name": "a.txt"}]),
           agent(chunk("agent_thought_chunk", text("hmm"))),
           agent(chunk("agent_message_chunk", text("done"))),
           agent(res(7, {"stopReason": "end_turn", "usage": {"inputTokens": 10, "outputTokens": 2, "cachedReadTokens": 0,
                                                              "cachedWriteTokens": 0, "thoughtTokens": 1, "totalTokens": 12}}))],
    "expectLog": {"entities": {"turn": {"idPrefix": "d:"}}}}
acp["prompt-without-message-id"] = {
    "description": "A prompt without messageId gets a derived id marked idAbsent and is written back without one.",
    "spec": ["codecs.md §2.1", "codecs.md §2.2"],
    "in": [prompt_req("p-1", [text("hi")], mid=None), agent(res("p-1", {"stopReason": "end_turn"}))]}
acp["prompt-error"] = {
    "description": "An error response to a prompt ends the turn with stopReason error and comes back as the same error.",
    "spec": ["codecs.md §2.2"],
    "in": [prompt_req(3, [text("hi")]), agent({"jsonrpc": "2.0", "id": 3, "error": {"code": -32603, "message": "boom", "data": {"x": 1}}})]}
tool = {"sessionUpdate": "tool_call", "toolCallId": "call_1", "title": "Read a", "kind": "read", "status": "pending",
        "locations": [{"path": "/w/a.txt", "line": 3}], "rawInput": {"path": "/w/a.txt"}, "name": "read_file"}
acp["tool-call-lifecycle"] = {
    "description": "A tool call and its updates become one ToolCall: rawInput is its input, rawOutput, content blocks, diffs and locations map, fields ACP does not define stay in extra, and each update comes back as it came.",
    "spec": ["codecs.md §2.2"],
    "in": [prompt_req(4, [text("read a")]),
           agent(notify(tool)),
           agent(notify({"sessionUpdate": "tool_call_update", "toolCallId": "call_1", "status": "in_progress"})),
           agent(notify({"sessionUpdate": "tool_call_update", "toolCallId": "call_1", "status": "completed",
                         "content": [{"type": "content", "content": text("file text")},
                                     {"type": "diff", "path": "/w/a.txt", "oldText": "a", "newText": "b"}],
                         "rawOutput": {"bytes": 9}})),
           agent(res(4, {"stopReason": "end_turn"}))],
    "expectLog": {"entities": {"toolCall": {"idPrefix": "n:"}}}}
acp["permission-request"] = {
    "description": "session/request_permission is a pending permission request, its tool call applied first; the client's selection answers it; both come back with their JSON-RPC id.",
    "spec": ["codecs.md §2.2", "neutral.md §9"],
    "in": [prompt_req(5, [text("run it")]),
           agent(notify(dict(tool, toolCallId="call_2", kind="execute", title="ls", rawInput={"command": "ls"}))),
           agent(req(0, "session/request_permission", {"sessionId": "sess_1",
                     "toolCall": {"toolCallId": "call_2", "status": "pending", "rawInput": {"command": "ls"}},
                     "options": [{"optionId": "allow", "name": "Allow", "kind": "allow_once"},
                                 {"optionId": "deny", "name": "Deny", "kind": "reject_once"}]})),
           client(res(0, {"outcome": {"outcome": "selected", "optionId": "allow"}})),
           agent(req(1, "session/request_permission", {"sessionId": "sess_1", "toolCall": {"toolCallId": "call_2"},
                     "options": [{"optionId": "allow", "name": "Allow", "kind": "allow_once"}]})),
           client(res(1, {"outcome": {"outcome": "cancelled"}})),
           agent(res(5, {"stopReason": "end_turn"}))],
    "expectLog": {"entities": {"request": {"idPrefix": "d:"}}}}
acp["elicitation"] = {
    "description": "elicitation/create is a pending question request (with the tool call that asked); the client's accepted content answers it.",
    "spec": ["codecs.md §2.2"],
    "in": [prompt_req(6, [text("ask me")]),
           agent(req("e-1", "elicitation/create", {"sessionId": "sess_1", "toolCallId": "call_3", "mode": "form",
                     "message": "Pick one", "requestedSchema": {"type": "object", "properties": {"q": {"type": "string", "enum": ["a", "b"]}}}})),
           client(res("e-1", {"action": "accept", "content": {"q": "a"}})),
           agent(res(6, {"stopReason": "end_turn"}))]}
acp["session-state-updates"] = {
    "description": "Plans, usage, commands, modes, configuration and session info come back as they came.",
    "spec": ["codecs.md §2.2"],
    "in": [agent(notify({"sessionUpdate": "plan", "entries": [{"content": "a", "priority": "high", "status": "pending"}]})),
           agent(notify({"sessionUpdate": "usage_update", "used": 120, "size": 1048576})),
           agent(notify({"sessionUpdate": "available_commands_update", "availableCommands": [{"name": "compact", "description": "Compact"}]})),
           agent(notify({"sessionUpdate": "current_mode_update", "currentModeId": "code"})),
           agent(notify({"sessionUpdate": "config_option_update", "configOptions": [{"id": "model", "name": "Model", "type": "select",
                                                                                     "currentValue": "m2", "options": [{"value": "m2", "name": "M2"}]}]})),
           agent(notify({"sessionUpdate": "session_info_update", "title": "Slice"}))]}
acp["replay-after-live"] = {
    "description": "A session/load replay of history the log already holds adds nothing, and comes back unchanged.",
    "spec": ["codecs.md §2.2"],
    "in": [prompt_req(8, [text("hi")], mid=None), agent(chunk("agent_message_chunk", text("hello"))), agent(res(8, {"stopReason": "end_turn"})),
           client(req(9, "session/load", {"sessionId": "sess_1", "cwd": "/w", "mcpServers": []})),
           agent(chunk("user_message_chunk", text("hi"))), agent(chunk("agent_message_chunk", text("hello"))),
           agent(res(9, {}))]}

# Every message of the earlier vectors was the agent's.
for v in acp.values():
    v["in"] = [m if "from" in m else agent(m) for m in v["in"]]

codex = {}
def line(i, type_, payload): return {"timestamp": f"2026-11-27T10:00:{i:02d}.000Z", "type": type_, "payload": payload}
meta = line(0, "session_meta", {"id": "th_1", "timestamp": "2026-11-27T10:00:00.000Z", "cwd": "/w", "originator": "test",
                               "cli_version": "0.0.0", "source": "cli"})
items = [
    line(1, "turn_context", {"turn_id": "tu_1", "cwd": "/w", "approval_policy": "never", "model": "test-model"}),
    line(2, "event_msg", {"type": "task_started", "turn_id": "tu_1"}),
    line(3, "response_item", {"type": "message", "role": "user", "content": [{"type": "input_text", "text": "read a"}]}),
    line(4, "event_msg", {"type": "user_message", "message": "read a"}),
    line(5, "response_item", {"type": "function_call", "name": "shell", "arguments": "{\"command\":[\"cat\",\"a\"]}", "call_id": "call_1"}),
    line(6, "response_item", {"type": "function_call_output", "call_id": "call_1", "output": "file text"}),
    line(7, "response_item", {"type": "test_future_item", "data": {"x": 1}}),
    line(8, "response_item", {"type": "message", "role": "assistant", "content": [{"type": "output_text", "text": "done"}]}),
    line(9, "event_msg", {"type": "task_complete", "turn_id": "tu_1"}),
]
codex["split-anywhere-same-log"] = {
    "description": "Decoding a rollout whole or in batches split at any line gives the same log, including a split right "
                   "after a tool output followed by an item of unknown type.",
    "spec": ["codecs.md §4.7"],
    "rollout": [meta] + items,
    "splits": [[], [3], [6], [7], [2, 6, 8]],
    "expect": "same-log"}

run_items = [
    items[0], items[1], items[2],
    line(5, "response_item", {"type": "function_call", "name": "shell", "arguments": "{\"command\":[\"ls\"]}", "call_id": "call_2"}),
    line(6, "response_item", {"type": "function_call_output", "call_id": "call_2", "output": "a b"}),
    line(7, "response_item", {"type": "test_future_item", "data": {"n": 1}}),
    line(8, "response_item", {"type": "test_future_item", "data": {"n": 2}}),
    line(9, "response_item", {"type": "message", "role": "assistant", "content": [{"type": "output_text", "text": "ok"}]}),
]
codex["split-inside-tool-run"] = {
    "description": "A split between two unknown items that follow a tool output gives the same log as reading whole: "
                   "the codec takes each unknown item's side from the run it continues, across batches.",
    "spec": ["codecs.md §4.7"],
    "rollout": [meta] + run_items,
    "splits": [[6], [7]],
    "expect": "same-log"}
codex["resume-after-idle-flush"] = {
    "description": "The reader reaches the end of a growing file right after a tool output, flushes, and later reads an "
                   "unknown item that continues the run: the log equals the whole read.",
    "spec": ["codecs.md §4.7"],
    "rollout": [meta] + run_items,
    "splits": [[5], [6]],
    "idleFlushes": [5, 6],
    "expect": "same-log"}

def every(n): return [[i] for i in range(1, n)]
dev_items = [
    line(1, "event_msg", {"type": "task_started", "turn_id": "tu_1"}),
    line(2, "response_item", {"type": "message", "role": "developer", "content": [{"type": "input_text", "text": "be brief"}]}),
    line(3, "response_item", {"type": "message", "role": "developer", "content": [{"type": "input_text", "text": "and kind"}]}),
    line(4, "response_item", {"type": "message", "role": "user", "content": [{"type": "input_text", "text": "hi"}]}),
    line(5, "response_item", {"type": "message", "role": "assistant", "content": [{"type": "output_text", "text": "hello"}]}),
    line(6, "event_msg", {"type": "task_complete", "turn_id": "tu_1"}),
]
codex["leading-developer-items"] = {
    "description": "Developer items before any other message are the system prompt in every batch: split between or "
                   "after them, and with the file seen idle there, the log equals the whole read.",
    "spec": ["codecs.md §4.5", "codecs.md §4.7"],
    "rollout": [meta] + dev_items,
    "splits": every(len(dev_items) + 1),
    "idleFlushes": list(range(1, len(dev_items) + 1)),
    "expect": "same-log"}
mid_items = [
    dev_items[0], dev_items[3], dev_items[4],
    line(6, "response_item", {"type": "message", "role": "developer", "content": [{"type": "input_text", "text": "now terse"}]}),
    line(7, "response_item", {"type": "message", "role": "user", "content": [{"type": "input_text", "text": "again"}]}),
    line(8, "response_item", {"type": "message", "role": "assistant", "content": [{"type": "output_text", "text": "ok"}]}),
    line(9, "event_msg", {"type": "task_complete", "turn_id": "tu_1"}),
]
codex["mid-conversation-developer-item"] = {
    "description": "A developer item after the conversation began is not the system prompt in any batch, wherever the "
                   "file is split: the log equals the whole read.",
    "spec": ["codecs.md §4.5", "codecs.md §4.7"],
    "rollout": [meta] + mid_items,
    "splits": every(len(mid_items) + 1),
    "idleFlushes": list(range(1, len(mid_items) + 1)),
    "expect": "same-log"}

for name, group in (("acp", acp), ("codex", codex)):
    d = os.path.join(out, name)
    os.makedirs(d, exist_ok=True)
    for f in os.listdir(d):
        if f.endswith(".json"):
            os.remove(os.path.join(d, f))
    for vname, v in group.items():
        with open(os.path.join(d, vname + ".json"), "w") as f:
            json.dump(v, f, indent=2, ensure_ascii=False)
            f.write("\n")
print(len(acp), "acp,", len(codex), "codex")
