#!/usr/bin/env python3
"""Write the synthetic conformance vectors (conformance/vectors/).

Usage: gen.py conformance/vectors. Change the vectors here, not by hand. Expected entity states get
their createdSeq filled in from the log: the seq of the first entry that names the entity.
"""
import copy, hashlib, json, os, sys
sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import jcs

out = sys.argv[1]
SID = "n:sess-1"

# ------------------------------------------------------------------ building blocks
def header(history="exact", **k):
    h = {"agentwire": 1, "namespace": "test", "sessionId": SID, "history": history, "requires": []}
    h.update(k)
    return h
def text(s): return {"type": "text", "text": s}
def part(p, **k): return {"kind": "part", "part": p, **k}
def tpart(s): return part(text(s))
def ref(kind, id): return {"kind": kind, "id": id}
def href(kind, id, **k): return {"ref": ref(kind, id), **k}
def user_msg(s): return {"role": "user", "parts": [text(s)]}
def asst(*parts): return {"role": "assistant", "parts": list(parts)}

def prompt(mid, s):
    return {"sessionUpdate": "user_message", "messageId": mid, "content": [tpart(s)],
            "delivery": "prompt", "deliveryState": "delivered"}
def turn_start(tid, mid): return {"sessionUpdate": "turn_update", "turnId": tid, "status": "running", "promptMessageId": mid}
def turn_end(tid): return {"sessionUpdate": "turn_update", "turnId": tid, "status": "completed", "stopReason": "end_turn"}
def step(sid, tid=None, **k):
    u = {"sessionUpdate": "step_update", "stepId": sid, **k}
    if tid: u["turnId"] = tid
    return u
def answer(mid, sid, s):
    return {"sessionUpdate": "agent_message", "messageId": mid, "status": "final", "stepId": sid, "content": [tpart(s)]}
def turn(tid, uid, utext, sid, aid, atext):
    return [turn_start(tid, uid), prompt(uid, utext), step(sid, tid, status="running"), answer(aid, sid, atext),
            step(sid, tid, status="completed", output=[href("message", aid)]), turn_end(tid)]

def call(cid="n:c1", sid="n:s1"):
    return {"sessionUpdate": "tool_call_update", "toolCallId": cid, "name": "read", "kind": "read", "status": "pending",
            "stepId": sid, "input": {"path": "a.txt"},
            "modelPart": {"type": "tool_call", "tool_call": {"id": "c1", "name": "read", "arguments": None}}}
def result(cid="n:c1", delivery="delivered"):
    u = {"sessionUpdate": "tool_call_update", "toolCallId": cid, "status": "completed",
         "result": {"call_id": "c1", "content": [text("file text")]}}
    if delivery: u["resultDelivery"] = delivery
    return u
TOOL_CALL_PART = {"type": "tool_call", "tool_call": {"id": "c1", "name": "read", "arguments": {"path": "a.txt"}}}
TOOL_MSG = {"role": "tool", "parts": [{"type": "tool_result", "tool_result": {"call_id": "c1", "content": [text("file text")]}}]}
def tool_turn_start():
    return [turn_start("n:t1", "n:u1"), prompt("n:u1", "Read a"), step("n:s1", "n:t1", status="running"), call(),
            step("n:s1", "n:t1", status="completed", output=[href("toolCall", "n:c1")])]

# ------------------------------------------------------------------ createdSeq
ID_FIELDS = {
    "turn_update": ("turn", "turnId"), "step_update": ("step", "stepId"),
    "user_message": ("message", "messageId"), "agent_message": ("message", "messageId"),
    "agent_thought": ("message", "messageId"), "user_message_chunk": ("message", "messageId"),
    "agent_message_chunk": ("message", "messageId"), "agent_thought_chunk": ("message", "messageId"),
    "tool_call_update": ("toolCall", "toolCallId"), "tool_call_content_chunk": ("toolCall", "toolCallId"),
    "terminal_update": ("terminal", "terminalId"), "terminal_output_chunk": ("terminal", "terminalId"),
    "request_update": ("request", "requestId"), "hook_update": ("hookRun", "hookId"),
    "plan": ("plan", "planId"), "plan_update": ("plan", "planId"), "plan_entry_update": ("plan", "planId"),
    "compaction_update": ("compaction", "compactionId"), "compaction_summary_chunk": ("compaction", "compactionId"),
    "session_message": ("sessionMessage", "messageId"), "session_message_chunk": ("sessionMessage", "messageId"),
    "subagent_update": ("subagent", "sessionId"),
    "injected_context_update": ("injectedContext", "contextId"),
}
def fill_created(log, state):
    first = {}
    for e in log[1:]:
        u = e.get("update", {})
        k = ID_FIELDS.get(u.get("sessionUpdate"))
        if k and k[1] in u:
            first.setdefault((k[0], u[k[1]]), e["seq"])
    for kind, ents in state.get("entities", {}).items():
        for id_, ent in ents.items():
            if "createdSeq" not in ent:
                if (kind, id_) not in first:
                    raise SystemExit(f"no creating entry for {kind} {id_}")
                ent["createdSeq"] = first[(kind, id_)]
    return state

def entries(*updates, start=1):
    return [{"seq": str(i), "update": u} for i, u in enumerate(updates, start)]

vectors = {}
def vec(name, description, spec, log, expect):
    expect = copy.deepcopy(expect)
    lines = expect.pop("logLines", None)
    limits = expect.pop("limits", None)
    equivalence = expect.pop("checkpointEquivalence", None)
    if log is None:
        log = [json.loads(lines[0])] + [json.loads(l) if i < len(lines) - 1 or "trailing" not in l else {} for i, l in enumerate(lines[1:], 1)]
    if "state" in expect:
        expect["state"].setdefault("session", {"sessionId": SID})
        expect["state"].setdefault("entities", {})
        fill_created(log, expect["state"])
    expect.setdefault("losses", [])
    v = {"description": description, "spec": spec}
    if lines is not None:
        v["logLines"] = lines
    else:
        v["log"] = log
    if limits:
        v["limits"] = limits
    if equivalence:
        v["checkpointEquivalence"] = True
    v["expect"] = expect
    vectors[name] = v

def complete(*messages): return {"messages": list(messages), "complete": True, "reasons": []}
def incomplete(code, r=None, messages=None):
    p = {"complete": False, "reasons": [{"code": code, **({"ref": r} if r else {})}]}
    if messages is not None: p["messages"] = messages
    return p

# ------------------------------------------------------------------ fold: closing and enrichment (§3.2, §3.3)
vec("final-replaces-streamed",
    "Chunks and a delta accumulate; the final message's content replaces them.",
    ["§3.3", "§6.1", "§16.1"],
    [header()] + entries(
        turn_start("n:t1", "n:u1"), prompt("n:u1", "Hi"), step("n:s1", "n:t1", status="running"),
        {"sessionUpdate": "agent_message_chunk", "messageId": "n:a1", "content": tpart("Hel")},
        {"sessionUpdate": "agent_message_chunk", "messageId": "n:a1", "delta": {"text": "lo wrld"}},
        {"sessionUpdate": "agent_message", "messageId": "n:a1", "status": "final", "stepId": "n:s1", "content": [tpart("Hello world")]},
        step("n:s1", "n:t1", status="completed", output=[href("message", "n:a1")]), turn_end("n:t1")),
    {"state": {"entities": {
        "turn": {"n:t1": {"turnId": "n:t1", "status": "completed", "promptMessageId": "n:u1", "stopReason": "end_turn"}},
        "step": {"n:s1": {"stepId": "n:s1", "turnId": "n:t1", "status": "completed", "output": [href("message", "n:a1")]}},
        "message": {
            "n:u1": {"messageId": "n:u1", "content": [tpart("Hi")], "delivery": "prompt", "deliveryState": "delivered"},
            "n:a1": {"messageId": "n:a1", "content": [tpart("Hello world")], "status": "final", "stepId": "n:s1"}}}},
     "projection": complete(user_msg("Hi"), asst(text("Hello world")))})

vec("late-chunk-after-close",
    "A chunk after the message closed is dropped and reported; a later authoritative snapshot still applies.",
    ["§3.3"],
    [header()] + entries(
        {"sessionUpdate": "agent_message", "messageId": "n:a1", "status": "final", "content": [tpart("Done.")]},
        {"sessionUpdate": "agent_message_chunk", "messageId": "n:a1", "content": tpart(" More")},
        {"sessionUpdate": "agent_message", "messageId": "n:a1", "content": [tpart("Done!")]}),
    {"state": {"entities": {"message": {"n:a1": {"messageId": "n:a1", "status": "final", "content": [tpart("Done!")]}}}},
     "losses": [{"kind": "late_chunk", "refs": [ref("message", "n:a1")]}]})

vec("set-once-conflict-and-correction",
    "A different set-once value is a conflict; a native correction replaces it; null on a non-clearable field is invalid.",
    ["§3.2"],
    [header()] + entries(
        {"sessionUpdate": "tool_call_update", "toolCallId": "n:c1", "name": "read", "status": "pending"},
        {"sessionUpdate": "tool_call_update", "toolCallId": "n:c1", "name": "grep"},
        {"sessionUpdate": "tool_call_update", "toolCallId": "n:c1", "title": None},
        {"sessionUpdate": "tool_call_update", "toolCallId": "n:c1", "name": "glob", "correction": True}),
    {"schemaInvalidEntries": [3],
     "state": {"entities": {"toolCall": {"n:c1": {"toolCallId": "n:c1", "name": "glob", "status": "pending"}}}},
     "losses": [{"kind": "conflict", "refs": [ref("toolCall", "n:c1")]}, {"kind": "invalid", "refs": [ref("toolCall", "n:c1")]}]})

vec("identity-change-rejected",
    "An optional identity link may be assigned once; a different value is a conflict, and a correction cannot move it.",
    ["§3.2"],
    [header()] + entries(
        step("n:s1", status="pending"),
        step("n:s1", "n:t1"),
        step("n:s1", "n:t2"),
        {**step("n:s1", "n:t3"), "correction": True}),
    {"state": {"entities": {"step": {"n:s1": {"stepId": "n:s1", "status": "pending", "turnId": "n:t1"}}}},
     "losses": [{"kind": "conflict", "refs": [ref("step", "n:s1")]}, {"kind": "conflict", "refs": [ref("step", "n:s1")]}]})

vec("clearable-null-empty-absent",
    "On a clearable field null clears (absent from state) and [] is a value; absent leaves the field unchanged.",
    ["§3.2"],
    [header()] + entries(
        {"sessionUpdate": "session_info_update", "title": "A", "cwd": "/w"},
        {"sessionUpdate": "session_info_update", "title": None},
        {"sessionUpdate": "user_message", "messageId": "n:u1", "content": [tpart("x")]},
        {"sessionUpdate": "user_message", "messageId": "n:u1", "content": []},
        {"sessionUpdate": "tool_call_update", "toolCallId": "n:c1", "locations": [{"path": "/w/a"}], "status": "pending"},
        {"sessionUpdate": "tool_call_update", "toolCallId": "n:c1", "locations": None},
        {"sessionUpdate": "tool_call_update", "toolCallId": "n:c1", "status": "in_progress"}),
    {"state": {"session": {"sessionId": SID, "cwd": "/w"}, "entities": {
        "message": {"n:u1": {"messageId": "n:u1", "content": []}},
        "toolCall": {"n:c1": {"toolCallId": "n:c1", "status": "in_progress"}}}}})

vec("late-enrichment-fields",
    "Patchable fields keep changing after content closed: a queued message is delivered after it is final, "
    "and a tool call's result delivery is stated after it completed.",
    ["§3.3", "§6.2"],
    [header(history="partial")] + entries(
        {"sessionUpdate": "user_message", "messageId": "n:u2", "content": [tpart("also")], "status": "final",
         "delivery": "queued", "deliveryState": "pending"},
        {"sessionUpdate": "user_message", "messageId": "n:u2", "deliveryState": "delivered"},
        {"sessionUpdate": "tool_call_update", "toolCallId": "n:c1", "status": "completed"},
        {"sessionUpdate": "tool_call_update", "toolCallId": "n:c1", "resultDelivery": "delivered"}),
    {"state": {"entities": {
        "message": {"n:u2": {"messageId": "n:u2", "content": [tpart("also")], "status": "final", "delivery": "queued",
                             "deliveryState": "delivered"}},
        "toolCall": {"n:c1": {"toolCallId": "n:c1", "status": "completed", "resultDelivery": "delivered"}}}}})

vec("late-compaction-summary",
    "A completed compaction whose summary arrives in a later update becomes reconstructible then.",
    ["§3.3", "§12"],
    [header()] + entries(*turn("n:t1", "n:u1", "one", "n:s1", "n:a1", "first answer"),
        {"sessionUpdate": "compaction_update", "compactionId": "n:k1", "status": "completed",
         "replaces": {"through": href("message", "n:a1")}, "summaryRole": "user", "retained": []},
        {"sessionUpdate": "compaction_update", "compactionId": "n:k1", "summary": [tpart("Summary of turn one.")]}),
    {"state": {"entities": {"compaction": {"n:k1": {
        "compactionId": "n:k1", "status": "completed", "replaces": {"through": href("message", "n:a1")},
        "summaryRole": "user", "retained": [], "summary": [tpart("Summary of turn one.")]}}}},
     "projection": complete(user_msg("Summary of turn one."))})

# ------------------------------------------------------------------ chunks (§6.1)
link = {"kind": "resource_link", "link": {"uri": "file:///w/a.txt", "name": "a.txt"}, "delivery": "none"}
vec("delta-needs-open-part",
    "A delta continues only a part entry; after a reference it is invalid. Equal-looking entries are not merged.",
    ["§6.1"],
    [header()] + entries(
        {"sessionUpdate": "user_message_chunk", "messageId": "n:u1", "content": link},
        {"sessionUpdate": "user_message_chunk", "messageId": "n:u1", "delta": {"text": "x"}},
        {"sessionUpdate": "user_message_chunk", "messageId": "n:u1", "content": tpart("a")},
        {"sessionUpdate": "user_message_chunk", "messageId": "n:u1", "content": tpart("b")}),
    {"state": {"entities": {"message": {"n:u1": {"messageId": "n:u1", "content": [link, tpart("a"), tpart("b")]}}}},
     "losses": [{"kind": "invalid", "refs": [ref("message", "n:u1")]}]})

# ------------------------------------------------------------------ log order (§3.4)
log9 = [header()] + entries({"sessionUpdate": "session_info_update", "title": "First"},
                            {"sessionUpdate": "session_info_update", "title": "Second"})
log9 += [{"seq": "2", "update": {"sessionUpdate": "session_info_update", "title": "Second"}},
         {"seq": "2", "update": {"sessionUpdate": "session_info_update", "title": "Other"}}]
vec("duplicate-and-seq-conflict",
    "An identical repeated entry is ignored; the same seq with other content is a conflict and the first is kept.",
    ["§3.4"], log9,
    {"state": {"session": {"sessionId": SID, "title": "Second"}}, "authoritative": False,
     "losses": [{"kind": "seq_conflict"}]})

vec("number-precision",
    "Integers beyond 2^53 and decimal amounts keep their exact values through the fold.",
    ["§13", "§22"],
    [header()] + entries(step("n:s1", "n:t1", status="completed",
        usage={"input_tokens": 9007199254740993, "output_tokens": 18446744073709551, "cost": {"amount": "0.000000000000000001", "currency": "USD"}})),
    {"state": {"entities": {"step": {"n:s1": {"stepId": "n:s1", "turnId": "n:t1", "status": "completed",
        "usage": {"input_tokens": 9007199254740993, "output_tokens": 18446744073709551,
                  "cost": {"amount": "0.000000000000000001", "currency": "USD"}}}}}}})

# ------------------------------------------------------------------ invalid input (§3.2)
vec("schema-negative",
    "Invalid input is rejected as narrowly as it can be: a bad id or a malformed update is rejected whole; "
    "a bad field is ignored alone.",
    ["§3.2"],
    [header()] + entries(
        {"sessionUpdate": "tool_call_update", "toolCallId": "d:x", "status": "pending"},
        {"sessionUpdate": "plan_entry_update", "planId": "n:p1", "entry": {"content": "no id", "status": "pending"}},
        {"sessionUpdate": "user_message", "messageId": "n:u1", "content": [tpart("hi")], "delivery": "sideways"},
        {"sessionUpdate": "user_message_chunk", "messageId": "n:u1", "content": tpart("a"), "delta": {"text": "b"}}),
    {"schemaInvalidEntries": [1, 2, 3, 4],
     "state": {"entities": {"message": {"n:u1": {"messageId": "n:u1", "content": [tpart("hi")], "incomplete": True}}, "toolCall": {}, "plan": {}}},
     "losses": [{"kind": "invalid"}, {"kind": "invalid"}, {"kind": "invalid", "refs": [ref("message", "n:u1")]},
                {"kind": "invalid", "refs": [ref("message", "n:u1")]}]})

vec("omission-cleared-by-complete-value",
    "An omitted semantic field makes the entity incomplete; a later value within the limit clears the omission.",
    ["§20.2"],
    [header()] + entries(
        {"sessionUpdate": "tool_call_update", "toolCallId": "n:c1", "status": "pending", "incomplete": True,
         "omitted": [{"field": "input", "bytesAtLeast": 5000000}]},
        {"sessionUpdate": "tool_call_update", "toolCallId": "n:c1", "input": {"path": "a.txt"}}),
    {"state": {"entities": {"toolCall": {"n:c1": {"toolCallId": "n:c1", "status": "pending", "input": {"path": "a.txt"},
                                                  "incomplete": False}}}}})

# ------------------------------------------------------------------ positions (§16.2, §16.3)
steer = {"sessionUpdate": "user_message", "messageId": "n:u2", "content": [tpart("use b.txt too")],
         "delivery": "steer", "deliveryState": "delivered"}
vec("explicit-input-positions",
    "A step lists its inputs; a steered message listed before a tool result enters before it.",
    ["§16.2", "§16.3"],
    [header()] + entries(*tool_turn_start(), result(), steer,
        step("n:s2", "n:t1", status="running", inputs=[href("message", "n:u2"), href("toolCall", "n:c1")]),
        answer("n:a2", "n:s2", "Both read."), step("n:s2", "n:t1", status="completed", output=[href("message", "n:a2")]),
        turn_end("n:t1")),
    {"projection": complete(user_msg("Read a"), asst(TOOL_CALL_PART), user_msg("use b.txt too"), TOOL_MSG,
                            asst(text("Both read.")))})

vec("unknown-result-position",
    "A delivered result that no step lists and no tail holds has no position.",
    ["§16.2", "§16.6"],
    [header()] + entries(*tool_turn_start(), result(), step("n:s2", "n:t1", status="running"),
        answer("n:a2", "n:s2", "Done."), step("n:s2", "n:t1", status="completed", output=[href("message", "n:a2")]),
        turn_end("n:t1")),
    {"projection": incomplete("unknown_position", ref("toolCall", "n:c1"),
                              [user_msg("Read a"), asst(TOOL_CALL_PART), asst(text("Done."))])})

vec("result-delivery-absent",
    "A result whose delivery is not stated is excluded, and the projection is incomplete.",
    ["§16.1", "§16.6"],
    [header()] + entries(*tool_turn_start(), result(delivery=None)),
    {"projection": incomplete("unknown_delivery", ref("toolCall", "n:c1"), [user_msg("Read a"), asst(TOOL_CALL_PART)])})

vec("duplicate-input-reference",
    "An item listed twice enters once, at its first listing; the repeat is a conflict.",
    ["§16.2"],
    [header()] + entries(*tool_turn_start(), result(),
        step("n:s2", "n:t1", status="running", inputs=[href("toolCall", "n:c1"), href("toolCall", "n:c1")]),
        answer("n:a2", "n:s2", "Done."), step("n:s2", "n:t1", status="completed", output=[href("message", "n:a2")])),
    {"projection": complete(user_msg("Read a"), asst(TOOL_CALL_PART), TOOL_MSG, asst(text("Done."))),
     "losses": [{"kind": "conflict", "refs": [ref("step", "n:s2")]}]})

tail_log = tool_turn_start() + [result(), turn_end("n:t1"), step("n:s2", status="pending", inputs=[href("toolCall", "n:c1")])]
vec("result-tail-across-turns",
    "A result that ends a turn is the input of a pending step whose turn is not known yet: it is the tail.",
    ["§5.4", "§16.2"],
    [header()] + entries(*tail_log),
    {"projection": complete(user_msg("Read a"), asst(TOOL_CALL_PART), TOOL_MSG)})

vec("result-tail-becomes-next-turn",
    "The pending step gets its turn and the next prompt, makes its request, and its inputs are no longer tail.",
    ["§5.4", "§16.2"],
    [header()] + entries(*tail_log, turn_start("n:t2", "n:u2"), prompt("n:u2", "Now b"),
        step("n:s2", "n:t2", status="running", inputs=[href("toolCall", "n:c1"), href("message", "n:u2")]),
        answer("n:a2", "n:s2", "Read both."), step("n:s2", status="completed", output=[href("message", "n:a2")]),
        turn_end("n:t2")),
    {"state": {"entities": {"step": {
        "n:s1": {"stepId": "n:s1", "turnId": "n:t1", "status": "completed", "output": [href("toolCall", "n:c1")]},
        "n:s2": {"stepId": "n:s2", "turnId": "n:t2", "status": "completed", "output": [href("message", "n:a2")],
                 "inputs": [href("toolCall", "n:c1"), href("message", "n:u2")]}}}},
     "projection": complete(user_msg("Read a"), asst(TOOL_CALL_PART), TOOL_MSG, user_msg("Now b"), asst(text("Read both.")))})

vec("prompts-without-steps-are-tail",
    "Prompts of turns that have no step yet form the tail in the order the turns were created.",
    ["§16.2"],
    [header()] + entries(turn_start("n:t1", "n:u1"), prompt("n:u1", "first"), turn_start("n:t2", "n:u2"), prompt("n:u2", "second")),
    {"projection": complete(user_msg("first"), user_msg("second"))})

# ------------------------------------------------------------------ compaction (§12)
two_turns = turn("n:t1", "n:u1", "one", "n:s1", "n:a1", "first answer") + turn("n:t2", "n:u2", "two", "n:s2", "n:a2", "second answer")
def compaction(**k):
    c = {"sessionUpdate": "compaction_update", "compactionId": "n:k1", "status": "completed",
         "replaces": {"through": href("message", "n:a1")}, "summary": [tpart("Summary of turn one.")],
         "summaryRole": "user", "retained": []}
    c.update(k)
    return {x: y for x, y in c.items() if y is not None}
vec("compaction-keeps-suffix",
    "A compaction replaces the range through its boundary; later items stay, even those logged before the compaction.",
    ["§12", "§16.1"],
    [header()] + entries(*two_turns, compaction(), turn_start("n:t3", "n:u3"), prompt("n:u3", "three")),
    {"projection": complete(user_msg("Summary of turn one."), user_msg("two"), asst(text("second answer")), user_msg("three"))})
vec("compaction-context-summary",
    "A compaction's contextSummary is what the model sees in place of its summary, which stays what the user is shown: the history holds contextSummary.",
    ["§12", "§16.1", "§16.8"],
    [header()] + entries(*two_turns, compaction(summary=[tpart("Summary of turn one, for alice@example.com.")],
                                                contextSummary=[tpart("Summary of turn one, for user1@example.invalid.")]),
                         turn_start("n:t3", "n:u3"), prompt("n:u3", "three")),
    {"projection": complete(user_msg("Summary of turn one, for user1@example.invalid."), user_msg("two"),
                            asst(text("second answer")), user_msg("three"))})
vec("compaction-replacement-keeps-extra",
    "The messages a compaction states it replaced the range with keep their own extra in the history.",
    ["§12", "§16.1"],
    [header()] + entries(*two_turns, compaction(summary=None, summaryRole=None, retained=None,
        replacement=[{"role": "user", "parts": [text("Recap.")], "extra": {"native": {"kind": "recap"}}}]),
        turn_start("n:t3", "n:u3"), prompt("n:u3", "three")),
    {"projection": complete({"role": "user", "parts": [text("Recap.")], "extra": {"native": {"kind": "recap"}}},
                            user_msg("two"), asst(text("second answer")), user_msg("three"))})
vec("compaction-retained-unknown",
    "A summary-based compaction without a statement of what it retained is not reconstructible.",
    ["§12", "§16.6"],
    [header()] + entries(*two_turns, compaction(retained=None)),
    {"projection": incomplete("compaction_unreconstructible", ref("compaction", "n:k1"))})
vec("compaction-retained-items",
    "Retained items follow the summary in their original order.",
    ["§12"],
    [header()] + entries(*two_turns, compaction(replaces={"through": href("message", "n:a2")},
                                                retained=[href("message", "n:u2")])),
    {"projection": complete(user_msg("Summary of turn one."), user_msg("two"))})
vec("compaction-replacement",
    "Stated replacement messages take the range's place; the summary is display only; the suffix stays.",
    ["§12"],
    [header()] + entries(*two_turns, compaction(summary=None, summaryRole=None, retained=None,
        replacement=[{"role": "user", "parts": [text("replaced context")]}])),
    {"projection": complete(user_msg("replaced context"), user_msg("two"), asst(text("second answer")))})
vec("compaction-missing-summary-role",
    "A summary without its role cannot be placed in the history.",
    ["§12", "§16.6"],
    [header()] + entries(*two_turns, compaction(summaryRole=None)),
    {"projection": incomplete("compaction_unreconstructible", ref("compaction", "n:k1"))})
vec("compaction-failed-replaces-nothing",
    "A failed compaction leaves the history as it was.",
    ["§12"],
    [header()] + entries(*two_turns, compaction(status="failed", error="model error")),
    {"projection": complete(user_msg("one"), asst(text("first answer")), user_msg("two"), asst(text("second answer")))})
vec("compaction-unresolved-boundary",
    "A boundary naming an item that is not in the history makes the compaction unreconstructible.",
    ["§12", "§16.6"],
    [header()] + entries(*two_turns, compaction(replaces={"through": href("message", "n:missing")})),
    {"projection": incomplete("compaction_unreconstructible", ref("compaction", "n:k1"))})

# ------------------------------------------------------------------ references (§6.1, §16.1)
expanded = {"kind": "resource_link", "link": {"uri": "file:///w/b.txt", "name": "b.txt"}, "delivery": "expanded",
            "expansion": [text("contents of b")]}
vec("reference-delivery",
    "A reference sent as nothing contributes nothing; an expanded one contributes its expansion in place.",
    ["§6.1", "§16.1"],
    [header()] + entries(turn_start("n:t1", "n:u1"),
        {"sessionUpdate": "user_message", "messageId": "n:u1", "delivery": "prompt", "deliveryState": "delivered",
         "content": [tpart("see"), link, expanded, tpart("ok")]}),
    {"projection": complete({"role": "user", "parts": [text("see"), text("contents of b"), text("ok")]})})
vec("reference-delivery-unknown",
    "A reference whose delivery is unknown makes the projection incomplete.",
    ["§6.1", "§16.6"],
    [header()] + entries(turn_start("n:t1", "n:u1"),
        {"sessionUpdate": "user_message", "messageId": "n:u1", "delivery": "prompt", "deliveryState": "delivered",
         "content": [tpart("see"), {"kind": "resource_link", "link": {"uri": "file:///w/c.txt", "name": "c.txt"}}]}),
    {"projection": incomplete("reference_delivery", ref("message", "n:u1"))})
vec("presentation-only-resource-link",
    "A reference in a tool call's display content has no effect on the history, whatever its delivery.",
    ["§7.4", "§16.1"],
    [header()] + entries(*tool_turn_start(),
        {"sessionUpdate": "tool_call_update", "toolCallId": "n:c1",
         "content": [{"type": "content", "content": {"kind": "resource_link", "link": {"uri": "file:///w/a.txt", "name": "a.txt"}}}]}),
    {"projection": complete(user_msg("Read a"), asst(TOOL_CALL_PART))})

# ------------------------------------------------------------------ required features, unknown updates (§3.6, §16.4)
vec("unknown-required-feature",
    "A log requiring an unknown feature yields no authoritative state or projection.",
    ["§3.6"],
    [header(requires=["test.unknown-feature"])] + entries(turn_start("n:t1", "n:u1"), prompt("n:u1", "Hi")),
    {"authoritative": False,
     "projection": {"complete": False, "reasons": [{"code": "required_feature"}, {"code": "not_authoritative"}]}})
vec("unknown-update-affects-history",
    "An unknown update type without affectsHistory: false makes the projection incomplete.",
    ["§3.6", "§16.4"],
    [header()] + entries(turn_start("n:t1", "n:u1"), prompt("n:u1", "Hi"), {"sessionUpdate": "test_future_update", "payload": 1}),
    {"projection": incomplete("unknown_update", messages=[user_msg("Hi")])})
log13b = [header()] + entries(turn_start("n:t1", "n:u1"), prompt("n:u1", "Hi"), {"sessionUpdate": "test_future_update", "payload": 1})
log13b[-1]["affectsHistory"] = False
vec("unknown-update-no-history-effect",
    "An unknown update type marked affectsHistory: false is kept and skipped.",
    ["§3.6", "§16.4"], log13b, {"projection": complete(user_msg("Hi"))})
ext = {"sessionUpdate": "example.org/review-note", "note": "looked at by a reviewer"}
log13c = [header()] + entries(turn_start("n:t1", "n:u1"), prompt("n:u1", "Hi"), ext)
log13c[-1]["affectsHistory"] = False
vec("extension-update-no-history-effect",
    "An extension's own update type, owner/name, marked affectsHistory: false: kept and skipped, the history complete.",
    ["§3.6", "§16.4"], log13c, {"projection": complete(user_msg("Hi"))})
vec("extension-update-affects-history",
    "An extension's update type without affectsHistory: false is read as any unknown type: the projection is incomplete.",
    ["§3.6", "§16.4"],
    [header()] + entries(turn_start("n:t1", "n:u1"), prompt("n:u1", "Hi"), ext),
    {"projection": incomplete("unknown_update", messages=[user_msg("Hi")])})

# ------------------------------------------------------------------ plans (§10)
def entry_op(eid, content, status, **k):
    return {"sessionUpdate": "plan_entry_update", "planId": "n:p1", "entry": {"id": eid, "content": content, "status": status}, **k}
vec("plan-entry-operations",
    "Entry operations on an unknown plan create an incomplete plan: new entries go last or first (after: null), "
    "an existing entry moves with after and stays without it, a status-only patch changes only the status, and removal.",
    ["§10.1"],
    [header()] + entries(
        entry_op("n:e1", "one", "pending"), entry_op("n:e2", "two", "pending"), entry_op("n:e3", "three", "pending"),
        entry_op("n:e0", "zero", "pending", after=None),
        {"sessionUpdate": "plan_entry_update", "planId": "n:p1", "entry": {"id": "n:e3"}, "after": "n:e0"},
        {"sessionUpdate": "plan_entry_update", "planId": "n:p1", "entry": {"id": "n:e1", "status": "completed"}},
        {"sessionUpdate": "plan_entry_removed", "planId": "n:p1", "entryId": "n:e2"}),
    {"state": {"entities": {"plan": {"n:p1": {"planId": "n:p1", "type": "items", "complete": False, "entries": [
        {"id": "n:e0", "content": "zero", "status": "pending"}, {"id": "n:e3", "content": "three", "status": "pending"},
        {"id": "n:e1", "content": "one", "status": "completed"}]}}}}})
vec("plan-whole-replacement-completes",
    "A whole replacement after entry operations states the full plan and makes it complete.",
    ["§10", "§10.1"],
    [header()] + entries(entry_op("n:e1", "one", "pending"),
        {"sessionUpdate": "plan_update", "planId": "n:p1", "type": "items", "entries": [
            {"id": "n:e1", "content": "one", "status": "completed"}, {"id": "n:e2", "content": "two", "status": "pending"}]}),
    {"state": {"entities": {"plan": {"n:p1": {"planId": "n:p1", "type": "items", "complete": True, "entries": [
        {"id": "n:e1", "content": "one", "status": "completed"}, {"id": "n:e2", "content": "two", "status": "pending"}]}}}}})

# ------------------------------------------------------------------ checkpoints (§20.6)
def canonical(o): return jcs.canonical_bytes(o)
def checkpoint_parts(cp_id, as_of, state, split):
    """Split a checkpoint state into parts: part 1 holds all fields and the entities in split[0]."""
    digest = hashlib.sha256(canonical(state)).hexdigest()
    parts = []
    for i, ents in enumerate(split, 1):
        p = {"entities": ents} if i > 1 else {**{k: v for k, v in state.items() if k != "entities"}, "entities": ents}
        parts.append({"sessionUpdate": "checkpoint", "checkpointId": cp_id, "asOfSeq": as_of, "part": i,
                      "parts": len(split), "stateDigest": digest, "state": p})
    return parts
u1 = {"messageId": "n:u1", "content": [tpart("Hi")], "delivery": "prompt", "deliveryState": "delivered", "createdSeq": "2"}
a1 = {"messageId": "n:a1", "content": [tpart("Hel")], "status": "live", "createdSeq": "5"}
cp_state = {"session": {"sessionId": SID}, "entities": {"message": {"n:u1": u1, "n:a1": a1}}, "requires": [],
            "authoritative": True, "reasons": [], "losses": [], "tombstones": []}
p1, p2 = checkpoint_parts("n:cp1", "10", cp_state, [{"message": {"n:u1": u1}}, {"message": {"n:a1": a1}}])
vec("checkpoint-restore",
    "A reader starts at a two-part checkpoint; an entry written between the parts applies after the checkpoint state.",
    ["§20.6"],
    [header(truncatedBefore="11"), {"seq": "11", "update": p1},
     {"seq": "12", "update": {"sessionUpdate": "agent_message_chunk", "messageId": "n:a1", "delta": {"text": "lo"}}},
     {"seq": "13", "update": p2},
     {"seq": "14", "update": {"sessionUpdate": "agent_message", "messageId": "n:a1", "status": "final"}}],
    {"state": {"entities": {"message": {"n:u1": u1,
        "n:a1": {"messageId": "n:a1", "content": [tpart("Hello")], "status": "final", "createdSeq": "5"}}}}})
vec("checkpoint-missing-part",
    "A checkpoint missing a part is not used; with nothing earlier to fold there is no authoritative state.",
    ["§20.6"],
    [header(truncatedBefore="11"), {"seq": "11", "update": p1}],
    {"authoritative": False, "losses": [{"kind": "unreadable"}]})
cp_tomb = dict(cp_state, entities={"message": {"n:u1": u1}}, tombstones=[ref("message", "n:a9")])
(t1,) = checkpoint_parts("n:cp2", "10", cp_tomb, [{"message": {"n:u1": u1}}])
vec("checkpoint-tombstones",
    "Ids evicted before a checkpoint stay dead after restoring: a later chunk for one is dropped, never recreating it.",
    ["§20.5", "§20.6"],
    [header(truncatedBefore="11"), {"seq": "11", "update": t1},
     {"seq": "12", "update": {"sessionUpdate": "agent_message_chunk", "messageId": "n:a9", "content": tpart("tail")}}],
    {"state": {"entities": {"message": {"n:u1": u1}}},
     "losses": [{"kind": "resource_exhausted", "refs": [ref("message", "n:a9")]}]})

# A reader folding from the start checks a checkpoint against its own state as of asOfSeq.
start_log = [prompt("n:u1", "Hi")]
u1_from_start = {"messageId": "n:u1", "content": [tpart("Hi")], "delivery": "prompt", "deliveryState": "delivered", "createdSeq": "1"}
a1_from_start = {"messageId": "n:a1", "content": [tpart("x")], "createdSeq": "2"}
good_state = {"session": {"sessionId": SID}, "entities": {"message": {"n:u1": u1_from_start, "n:a1": a1_from_start}},
              "requires": [], "authoritative": True, "reasons": [], "losses": [], "tombstones": []}
(g1,) = checkpoint_parts("n:cp3", "2", good_state, [{"message": {"n:u1": u1_from_start, "n:a1": a1_from_start}}])
vec("checkpoint-verified-when-folding-from-start",
    "A reader that folds from the start compares a checkpoint with its own state as of asOfSeq; a match changes nothing.",
    ["§20.6"],
    [header()] + entries(*start_log) + [{"seq": "2", "update": {"sessionUpdate": "agent_message", "messageId": "n:a1", "content": [tpart("x")]}},
                                        {"seq": "3", "update": g1}],
    {"state": {"entities": {"message": {"n:u1": u1_from_start, "n:a1": {"messageId": "n:a1", "content": [tpart("x")]}}}}})
bad_u1 = dict(u1_from_start, content=[tpart("Other")])
bad_state = dict(good_state, entities={"message": {"n:u1": bad_u1}})
(b1,) = checkpoint_parts("n:cp4", "1", bad_state, [{"message": {"n:u1": bad_u1}}])
vec("checkpoint-mismatch-is-a-conflict",
    "A checkpoint that disagrees with the fold as of its asOfSeq is a seq conflict, and state is no longer authoritative.",
    ["§20.6"],
    [header()] + entries(*start_log) + [{"seq": "2", "update": b1}],
    {"authoritative": False, "losses": [{"kind": "seq_conflict"}]})


# ================================================================== review 3: completeness (finding 1)
vec("raw-update-affects-history",
    "A raw update without affectsHistory: false makes the projection incomplete.",
    ["§15", "§16.4"],
    [header()] + entries(turn_start("n:t1", "n:u1"), prompt("n:u1", "Hi"), {"sessionUpdate": "raw", "codec": "test", "type": "x", "data": {}}),
    {"projection": incomplete("unknown_update", messages=[user_msg("Hi")])})
log_raw_ok = [header()] + entries(turn_start("n:t1", "n:u1"), prompt("n:u1", "Hi"), {"sessionUpdate": "raw", "codec": "test", "type": "x"})
log_raw_ok[-1]["affectsHistory"] = False
vec("raw-update-no-history-effect", "A raw update marked affectsHistory: false does not affect the history.",
    ["§15", "§16.4"], log_raw_ok, {"projection": complete(user_msg("Hi"))})
vec("logged-loss-incomplete",
    "A loss recorded in the log makes the projection incomplete.",
    ["§16.1", "§16.6"],
    [header()] + entries(turn_start("n:t1", "n:u1"), prompt("n:u1", "Hi"),
                         {"sessionUpdate": "loss", "kind": "dropped", "refs": [ref("message", "n:u1")]}),
    {"projection": incomplete("data_lost", ref("message", "n:u1"), [user_msg("Hi")])})
vec("incomplete-entity-in-history",
    "An entity that contributes while incomplete makes the projection incomplete.",
    ["§16.1", "§20.2"],
    [header()] + entries(turn_start("n:t1", "n:u1"),
        {**prompt("n:u1", "Hi"), "incomplete": True, "omitted": [{"field": "contextContent", "bytesAtLeast": 99}]}),
    {"projection": incomplete("incomplete_entity", ref("message", "n:u1"), [user_msg("Hi")])})
vec("missing-input-reference",
    "An input naming an entity the log does not have is reported, not skipped silently.",
    ["§16.1", "§16.6"],
    [header()] + entries(turn_start("n:t1", "n:u1"), prompt("n:u1", "Hi"),
        step("n:s1", "n:t1", status="completed", inputs=[href("message", "n:ghost")], output=[])),
    {"projection": incomplete("missing_reference", ref("message", "n:ghost"), [user_msg("Hi")])})
vec("seq-conflict-not-authoritative",
    "A projection of state that is not authoritative says so.",
    ["§3.4", "§16.1"],
    [header()] + entries(turn_start("n:t1", "n:u1"), prompt("n:u1", "Hi")) +
        [{"seq": "2", "update": {"sessionUpdate": "session_info_update", "title": "x"}}],
    {"authoritative": False, "projection": incomplete("not_authoritative", messages=[user_msg("Hi")]),
     "losses": [{"kind": "seq_conflict"}]})
vec("system-prompt-and-tools",
    "The session's system prompt and tools are projected.",
    ["§16.1"],
    [header()] + entries({"sessionUpdate": "session_info_update", "systemPrompt": {"mode": "append", "content": [tpart("Be brief.")]},
                          "tools": [{"name": "read", "description": "Read a file"}]},
                         turn_start("n:t1", "n:u1"), prompt("n:u1", "Hi")),
    {"projection": {"system": [text("Be brief.")], "tools": [{"name": "read", "description": "Read a file"}],
                    "messages": [user_msg("Hi")], "complete": True, "reasons": []}})
vec("unreadable-entry-incomplete",
    "An entry that is not one JSON value is unreadable and makes the projection incomplete.",
    ["§3.4", "§20.7"],
    None,
    {"logLines": [json.dumps(header()),
                  json.dumps({"seq": "1", "update": turn_start("n:t1", "n:u1")}),
                  json.dumps({"seq": "2", "update": prompt("n:u1", "Hi")}),
                  '{"seq": "3", "update": {"sessionUpdate": "session_info_update", "title": "x"}} {"trailing": true}'],
     "schemaInvalidEntries": [3],
     "projection": incomplete("data_lost", messages=[user_msg("Hi")]),
     "losses": [{"kind": "unreadable"}]})

# ================================================================== eligibility and references (finding 3)
withdrawn = {"sessionUpdate": "user_message", "messageId": "n:u2", "content": [tpart("never mind")], "delivery": "steer",
             "deliveryState": "withdrawn"}
vec("listed-withdrawn-message",
    "A step listing a withdrawn message does not make it eligible: it is excluded and the listing is a conflict.",
    ["§16.1"],
    [header()] + entries(turn_start("n:t1", "n:u1"), prompt("n:u1", "Hi"), withdrawn,
        step("n:s1", "n:t1", status="completed", inputs=[href("message", "n:u2")], output=[])),
    {"projection": complete(user_msg("Hi")), "losses": [{"kind": "conflict", "refs": [ref("step", "n:s1")]}]})
vec("listed-not-delivered-result",
    "A step listing a result marked not delivered does not include it: the listing is a conflict.",
    ["§16.1"],
    [header()] + entries(*tool_turn_start(), result(delivery="not_delivered"),
        step("n:s2", "n:t1", status="completed", inputs=[href("toolCall", "n:c1")], output=[])),
    {"projection": complete(user_msg("Read a"), asst(TOOL_CALL_PART)), "losses": [{"kind": "conflict", "refs": [ref("step", "n:s2")]}]})
vec("listed-result-delivery-unknown",
    "A step listing a result whose delivery is not stated excludes it: its eligibility is unknown.",
    ["§16.1"],
    [header()] + entries(*tool_turn_start(), result(delivery=None),
        step("n:s2", "n:t1", status="completed", inputs=[href("toolCall", "n:c1")], output=[])),
    {"projection": incomplete("unknown_delivery", ref("toolCall", "n:c1"), [user_msg("Read a"), asst(TOOL_CALL_PART)])})
def interrupted_vec(name, description, before):
    """A native writer recovering from a crash closes the open call interrupted and the turn with it."""
    log = [header()] + entries(*tool_turn_start()[:4], *before,
        {"sessionUpdate": "tool_call_update", "toolCallId": "n:c1", "status": "interrupted", "resultDelivery": "not_delivered"},
        step("n:s1", "n:t1", status="completed", output=[href("toolCall", "n:c1")]),
        {"sessionUpdate": "turn_update", "turnId": "n:t1", "status": "completed", "stopReason": "interrupted"})
    c = dict(call())
    del c["sessionUpdate"]
    c.update(status="interrupted", resultDelivery="not_delivered")
    vec(name, description, ["§5.2", "§7.2", "§16.1"], log,
        {"state": {"entities": {"toolCall": {"n:c1": c}}},
         "projection": complete(user_msg("Read a"), asst(TOOL_CALL_PART))})
interrupted_vec("interrupted-after-intent",
    "A crash after the call's intent was recorded, before dispatch: the recovery writer closes it interrupted, with no result and none delivered. It is not failed.",
    [])
interrupted_vec("interrupted-after-execution",
    "A crash after the call ran, before its result was recorded: the same record as before dispatch, interrupted with no result. It is not failed.",
    [{"sessionUpdate": "tool_call_update", "toolCallId": "n:c1", "status": "in_progress"}])
def digest(v): return hashlib.sha256(jcs.canonical_bytes(v)).hexdigest()
presented = {"path": "a.txt", "limit": 10}   # middleware added a limit before asking
edited = {"path": "b.txt", "limit": 10}      # the user approved an edit
perm = {"options": [{"optionId": "allow", "name": "Allow", "kind": "allow_once"}],
        "subject": {"type": "tool_call", "toolCallId": "n:c1"}}
vec("model-presented-dispatched-inputs",
    "The model's call, what was presented for approval and what ran are kept apart: input stays what the model emitted and the history is rebuilt from it.",
    ["§7", "§9", "§9.1", "§16.1"],
    [header()] + entries(*tool_turn_start()[:4],
        {"sessionUpdate": "request_update", "requestId": "n:r1", "type": "permission", "revision": 1, "status": "pending",
         "toolCallId": "n:c1", "permission": perm, "presentedInput": presented, "inputDigest": digest(presented)},
        {"sessionUpdate": "request_update", "requestId": "n:r1", "status": "answered", "answeredBy": "user",
         "answer": {"revision": 1, "inputDigest": digest(presented), "outcome": "selected", "optionId": "allow", "updatedInput": edited}},
        {"sessionUpdate": "tool_call_update", "toolCallId": "n:c1", "status": "in_progress", "dispatchedInput": edited},
        step("n:s1", "n:t1", status="completed", output=[href("toolCall", "n:c1")]),
        result(), step("n:s2", "n:t1", status="completed", inputs=[href("toolCall", "n:c1")], output=[])),
    {"state": {"entities": {
        "toolCall": {"n:c1": dict({k: v for k, v in call().items() if k != "sessionUpdate"}, status="completed",
                                  dispatchedInput=edited, result={"call_id": "c1", "content": [text("file text")]}, resultDelivery="delivered")},
        "request": {"n:r1": {"requestId": "n:r1", "type": "permission", "revision": 1, "status": "answered", "toolCallId": "n:c1",
                             "permission": perm, "presentedInput": presented, "inputDigest": digest(presented), "answeredBy": "user",
                             "answer": {"revision": 1, "inputDigest": digest(presented), "outcome": "selected", "optionId": "allow",
                                        "updatedInput": edited}}}}},
     "projection": complete(user_msg("Read a"), asst(TOOL_CALL_PART), TOOL_MSG)})
# A host masks values before the model sees them and restores them on the way back (§16.8).
real, fake = "alice@example.com", "user1@example.invalid"
vec("transformed-before-model",
    "Content transformed between the conversation and the model: the history holds what the model saw (masked user text, "
    "the model's own arguments and answer, the masked result); the record keeps what the user typed, what ran and what was shown.",
    ["§6", "§7", "§7.5", "§16.1", "§16.8"],
    [header()] + entries(turn_start("n:t1", "n:u1"),
        {"sessionUpdate": "user_message", "messageId": "n:u1", "delivery": "prompt", "deliveryState": "delivered",
         "content": [tpart("Mail " + real)], "contextContent": [tpart("Mail " + fake)]},
        step("n:s1", "n:t1", status="running"),
        {"sessionUpdate": "tool_call_update", "toolCallId": "n:c1", "name": "send", "kind": "other", "status": "pending",
         "stepId": "n:s1", "input": {"to": fake},
         "modelPart": {"type": "tool_call", "tool_call": {"id": "c1", "name": "send", "arguments": None}}},
        step("n:s1", "n:t1", status="completed", output=[href("toolCall", "n:c1")]),
        {"sessionUpdate": "tool_call_update", "toolCallId": "n:c1", "status": "completed", "dispatchedInput": {"to": real},
         "result": {"call_id": "c1", "content": [text("sent to " + real)]},
         "contextResult": {"call_id": "c1", "content": [text("sent to " + fake)]}, "resultDelivery": "delivered"},
        step("n:s2", "n:t1", status="running", inputs=[href("toolCall", "n:c1")]),
        {"sessionUpdate": "agent_message", "messageId": "n:a1", "status": "final", "stepId": "n:s2",
         "content": [tpart("Sent to " + real)], "contextContent": [tpart("Sent to " + fake)]},
        step("n:s2", "n:t1", status="completed", output=[href("message", "n:a1")]),
        turn_end("n:t1")),
    {"projection": complete(user_msg("Mail " + fake),
        asst({"type": "tool_call", "tool_call": {"id": "c1", "name": "send", "arguments": {"to": fake}}}),
        {"role": "tool", "parts": [{"type": "tool_result", "tool_result": {"call_id": "c1", "content": [text("sent to " + fake)]}}]},
        asst(text("Sent to " + fake)))})
# A redacted copy of a log (§20.8): values left out for disclosure, and said to be.
red = lambda field: {"field": field, "reason": "redacted"}
vec("redacted-message-content",
    "A redacted copy leaves a prompt's content out: the field is absent with a redaction record and no size or digest, and the history is incomplete with reason redacted.",
    ["§20.8", "§16.6"],
    [header()] + entries(turn_start("n:t1", "n:u1"),
        {"sessionUpdate": "user_message", "messageId": "n:u1", "delivery": "prompt", "deliveryState": "delivered",
         "omitted": [red("content")], "incomplete": True},
        step("n:s1", "n:t1", status="running"), answer("n:a1", "n:s1", "Done."),
        step("n:s1", "n:t1", status="completed", output=[href("message", "n:a1")]), turn_end("n:t1")),
    {"state": {"entities": {"message": {
        "n:u1": {"messageId": "n:u1", "delivery": "prompt", "deliveryState": "delivered", "omitted": [red("content")], "incomplete": True},
        "n:a1": {"messageId": "n:a1", "status": "final", "stepId": "n:s1", "content": [tpart("Done.")]}}}},
     "projection": incomplete("redacted", ref("message", "n:u1"), [asst(text("Done."))])})
vec("redacted-result",
    "A redacted copy leaves a delivered tool result out: the result contributes nothing and the history is incomplete with reason redacted.",
    ["§20.8", "§16.6"],
    [header()] + entries(*tool_turn_start(),
        {"sessionUpdate": "tool_call_update", "toolCallId": "n:c1", "status": "completed", "resultDelivery": "delivered",
         "omitted": [red("result")], "incomplete": True},
        step("n:s2", "n:t1", status="completed", inputs=[href("toolCall", "n:c1")], output=[])),
    {"projection": incomplete("redacted", ref("toolCall", "n:c1"), [user_msg("Read a"), asst(TOOL_CALL_PART)])})
vec("redacted-entry",
    "A redacted copy leaves an entry out whole: a loss of kind redacted stands in its place, and the history is incomplete with reason redacted from there.",
    ["§17", "§20.8", "§16.6"],
    [header()] + entries(turn_start("n:t1", "n:u1"), prompt("n:u1", "Hi"),
        {"sessionUpdate": "loss", "kind": "redacted", "refs": [ref("message", "n:u2")]}),
    {"projection": incomplete("redacted", ref("message", "n:u2"), [user_msg("Hi")]),
     "losses": []})
vec("redacted-entity-referenced",
    "An entity a redacted copy left out whole and a step's output names: the history reports it redacted, not as a missing reference.",
    ["§20.8", "§16.6"],
    [header()] + entries(turn_start("n:t1", "n:u1"), prompt("n:u1", "Hi"),
        {"sessionUpdate": "loss", "kind": "redacted", "refs": [ref("message", "n:a1")]},
        step("n:s1", "n:t1", status="completed", output=[href("message", "n:a1")])),
    {"projection": incomplete("redacted", ref("message", "n:a1"), [user_msg("Hi")])})
vec("redacted-display-field",
    "A redacted display field does not touch the history: the call is not incomplete and the history stays complete.",
    ["§20.8"],
    [header()] + entries(*tool_turn_start(),
        {"sessionUpdate": "tool_call_update", "toolCallId": "n:c1", "omitted": [red("title")]},
        result(), step("n:s2", "n:t1", status="completed", inputs=[href("toolCall", "n:c1")], output=[])),
    {"projection": complete(user_msg("Read a"), asst(TOOL_CALL_PART), TOOL_MSG)})
# Questions and their answers (§9.2).
questions = {"message": "A few questions", "mode": "form", "questions": [
    {"id": "q1", "question": "Proceed?", "options": [{"label": "Yes"}, {"label": "No"}]},
    {"id": "q2", "question": "Which files?", "options": [{"label": "a.txt"}, {"label": "b.txt"}], "multiSelect": True},
    {"id": "q3", "question": "Anything else?"}]}
def asked(rid="n:r1"):
    return {"sessionUpdate": "request_update", "requestId": rid, "type": "question", "revision": 1, "status": "pending",
            "question": questions}
good_answer = {"revision": 1, "action": "accept", "content": {"q1": "Yes", "q2": ["a.txt", "b.txt"], "q3": "Use tabs"},
               "notes": {"q1": "but only after the tests pass"}}
vec("question-answer-typed",
    "A question answer holds a string for a single choice or free text, a list of strings for a multi-select, and a note beside a choice.",
    ["§9.2"],
    [header()] + entries(asked(),
        {"sessionUpdate": "request_update", "requestId": "n:r1", "status": "answered", "answeredBy": "user", "answer": good_answer}),
    {"state": {"entities": {"request": {"n:r1": {"requestId": "n:r1", "type": "question", "revision": 1, "status": "answered",
        "question": questions, "answer": good_answer, "answeredBy": "user"}}}}})
vec("question-answer-value-of-no-type",
    "An answer whose content holds a value of no answer type (an object) is invalid: it is ignored and the request is incomplete.",
    ["§3.2", "§9.2"],
    [header()] + entries(asked(),
        {"sessionUpdate": "request_update", "requestId": "n:r1", "status": "answered", "answeredBy": "user",
         "answer": {"revision": 1, "action": "accept", "content": {"q1": {"label": "Yes"}}}}),
    {"state": {"entities": {"request": {"n:r1": {"requestId": "n:r1", "type": "question", "revision": 1, "status": "answered",
        "question": questions, "answeredBy": "user", "incomplete": True}}}},
     "losses": [{"kind": "invalid", "refs": [ref("request", "n:r1")]}], "schemaInvalidEntries": [2]})
# Revisions (§9.3): raised whenever what is asked changes, and only then.
reworded = dict(questions, message="A few questions, reworded")
def request_state(**k):
    st = {"requestId": "n:r1", "type": "question", "revision": 1, "status": "pending", "question": questions}
    st.update(k)
    return st
vec("request-revision-raised",
    "What a request asks changes under a raised revision, and its status changes under an unchanged one: both apply.",
    ["§9", "§9.3"],
    [header()] + entries(asked(),
        {"sessionUpdate": "request_update", "requestId": "n:r1", "revision": 2, "question": reworded},
        {"sessionUpdate": "request_update", "requestId": "n:r1", "revision": 2, "status": "expired"}),
    {"state": {"entities": {"request": {"n:r1": request_state(revision=2, question=reworded, status="expired")}}}})
vec("request-changed-without-revision",
    "What a request asks changes without its revision rising: a conflict, and the reader keeps what was asked.",
    ["§9.3", "§17"],
    [header()] + entries(asked(),
        {"sessionUpdate": "request_update", "requestId": "n:r1", "revision": 1, "question": reworded},
        {"sessionUpdate": "request_update", "requestId": "n:r1", "question": reworded}),
    {"state": {"entities": {"request": {"n:r1": request_state()}}},
     "losses": [{"kind": "conflict", "refs": [ref("request", "n:r1")]}, {"kind": "conflict", "refs": [ref("request", "n:r1")]}]})
vec("request-revision-lowered",
    "A request's revision never goes back: a lower one is a conflict, and the reader keeps the revision it had.",
    ["§9.3", "§17"],
    [header()] + entries(asked(),
        {"sessionUpdate": "request_update", "requestId": "n:r1", "revision": 2, "question": reworded},
        {"sessionUpdate": "request_update", "requestId": "n:r1", "revision": 1, "status": "cancelled"}),
    {"state": {"entities": {"request": {"n:r1": request_state(revision=2, question=reworded, status="cancelled")}}},
     "losses": [{"kind": "conflict", "refs": [ref("request", "n:r1")]}]})
perm1 = {"options": [{"optionId": "allow", "name": "Allow", "kind": "allow_once"}], "subject": {"type": "tool_call", "toolCallId": "n:c1"}}
perm2 = dict(perm1, reason="the command writes outside the workspace")
def permission_asked(**k):
    u = {"sessionUpdate": "request_update", "requestId": "n:r2", "type": "permission", "revision": 1, "status": "pending",
         "toolCallId": "n:c1", "permission": perm1}
    u.update(k)
    return u
def permission_state(**k):
    st = {k2: v for k2, v in permission_asked().items() if k2 != "sessionUpdate"}
    st.update(k)
    return st
d1, d2 = "a" * 64, "b" * 64
vec("request-asked-fields-held-to-revision",
    "A permission, a presented input and an input digest each changed under an unchanged revision are conflicts; re-sending what was asked, and reporting a presented input not reported before, are not.",
    ["§9.3", "§17"],
    [header()] + entries(permission_asked(inputDigest=d1),
        {"sessionUpdate": "request_update", "requestId": "n:r2", "revision": 1, "permission": perm1, "inputDigest": d1},
        {"sessionUpdate": "request_update", "requestId": "n:r2", "presentedInput": {"path": "a.txt"}},
        {"sessionUpdate": "request_update", "requestId": "n:r2", "permission": perm2},
        {"sessionUpdate": "request_update", "requestId": "n:r2", "presentedInput": {"path": "b.txt"}},
        {"sessionUpdate": "request_update", "requestId": "n:r2", "revision": 1, "inputDigest": d2}),
    {"state": {"entities": {"request": {"n:r2": permission_state(inputDigest=d1, presentedInput={"path": "a.txt"})}}},
     "losses": [{"kind": "conflict", "refs": [ref("request", "n:r2")]}] * 3})
vec("request-revision-compared-by-value",
    "Revisions are numbers compared by value: 2.0 is revision 2, and a later revision 1 is lower, with a change, a conflict.",
    ["§9.3", "§17"],
    [header()] + entries(permission_asked(),
        {"sessionUpdate": "request_update", "requestId": "n:r2", "revision": 2.0, "permission": perm2},
        {"sessionUpdate": "request_update", "requestId": "n:r2", "revision": 1, "permission": perm1}),
    {"state": {"entities": {"request": {"n:r2": permission_state(revision=2.0, permission=perm2)}}},
     "losses": [{"kind": "conflict", "refs": [ref("request", "n:r2")]}]})
vec("request-raise-without-held-revision",
    "A request created without a revision takes a later revision as a raise: what it asks changes with it, without conflict.",
    ["§9.3"],
    [header()] + entries({k: v for k, v in permission_asked().items() if k != "revision"},
        {"sessionUpdate": "request_update", "requestId": "n:r2", "revision": 2, "permission": perm2}),
    {"state": {"entities": {"request": {"n:r2": dict({k: v for k, v in permission_state().items() if k != "revision"},
        revision=2, permission=perm2)}}}})
# A step's own error, cost and times (§5.4).
step_err = {"message": "overloaded", "code": "overloaded_error", "retry": {"attempt": 1, "maxAttempts": 3, "delayMs": 2000}}
vec("step-error-cost-times",
    "A failed attempt keeps its error, with its retry, and each attempt its cost and times.",
    ["§5.4"],
    [header()] + entries(turn_start("n:t1", "n:u1"), prompt("n:u1", "Hi"),
        step("n:s1", "n:t1", status="running", attempt=1, startedAt="2026-12-08T10:00:00.000Z"),
        step("n:s1", "n:t1", status="failed", error=step_err, endedAt="2026-12-08T10:00:01.500Z", durationMs=1500, output=[]),
        step("n:s2", "n:t1", status="running", attempt=2, retryOf="n:s1", output=[]),
        step("n:s2", "n:t1", cost={"amount": "0.0042", "currency": "USD"}),
        step("n:s2", "n:t1", cost={"amount": "0.0051", "currency": "USD"})),
    {"state": {"entities": {"step": {
        "n:s1": {"stepId": "n:s1", "turnId": "n:t1", "status": "failed", "attempt": 1, "startedAt": "2026-12-08T10:00:00.000Z",
                 "error": step_err, "endedAt": "2026-12-08T10:00:01.500Z", "durationMs": 1500, "output": []},
        "n:s2": {"stepId": "n:s2", "turnId": "n:t1", "status": "running", "attempt": 2, "retryOf": "n:s1", "output": [],
                 "cost": {"amount": "0.0051", "currency": "USD"}}}}},
     "projection": {"complete": True, "reasons": []}})
# Entity times (§3.2): createdAt from the creating entry's at, updatedAt from the latest entry that
# changed the entity; an entry without at, or one rejected whole, sets nothing.
times_log = [header()] + entries(
    {"sessionUpdate": "agent_message", "messageId": "n:m1", "content": []},
    {"sessionUpdate": "agent_message_chunk", "messageId": "n:m1", "content": tpart("a")},
    {"sessionUpdate": "agent_message_chunk", "messageId": "n:m1", "delta": {"text": "b"}},
    {"sessionUpdate": "agent_message_chunk", "messageId": "n:m1", "content": tpart("c"), "delta": {"text": "d"}},
    {"sessionUpdate": "agent_message", "messageId": "n:m2", "content": []})
for e, at in zip(times_log[1:], ["2026-12-08T10:00:00Z", "2026-12-08T10:00:05.5Z", None, "2026-12-08T10:09:00Z", None]):
    if at:
        e["at"] = at
vec("entity-times",
    "An entity's createdAt is the at of the entry that created it and its updatedAt the at of the latest entry that changed it; an entry without at, or one rejected whole, sets neither.",
    ["§3.2"], times_log,
    {"state": {"entities": {"message": {
        "n:m1": {"messageId": "n:m1", "content": [tpart("ab")], "createdAt": "2026-12-08T10:00:00Z", "updatedAt": "2026-12-08T10:00:05.5Z"},
        "n:m2": {"messageId": "n:m2", "content": []}}}},
     "losses": [{"kind": "invalid", "refs": [ref("message", "n:m1")]}], "schemaInvalidEntries": [4]})
# Data leaving the machine (§9.1.1), options by effect (§9.1), and an expiry (§9).
release = {"title": "Send data to a remote service?",
           "subject": {"type": "data_release", "destination": "api.example.org", "categories": ["email address", "file contents"], "count": 3},
           "options": [{"optionId": "masked", "name": "Send masked", "kind": "allow_once", "effect": "allow_modified"},
                       {"optionId": "original", "name": "Send as is", "kind": "allow_once", "effect": "allow"},
                       {"optionId": "no", "name": "Do not send", "kind": "reject_once"}]}
vec("data-release-request",
    "A permission for data leaving the machine names where it goes, what kinds and how many; its options say their effect; it expires at a time.",
    ["§9", "§9.1", "§9.1.1"],
    [header()] + entries({"sessionUpdate": "request_update", "requestId": "n:r5", "type": "permission", "revision": 1,
                          "status": "pending", "permission": release, "expiresAt": "2026-12-08T10:05:00Z"}),
    {"state": {"entities": {"request": {"n:r5": {"requestId": "n:r5", "type": "permission", "revision": 1, "status": "pending",
        "permission": release, "expiresAt": "2026-12-08T10:05:00Z"}}}},
     "projection": {"complete": True, "reasons": []}})
# Media whose bytes the host holds outside the log, by digest (§6.1).
held = {"type": "image", "media": {"mime_type": "image/png", "filename": "shot.png"}, "extra": {"agentwire": {"note": "kept"}}}
held_meta = {"sha256": "c" * 64, "size": 48213}
vec("media-held-by-host",
    "An image without data, url or file id whose meta gives its digest is held by the host: it enters the history without its bytes, and the projection says where with external_content.",
    ["§6.1", "§16.1", "§16.6"],
    [header()] + entries(turn_start("n:t1", "n:u1"),
        {"sessionUpdate": "user_message", "messageId": "n:u1", "delivery": "prompt", "deliveryState": "delivered",
         "content": [tpart("What is this?"), part(held, meta=held_meta)]}),
    {"projection": {"messages": [{"role": "user", "parts": [text("What is this?"),
        dict(held, extra={"agentwire": dict(held_meta, note="kept")})]}], "complete": False,
                    "reasons": [{"code": "external_content", "ref": ref("message", "n:u1")}]}})
vec("media-without-bytes-or-digest",
    "An image with neither bytes nor a digest says nothing of where its bytes are: it is not external content.",
    ["§6.1"],
    [header()] + entries(turn_start("n:t1", "n:u1"),
        {"sessionUpdate": "user_message", "messageId": "n:u1", "delivery": "prompt", "deliveryState": "delivered",
         "content": [part(held)]}),
    {"projection": {"messages": [{"role": "user", "parts": [held]}], "complete": True, "reasons": []}})
# What the history's messages cannot say in modelwire's terms, in extra.agentwire (§16.1).
vec("history-model-and-stopped",
    "An answer cut short by a cancel and kept in context is marked stopped in the history, and each assistant message names the model that produced it: its message's own, else its step's.",
    ["§6.3", "§16.1"],
    [header()] + entries(turn_start("n:t1", "n:u1"), prompt("n:u1", "Write a story"),
        step("n:s1", "n:t1", status="running", model="model-a"),
        {"sessionUpdate": "agent_message", "messageId": "n:a1", "stepId": "n:s1", "status": "cancelled",
         "cancelledKept": True, "content": [tpart("Once upon")]},
        step("n:s1", "n:t1", status="cancelled", output=[href("message", "n:a1")]),
        turn_start("n:t2", "n:u2"), prompt("n:u2", "Go on"),
        step("n:s2", "n:t2", status="running", model="model-alias"),
        {"sessionUpdate": "agent_message", "messageId": "n:a2", "stepId": "n:s2", "status": "final", "model": "model-b",
         "content": [tpart("a time")]},
        step("n:s2", "n:t2", status="completed", output=[href("message", "n:a2")])),
    {"projection": complete(user_msg("Write a story"),
        dict(asst(text("Once upon")), extra={"agentwire": {"model": "model-a", "stopped": True}}),
        user_msg("Go on"),
        dict(asst(text("a time")), extra={"agentwire": {"model": "model-b"}}))})
# A terminal's end, where it has no exit status (§8).
vec("terminal-status",
    "A background terminal cancelled, and one whose end is unknown, close without an exit status: later output is late, and the final status does not go back.",
    ["§8"],
    [header()] + entries(
        {"sessionUpdate": "terminal_update", "terminalId": "n:x1", "command": "serve", "status": "running"},
        {"sessionUpdate": "terminal_update", "terminalId": "n:x1", "status": "cancelled"},
        {"sessionUpdate": "terminal_output_chunk", "terminalId": "n:x1", "data": "late"},
        {"sessionUpdate": "terminal_update", "terminalId": "n:x2", "command": "watch", "status": "interrupted"},
        {"sessionUpdate": "terminal_update", "terminalId": "n:x1", "status": "running"},
        {"sessionUpdate": "terminal_output_chunk", "terminalId": "n:x1", "data": "after"}),
    {"state": {"entities": {"terminal": {
        "n:x1": {"terminalId": "n:x1", "command": "serve", "status": "cancelled"},
        "n:x2": {"terminalId": "n:x2", "command": "watch", "status": "interrupted"}}}},
     "losses": [{"kind": "late_chunk", "refs": [ref("terminal", "n:x1")]}, {"kind": "conflict", "refs": [ref("terminal", "n:x1")]},
                {"kind": "late_chunk", "refs": [ref("terminal", "n:x1")]}]})
other_ref = {"kind": "message", "id": "n:u9", "sessionId": "n:other-session"}
vec("cross-session-reference",
    "A reference into another session is not resolved to a same-id entity of this log.",
    ["§16.1"],
    [header()] + entries(turn_start("n:t1", "n:u1"), prompt("n:u1", "Hi"),
        {"sessionUpdate": "user_message", "messageId": "n:u9", "content": [tpart("local")], "delivery": "queued", "deliveryState": "pending"},
        step("n:s1", "n:t1", status="completed", inputs=[{"ref": other_ref}], output=[])),
    {"projection": incomplete("missing_reference", other_ref, [user_msg("Hi")])})
vec("part-specific-inputs",
    "Inputs naming parts of one message contribute those parts, in listed order; a repeated part is a conflict.",
    ["§16.1", "§16.2"],
    [header()] + entries(turn_start("n:t1", "n:u1"), prompt("n:u1", "Hi"),
        {"sessionUpdate": "user_message", "messageId": "n:u2", "content": [tpart("A"), tpart("B")], "delivery": "steer", "deliveryState": "delivered"},
        step("n:s1", "n:t1", status="completed", output=[],
             inputs=[href("message", "n:u2", part=1), href("message", "n:u2", part=0), href("message", "n:u2", part=1)])),
    {"projection": complete(user_msg("Hi"), {"role": "user", "parts": [text("B"), text("A")]}),
     "losses": [{"kind": "conflict", "refs": [ref("step", "n:s1")]}]})

# ================================================================== content fidelity (finding 4)
vec("freeform-tool-input",
    "A freeform tool's input is restored into ToolCall.Input, not into arguments.",
    ["§7.5", "§16.1"],
    [header()] + entries(turn_start("n:t1", "n:u1"), prompt("n:u1", "Patch it"), step("n:s1", "n:t1", status="running"),
        {"sessionUpdate": "tool_call_update", "toolCallId": "n:c1", "name": "apply_patch", "status": "pending", "stepId": "n:s1",
         "input": "*** Begin Patch", "modelPart": {"type": "tool_call", "tool_call": {"id": "c1", "name": "apply_patch", "arguments": None, "freeform": True}}},
        step("n:s1", "n:t1", status="completed", output=[href("toolCall", "n:c1")])),
    {"projection": complete(user_msg("Patch it"), asst({"type": "tool_call", "tool_call": {
        "id": "c1", "name": "apply_patch", "arguments": None, "freeform": True, "input": "*** Begin Patch"}}))})
vec("server-tool-call",
    "A server tool keeps its own Parts: its call with the input restored, then its result, both in the assistant's message.",
    ["§7.5", "§16.1"],
    [header()] + entries(turn_start("n:t1", "n:u1"), prompt("n:u1", "Search"), step("n:s1", "n:t1", status="running"),
        {"sessionUpdate": "tool_call_update", "toolCallId": "n:w1", "name": "web_search", "kind": "search", "status": "completed",
         "stepId": "n:s1", "input": {"query": "x"},
         "modelPart": {"type": "server_tool_call", "server_tool_call": {"id": "w1", "name": "web_search", "input": None}},
         "modelResultPart": {"type": "server_tool_result", "server_tool_result": {"call_id": "w1", "name": "web_search",
                             "type": "web_search_tool_result", "content": [{"url": "https://example.com"}]}}},
        answer("n:a1", "n:s1", "Found it."),
        step("n:s1", "n:t1", status="completed", output=[href("toolCall", "n:w1"), href("message", "n:a1")])),
    {"projection": complete(user_msg("Search"), asst(
        {"type": "server_tool_call", "server_tool_call": {"id": "w1", "name": "web_search", "input": {"query": "x"}}},
        {"type": "server_tool_result", "server_tool_result": {"call_id": "w1", "name": "web_search", "type": "web_search_tool_result",
                                                              "content": [{"url": "https://example.com"}]}},
        text("Found it.")))})
vec("explicit-empty-output",
    "A step with output: [] produced nothing; it is not a missing output.",
    ["§16.1"],
    [header()] + entries(turn_start("n:t1", "n:u1"), prompt("n:u1", "Hi"), step("n:s1", "n:t1", status="completed", output=[])),
    {"projection": complete(user_msg("Hi"))})
vec("seq-order-fallback",
    "A step without output whose codec states that log order is model order takes its entities by createdSeq.",
    ["§5.5", "§16.1"],
    [header()] + entries(turn_start("n:t1", "n:u1"), prompt("n:u1", "Hi"),
        step("n:s1", "n:t1", status="running", seqOrderIsModelOrder=True),
        {"sessionUpdate": "agent_thought", "messageId": "n:r1", "status": "final", "stepId": "n:s1",
         "content": [part({"type": "reasoning", "reasoning": {"text": "think"}})]},
        answer("n:a1", "n:s1", "Hello"), step("n:s1", "n:t1", status="completed")),
    {"projection": complete(user_msg("Hi"), asst({"type": "reasoning", "reasoning": {"text": "think"}}, text("Hello")))})
two_part = turn("n:t1", "n:u1", "one", "n:s1", "n:a1", "x")
two_part[3] = {"sessionUpdate": "agent_message", "messageId": "n:a1", "status": "final", "stepId": "n:s1", "content": [tpart("x"), tpart("y")]}
vec("compaction-retains-multipart-message",
    "A retained reference to a whole message keeps every part of it.",
    ["§12"],
    [header()] + entries(*two_part, compaction(replaces={"through": href("message", "n:a1")}, retained=[href("message", "n:a1")])),
    {"projection": complete(user_msg("Summary of turn one."), asst(text("x"), text("y")))})

# ================================================================== fold correctness (finding 7)
vec("out-of-order-seq",
    "An entry whose seq is lower than the last applied one is a conflict and is not applied.",
    ["§3.4"],
    [header()] + [{"seq": "1", "update": {"sessionUpdate": "session_info_update", "title": "one"}},
                  {"seq": "3", "update": {"sessionUpdate": "session_info_update", "title": "three"}},
                  {"seq": "2", "update": {"sessionUpdate": "session_info_update", "title": "two"}}],
    {"state": {"session": {"sessionId": SID, "title": "three"}}, "authoritative": False, "losses": [{"kind": "seq_conflict"}]})
vec("numeric-equivalent-duplicate",
    "An entry repeated with 1.0 where it had 1 is the same canonical entry: a duplicate, not a conflict.",
    ["§3.1", "§3.4"],
    None,
    {"logLines": [json.dumps(header()),
                  '{"seq": "1", "update": {"sessionUpdate": "session_info_update", "tools": [{"name": "t", "inputSchema": {"maxItems": 1}}]}}',
                  '{"update": {"tools": [{"inputSchema": {"maxItems": 1.0}, "name": "t"}], "sessionUpdate": "session_info_update"}, "seq": "1"}'],
     "state": {"session": {"sessionId": SID, "tools": [{"name": "t", "inputSchema": {"maxItems": 1}}]}}})
vec("unicode-escaped-duplicate",
    "An entry repeated with escaped Unicode and other key order is the same canonical entry.",
    ["§3.1", "§3.4"],
    None,
    {"logLines": [json.dumps(header()),
                  '{"seq": "1", "update": {"sessionUpdate": "session_info_update", "title": "café €"}}'.replace("\\u00e9", "é").replace("\\u20ac", "€"),
                  '{"update": {"title": "caf\\u00e9 \\u20ac", "sessionUpdate": "session_info_update"}, "seq": "1"}'],
     "state": {"session": {"sessionId": SID, "title": "café €"}}})
vec("pending-input-replacement",
    "A tool call's input may be replaced while it is pending, and is set once after.",
    ["§3.2", "§7"],
    [header()] + entries(
        {"sessionUpdate": "tool_call_update", "toolCallId": "n:c1", "status": "pending", "input": {"a": 1}},
        {"sessionUpdate": "tool_call_update", "toolCallId": "n:c1", "input": {"a": 2}},
        {"sessionUpdate": "tool_call_update", "toolCallId": "n:c1", "status": "in_progress"},
        {"sessionUpdate": "tool_call_update", "toolCallId": "n:c1", "input": {"a": 3}}),
    {"state": {"entities": {"toolCall": {"n:c1": {"toolCallId": "n:c1", "status": "in_progress", "input": {"a": 2}}}}},
     "losses": [{"kind": "conflict", "refs": [ref("toolCall", "n:c1")]}]})
vec("whole-plan-replacement-clears",
    "A whole plan replacement replaces every field: an earlier explanation and removal do not survive it.",
    ["§10"],
    [header()] + entries(
        {"sessionUpdate": "plan_update", "planId": "n:p1", "type": "items", "entries": [], "explanation": "E"},
        {"sessionUpdate": "plan_removed", "planId": "n:p1"},
        {"sessionUpdate": "plan_update", "planId": "n:p1", "type": "items", "entries": [{"content": "a", "status": "pending"}]}),
    {"state": {"entities": {"plan": {"n:p1": {"planId": "n:p1", "type": "items", "complete": True,
                                              "entries": [{"content": "a", "status": "pending"}]}}}}})
vec("detail-type-change-conflict",
    "A detail patch with another type is a conflict and is not applied.",
    ["§7.3"],
    [header()] + entries(
        {"sessionUpdate": "tool_call_update", "toolCallId": "n:c1", "status": "pending", "detail": {"type": "command", "command": "ls"}},
        {"sessionUpdate": "tool_call_update", "toolCallId": "n:c1", "detail": {"type": "read", "path": "/w/a"}}),
    {"state": {"entities": {"toolCall": {"n:c1": {"toolCallId": "n:c1", "status": "pending", "detail": {"type": "command", "command": "ls"}}}}},
     "losses": [{"kind": "conflict", "refs": [ref("toolCall", "n:c1")]}]})
vec("unknown-nested-field",
    "An unknown field nested in a known object makes the projection incomplete; it is kept in place.",
    ["§16.4", "§19"],
    [header()] + entries(turn_start("n:t1", "n:u1"),
        {**prompt("n:u1", "Hi"), "content": [{"kind": "part", "part": text("Hi"), "futureField": 1}]}),
    {"state": {"entities": {"message": {"n:u1": {"messageId": "n:u1", "delivery": "prompt", "deliveryState": "delivered",
                                                 "content": [{"kind": "part", "part": text("Hi"), "futureField": 1}]}}}},
     "projection": incomplete("unknown_update", ref("message", "n:u1"), [user_msg("Hi")])})
vec("unknown-chunk-field",
    "An unknown field on a chunk update is kept in the log and makes the projection incomplete.",
    ["§16.4"],
    [header()] + entries({"sessionUpdate": "agent_message_chunk", "messageId": "n:a1", "content": tpart("x"), "futureChunkField": True}),
    {"projection": incomplete("unknown_update", ref("message", "n:a1"))})

# ================================================================== bounds (finding 2)
vec("eviction-and-tombstones",
    "Past the live-entity bound the oldest live entity is evicted; a later chunk for it is dropped, never recreating it.",
    ["§20.5", "§20.7"],
    [header()] + entries(*[{"sessionUpdate": "agent_message_chunk", "messageId": f"n:a{i}", "content": tpart(str(i))} for i in (1, 2, 3)],
                         {"sessionUpdate": "agent_message_chunk", "messageId": "n:a1", "content": tpart("more")}),
    {"limits": {"LiveEntities": 2},
     "state": {"entities": {"message": {"n:a2": {"messageId": "n:a2", "content": [tpart("2")]},
                                        "n:a3": {"messageId": "n:a3", "content": [tpart("3")]}}}},
     "losses": [{"kind": "resource_exhausted", "refs": [ref("message", "n:a1")]},
                {"kind": "resource_exhausted", "refs": [ref("message", "n:a1")]}]})
vec("loss-record-summary",
    "Past the loss-record bound, the last record summarizes the rest with a count.",
    ["§20.5"],
    [header()] + entries(*[{"sessionUpdate": "tool_call_update", "toolCallId": "d:x", "status": "pending"} for _ in range(4)]),
    {"limits": {"LossRecords": 2}, "schemaInvalidEntries": [1, 2, 3, 4],
     "losses": [{"kind": "invalid"}, {"kind": "summarized", "count": 3}]})
deep = {"sessionUpdate": "raw", "codec": "test", "type": "deep", "affectsHistory": False,
        "data": {"a": {"b": {"c": {"d": {"e": {"f": 1}}}}}}}
vec("entry-over-depth-bound",
    "An entry nested deeper than the depth bound is rejected before it is stored.",
    ["§20.7"],
    [header()] + entries(deep),
    {"limits": {"JSONDepth": 5}, "losses": [{"kind": "resource_exhausted"}]})
over_chunks = [{"sessionUpdate": "agent_message_chunk", "messageId": "n:a1", "content": tpart(s)} for s in ("aaaa", "bbbb", "cccc")]
acc = [tpart("aaaa"), tpart("bbbb")]
vec("accumulated-content-omitted",
    "Semantic content over its bound is omitted, never cut; the entity becomes incomplete and later chunks are dropped.",
    ["§20.2", "§20.7"],
    [header()] + entries(*over_chunks),
    {"limits": {"AccumulatedContent": 80},
     "state": {"entities": {"message": {"n:a1": {"messageId": "n:a1", "incomplete": True,
         "omitted": [{"field": "content", "bytesAtLeast": len(jcs.canonical_bytes(acc))}]}}}},
     "losses": [{"kind": "omitted", "refs": [ref("message", "n:a1")]}]})
vec("terminal-output-keeps-tail",
    "Terminal output over its bound keeps its tail and records the cut.",
    ["§20.1"],
    [header()] + entries({"sessionUpdate": "terminal_update", "terminalId": "n:x1", "command": "make"},
                         {"sessionUpdate": "terminal_output_chunk", "terminalId": "n:x1", "data": "0123456789abcdef"}),
    {"limits": {"Output": 8},
     "state": {"entities": {"terminal": {"n:x1": {"terminalId": "n:x1", "command": "make", "output": "89abcdef",
                                                  "truncated": [{"field": "output", "originalBytes": 16}]}}}}})

# ================================================================== checkpoints (finding 5)
bad_meta1, bad_meta2 = checkpoint_parts("n:cp5", "10", cp_state, [{"message": {"n:u1": u1}}, {"message": {"n:a1": a1}}])
bad_meta2 = dict(bad_meta2, parts=3)
vec("checkpoint-part-metadata-mismatch",
    "Parts that disagree on their metadata make the checkpoint unusable.",
    ["§20.6"],
    [header(truncatedBefore="11"), {"seq": "11", "update": bad_meta1}, {"seq": "12", "update": bad_meta2}],
    {"authoritative": False, "losses": [{"kind": "unreadable"}]})
rep1, _ = checkpoint_parts("n:cp6", "10", cp_state, [{"message": {"n:u1": u1}}, {"message": {"n:a1": a1}}])
vec("checkpoint-repeated-part",
    "A part number that repeats makes the checkpoint unusable; it does not overwrite.",
    ["§20.6"],
    [header(truncatedBefore="11"), {"seq": "11", "update": rep1}, {"seq": "12", "update": dict(rep1, state={"entities": {}})}],
    {"authoritative": False, "losses": [{"kind": "unreadable"}]})
broken, _ = checkpoint_parts("n:cp7", "10", cp_state, [{"message": {"n:u1": u1}}, {"message": {"n:a1": a1}}])
(whole,) = checkpoint_parts("n:cp8", "10", cp_state, [{"message": {"n:u1": u1, "n:a1": a1}}])
vec("checkpoint-fallback",
    "An unusable checkpoint is reported and the reader falls back to the next usable one.",
    ["§20.6"],
    [header(truncatedBefore="11"), {"seq": "11", "update": broken}, {"seq": "12", "update": whole}],
    {"state": {"entities": {"message": {"n:u1": u1, "n:a1": a1}}}, "losses": [{"kind": "unreadable"}]})
saved_state = dict(cp_state, entities={"message": {"n:u1": u1}},
                   losses=[{"kind": "conflict", "refs": [ref("toolCall", "n:c0")]}],
                   reasons=[{"code": "unknown_update", "ref": ref("message", "n:u1")}])
(sv,) = checkpoint_parts("n:cp9", "10", saved_state, [{"message": {"n:u1": u1}}])
vec("checkpoint-saved-losses-and-reasons",
    "Losses and reasons saved in a checkpoint, with their refs, are the restored reader's own.",
    ["§20.6"],
    [header(truncatedBefore="11"), {"seq": "11", "update": sv}],
    {"projection": {"complete": False, "reasons": [{"code": "unknown_update", "ref": ref("message", "n:u1")}]},
     "losses": [{"kind": "conflict", "refs": [ref("toolCall", "n:c0")]}]})
eq_entries = entries(prompt("n:u1", "Hi"), {"sessionUpdate": "test_future_update"},
                     {"sessionUpdate": "tool_call_update", "toolCallId": "n:c1", "name": "read", "status": "pending"},
                     {"sessionUpdate": "tool_call_update", "toolCallId": "n:c1", "name": "grep"})
eq_u1 = {"messageId": "n:u1", "content": [tpart("Hi")], "delivery": "prompt", "deliveryState": "delivered", "createdSeq": "1"}
eq_c1 = {"toolCallId": "n:c1", "name": "read", "status": "pending", "createdSeq": "3"}
eq_state = {"session": {"sessionId": SID}, "entities": {"message": {"n:u1": eq_u1}, "toolCall": {"n:c1": eq_c1}},
            "requires": [], "authoritative": True, "reasons": [{"code": "unknown_update"}],
            "losses": [{"kind": "conflict", "refs": [ref("toolCall", "n:c1")]}], "tombstones": [], "pendingChildren": []}
eq1, eq2 = checkpoint_parts("n:cp10", "4", eq_state, [{"message": {"n:u1": eq_u1}}, {"toolCall": {"n:c1": eq_c1}}])
vec("checkpoint-full-result-equivalence",
    "Folding from the start and restoring from the checkpoint give the same whole result: state, projection, losses, authority.",
    ["§20.6"],
    [header()] + eq_entries + [{"seq": "5", "update": eq1},
                               {"seq": "6", "update": {"sessionUpdate": "tool_call_update", "toolCallId": "n:c1", "status": "in_progress"}},
                               {"seq": "7", "update": eq2}],
    {"checkpointEquivalence": True,
     "state": {"entities": {"message": {"n:u1": eq_u1}, "toolCall": {"n:c1": dict(eq_c1, status="in_progress")}}},
     "losses": [{"kind": "conflict", "refs": [ref("toolCall", "n:c1")]}]})


# ================================================================== review 4
def omitted_rec(field, value):
    b = jcs.canonical_bytes(value)
    return {"field": field, "bytes": len(b), "sha256": hashlib.sha256(b).hexdigest()}
def restoring_log(entities_state, extra=None, after=(), cp_id="n:cpR"):
    st = {"session": {"sessionId": SID}, "entities": entities_state, "requires": [], "authoritative": True,
          "reasons": [], "losses": [], "tombstones": [], "pendingChildren": []}
    st.update(extra or {})
    (part,) = checkpoint_parts(cp_id, "10", st, [entities_state])
    return [header(truncatedBefore="11"), {"seq": "11", "update": part}] + list(after)

# ---- finding 2: omissions and invalid semantic fields leave the history incomplete
big_sp = {"mode": "append", "content": [tpart("x" * 200)]}
vec("session-system-prompt-omitted",
    "A system prompt over its bound is omitted and the session is incomplete: the projection says so.",
    ["§20.2", "§16.1"],
    [header()] + entries({"sessionUpdate": "session_info_update", "systemPrompt": big_sp}, turn_start("n:t1", "n:u1"), prompt("n:u1", "Hi")),
    {"limits": {"SemanticJSON": 50},
     "state": {"session": {"sessionId": SID, "incomplete": True, "omitted": [omitted_rec("systemPrompt", big_sp)]}},
     "projection": incomplete("incomplete_entity", ref("session", SID), [user_msg("Hi")]),
     "losses": [{"kind": "omitted", "refs": [ref("session", SID)]}]})
vec("incomplete-compaction",
    "An incomplete compaction makes the projection incomplete even when it can be applied.",
    ["§12", "§16.1"],
    [header()] + entries(*two_turns, compaction(incomplete=True)),
    {"projection": {"complete": False, "reasons": [{"code": "incomplete_entity", "ref": ref("compaction", "n:k1")}]}})
vec("invalid-semantic-field-incomplete",
    "A semantic field rejected as invalid leaves its entity incomplete, and the projection says so.",
    ["§3.2", "§20.2"],
    [header()] + entries(turn_start("n:t1", "n:u1"),
        {"sessionUpdate": "user_message", "messageId": "n:u1", "content": "not a list", "delivery": "prompt", "deliveryState": "delivered"}),
    {"schemaInvalidEntries": [2],
     "state": {"entities": {"message": {"n:u1": {"messageId": "n:u1", "delivery": "prompt", "deliveryState": "delivered", "incomplete": True}}}},
     "projection": incomplete("incomplete_entity", ref("message", "n:u1"), []),
     "losses": [{"kind": "invalid", "refs": [ref("message", "n:u1")]}]})
vec("invalid-step-inputs-incomplete",
    "A step whose inputs were rejected as invalid is incomplete.",
    ["§3.2", "§20.2"],
    [header()] + entries(turn_start("n:t1", "n:u1"), prompt("n:u1", "Hi"),
        step("n:s1", "n:t1", status="completed", inputs="bad", output=[])),
    {"schemaInvalidEntries": [3],
     "projection": incomplete("incomplete_entity", ref("step", "n:s1"), [user_msg("Hi")]),
     "losses": [{"kind": "invalid", "refs": [ref("step", "n:s1")]}]})
vec("invalid-display-field-keeps-history-complete",
    "A display field rejected as invalid is a loss, but the history stays complete.",
    ["§3.2"],
    [header()] + entries(*tool_turn_start(), {"sessionUpdate": "tool_call_update", "toolCallId": "n:c1", "title": 7}),
    {"schemaInvalidEntries": [6],
     "projection": complete(user_msg("Read a"), asst(TOOL_CALL_PART)),
     "losses": [{"kind": "invalid", "refs": [ref("toolCall", "n:c1")]}]})
vec("rejected-update-data-lost",
    "An update rejected whole (an invalid id) makes the projection incomplete.",
    ["§20.7"],
    [header()] + entries(turn_start("n:t1", "n:u1"), prompt("n:u1", "Hi"),
        {"sessionUpdate": "user_message", "messageId": "bad id", "content": [tpart("lost")]}),
    {"schemaInvalidEntries": [3], "projection": incomplete("data_lost", messages=[user_msg("Hi")]),
     "losses": [{"kind": "invalid"}]})

# ---- finding 6: whole and part references to one message overlap
two_entries = {"sessionUpdate": "user_message", "messageId": "n:u2", "content": [tpart("A"), tpart("B")],
               "delivery": "steer", "deliveryState": "delivered"}
for name, inputs, parts, steps in [
    ("whole-then-part", [href("message", "n:u2"), href("message", "n:u2", part=0)], ["A", "B"], 1),
    ("part-then-whole", [href("message", "n:u2", part=0), href("message", "n:u2")], ["A", "B"], 1),
]:
    vec("overlapping-refs-" + name,
        "A whole-message reference and a part reference to the same message enter each entry once; the overlap is a conflict.",
        ["§16.1", "§16.2"],
        [header()] + entries(turn_start("n:t1", "n:u1"), prompt("n:u1", "Hi"), two_entries,
            step("n:s1", "n:t1", status="completed", output=[], inputs=inputs)),
        {"projection": complete(user_msg("Hi"), {"role": "user", "parts": [text(p) for p in parts]}),
         "losses": [{"kind": "conflict", "refs": [ref("step", "n:s1")]}]})
vec("overlapping-refs-across-steps",
    "An entry that entered before one step does not enter again when a later step lists the whole message.",
    ["§16.2"],
    [header()] + entries(turn_start("n:t1", "n:u1"), prompt("n:u1", "Hi"), two_entries,
        step("n:s1", "n:t1", status="completed", output=[], inputs=[href("message", "n:u2", part=1)]),
        step("n:s2", "n:t1", status="completed", output=[], inputs=[href("message", "n:u2")])),
    {"projection": complete(user_msg("Hi"), {"role": "user", "parts": [text("B")]}, {"role": "user", "parts": [text("A")]}),
     "losses": [{"kind": "conflict", "refs": [ref("step", "n:s2")]}]})

# ---- finding 7: output truncation records
vec("truncated-record-without-original",
    "A truncation record that does not state the original size stays unknown when more output is cut.",
    ["§20.1"],
    [header()] + entries({"sessionUpdate": "terminal_update", "terminalId": "n:x1", "output": "abc", "truncated": [{"field": "output"}]},
                         {"sessionUpdate": "terminal_output_chunk", "terminalId": "n:x1", "data": "0123456789"}),
    {"limits": {"Output": 8},
     "state": {"entities": {"terminal": {"n:x1": {"terminalId": "n:x1", "output": "23456789", "truncated": [{"field": "output"}]}}}}})
vec("output-snapshot-replaces-accounting",
    "An authoritative output snapshot over the bound is counted on its own, not added to earlier appends.",
    ["§3.3", "§20.1"],
    [header()] + entries({"sessionUpdate": "terminal_update", "terminalId": "n:x1", "command": "make"},
                         {"sessionUpdate": "terminal_output_chunk", "terminalId": "n:x1", "data": "0123456789abcdef"},
                         {"sessionUpdate": "terminal_update", "terminalId": "n:x1", "output": "ABCDEFGHIJKL"}),
    {"limits": {"Output": 8},
     "state": {"entities": {"terminal": {"n:x1": {"terminalId": "n:x1", "command": "make", "output": "EFGHIJKL",
                                                  "truncated": [{"field": "output", "originalBytes": 12}]}}}}})

# ---- finding 8: malformed checkpoints with valid digests
bad_u1 = dict(u1)
vec("checkpoint-future-position",
    "A checkpoint whose part comes at or before its own asOfSeq claims a future position and is not usable.",
    ["§20.6"],
    [header(truncatedBefore="11"), {"seq": "11", "update": checkpoint_parts("n:cpF", "20", dict(cp_state, entities={"message": {"n:u1": u1}}), [{"message": {"n:u1": u1}}])[0]}],
    {"authoritative": False, "losses": [{"kind": "unreadable"}]})
vec("checkpoint-wrong-session",
    "A checkpoint of another session is not usable.",
    ["§20.6"],
    restoring_log({"message": {"n:u1": u1}}, extra={"session": {"sessionId": "n:other"}}),
    {"authoritative": False, "losses": [{"kind": "unreadable"}]})
vec("checkpoint-key-not-id",
    "A checkpoint entity stored under a key other than its id is not usable.",
    ["§20.6"],
    restoring_log({"message": {"n:x": u1}}),
    {"authoritative": False, "losses": [{"kind": "unreadable"}]})
vec("checkpoint-invalid-entity",
    "A checkpoint entity that breaks its state schema is not usable.",
    ["§20.6"],
    restoring_log({"message": {"n:u1": dict(u1, status=5)}}),
    {"schemaInvalidEntries": [1], "authoritative": False, "losses": [{"kind": "unreadable"}]})
vec("checkpoint-created-after-position",
    "A checkpoint entity created after the checkpoint's position is not usable.",
    ["§20.6"],
    restoring_log({"message": {"n:u1": dict(u1, createdSeq="12")}}),
    {"authoritative": False, "losses": [{"kind": "unreadable"}]})

# ---- finding 3: every bound, on ordinary updates and on restoration
def bound_vec(name, limits, description, ordinary, restored, spec=("§20.7",)):
    """ordinary: (entries, expect); restored: (entities_state, extra, after, expect) or None."""
    log, exp = ordinary
    full = [x if ("update" in x and "seq" in x) else {"seq": str(i), "update": x} for i, x in enumerate(log, 1)]
    vec("bound-" + name, description + " (ordinary update)", list(spec), [header()] + full, dict(exp, limits=limits))
    if restored:
        ents, extra, after, rexp = restored
        vec("bound-" + name + "-restored", description + " (restored checkpoint)", list(spec) + ["§20.6"],
            restoring_log(ents, extra, after), dict(rexp, limits=limits))

long_text = [tpart("x" * 20)]
m_long = {"messageId": "n:m1", "content": long_text, "createdSeq": "1"}
bound_vec("text-part", {"TextPart": 10}, "A text Part over its bound is omitted, never cut",
    ([{"sessionUpdate": "user_message", "messageId": "n:m1", "content": long_text}],
     {"state": {"entities": {"message": {"n:m1": {"messageId": "n:m1", "incomplete": True, "omitted": [omitted_rec("content", long_text)]}}}},
      "losses": [{"kind": "omitted", "refs": [ref("message", "n:m1")]}]}),
    ({"message": {"n:m1": m_long}}, None, [],
     {"state": {"entities": {"message": {"n:m1": {"messageId": "n:m1", "createdSeq": "1", "incomplete": True,
                                                  "omitted": [omitted_rec("content", long_text)]}}}},
      "losses": [{"kind": "omitted", "refs": [ref("message", "n:m1")]}]}))
long_reason = [part({"type": "reasoning", "reasoning": {"text": "y" * 20}})]
bound_vec("reasoning-text", {"TextPart": 10}, "A reasoning Part's text over the text bound is omitted",
    ([{"sessionUpdate": "agent_thought", "messageId": "n:r1", "content": long_reason}],
     {"state": {"entities": {"message": {"n:r1": {"messageId": "n:r1", "incomplete": True, "omitted": [omitted_rec("content", long_reason)]}}}},
      "losses": [{"kind": "omitted", "refs": [ref("message", "n:r1")]}]}),
    None)
image = [part({"type": "image", "media": {"mime_type": "image/png", "data": "aGVsbG8gd29ybGQh"}})]
bound_vec("inline-media", {"InlineMedia": 8}, "Inline media over its bound (decoded) is omitted",
    ([{"sessionUpdate": "user_message", "messageId": "n:m1", "content": image}],
     {"state": {"entities": {"message": {"n:m1": {"messageId": "n:m1", "incomplete": True, "omitted": [omitted_rec("content", image)]}}}},
      "losses": [{"kind": "omitted", "refs": [ref("message", "n:m1")]}]}),
    ({"message": {"n:m1": {"messageId": "n:m1", "content": image, "createdSeq": "1"}}}, None, [],
     {"state": {"entities": {"message": {"n:m1": {"messageId": "n:m1", "createdSeq": "1", "incomplete": True,
                                                  "omitted": [omitted_rec("content", image)]}}}},
      "losses": [{"kind": "omitted", "refs": [ref("message", "n:m1")]}]}))
acc_list = [tpart("a" * 30), tpart("b" * 30)]
bound_vec("accumulated-content", {"AccumulatedContent": 80}, "A content list over the accumulated bound is omitted",
    ([{"sessionUpdate": "agent_message", "messageId": "n:a1", "content": acc_list}],
     {"state": {"entities": {"message": {"n:a1": {"messageId": "n:a1", "incomplete": True, "omitted": [omitted_rec("content", acc_list)]}}}},
      "losses": [{"kind": "omitted", "refs": [ref("message", "n:a1")]}]}),
    ({"message": {"n:a1": {"messageId": "n:a1", "content": acc_list, "createdSeq": "1"}}}, None, [],
     {"state": {"entities": {"message": {"n:a1": {"messageId": "n:a1", "createdSeq": "1", "incomplete": True,
                                                  "omitted": [omitted_rec("content", acc_list)]}}}},
      "losses": [{"kind": "omitted", "refs": [ref("message", "n:a1")]}]}))
big_input = {"path": "x" * 40}
bound_vec("semantic-json", {"SemanticJSON": 20}, "A tool input over the semantic bound is omitted",
    ([{"sessionUpdate": "tool_call_update", "toolCallId": "n:c1", "status": "pending", "input": big_input}],
     {"state": {"entities": {"toolCall": {"n:c1": {"toolCallId": "n:c1", "status": "pending", "incomplete": True,
                                                   "omitted": [omitted_rec("input", big_input)]}}}},
      "losses": [{"kind": "omitted", "refs": [ref("toolCall", "n:c1")]}]}),
    ({"toolCall": {"n:c1": {"toolCallId": "n:c1", "status": "pending", "input": big_input, "createdSeq": "1"}}}, None, [],
     {"state": {"entities": {"toolCall": {"n:c1": {"toolCallId": "n:c1", "status": "pending", "createdSeq": "1", "incomplete": True,
                                                   "omitted": [omitted_rec("input", big_input)]}}}},
      "losses": [{"kind": "omitted", "refs": [ref("toolCall", "n:c1")]}]}))
bound_vec("semantic-json-dispatched", {"SemanticJSON": 20}, "A dispatched input over the semantic bound is omitted, never cut",
    ([{"sessionUpdate": "tool_call_update", "toolCallId": "n:c1", "status": "pending", "dispatchedInput": big_input}],
     {"state": {"entities": {"toolCall": {"n:c1": {"toolCallId": "n:c1", "status": "pending", "incomplete": True,
                                                   "omitted": [omitted_rec("dispatchedInput", big_input)]}}}},
      "losses": [{"kind": "omitted", "refs": [ref("toolCall", "n:c1")]}]}),
    None, spec=("§7", "§20.2", "§20.7"))
big_perm2 = {"options": [{"optionId": "deny", "name": "D" * 60, "kind": "reject_once"}]}
other_perm = {"options": [{"optionId": "a", "name": "A" * 60, "kind": "allow_always"}]}
omit_log = lambda then: [header()] + entries(permission_asked(permission=big_perm2),
    {"sessionUpdate": "request_update", "requestId": "n:r2", "revision": 1, "permission": then})
vec("request-omitted-value-refilled",
    "A permission omitted at the bounds and sent again under the same revision is compared with the omission's digest: the same value is no conflict (still over the bound, it is omitted again).",
    ["§9.3", "§20.2"], omit_log(big_perm2),
    {"limits": {"SemanticJSON": 80},
     "losses": [{"kind": "omitted", "refs": [ref("request", "n:r2")]}, {"kind": "omitted", "refs": [ref("request", "n:r2")]}]})
vec("request-omitted-value-replaced",
    "A permission omitted at the bounds and replaced by another under the same revision is a conflict: the request stays incomplete, and no allow option enters.",
    ["§9.3", "§20.2", "§17"], omit_log(other_perm),
    {"limits": {"SemanticJSON": 80},
     "state": {"entities": {"request": {"n:r2": dict({k: v for k, v in permission_state().items() if k != "permission"},
        incomplete=True, omitted=[omitted_rec("permission", big_perm2)])}}},
     "losses": [{"kind": "omitted", "refs": [ref("request", "n:r2")]}, {"kind": "conflict", "refs": [ref("request", "n:r2")]}]})
big_perm = {"title": "t", "options": [{"optionId": "o" * 30, "name": "allow", "kind": "allow_once"}]}
bound_vec("semantic-json-request", {"SemanticJSON": 40}, "A permission over the semantic bound is omitted and its request incomplete",
    ([{"sessionUpdate": "request_update", "requestId": "n:q1", "type": "permission", "status": "pending", "revision": 1, "permission": big_perm}],
     {"state": {"entities": {"request": {"n:q1": {"requestId": "n:q1", "type": "permission", "status": "pending", "revision": 1,
                                                  "incomplete": True, "omitted": [omitted_rec("permission", big_perm)]}}}},
      "losses": [{"kind": "omitted", "refs": [ref("request", "n:q1")]}]}),
    None)
raw_out = {"out": "x" * 20}
raw_text = json.dumps(raw_out, separators=(",", ":"))
bound_vec("display-json", {"DisplayJSON": 10}, "A raw output over the display bound becomes a JSON string of its head",
    ([{"sessionUpdate": "tool_call_update", "toolCallId": "n:c1", "status": "completed", "rawOutput": raw_out}],
     {"state": {"entities": {"toolCall": {"n:c1": {"toolCallId": "n:c1", "status": "completed", "rawOutput": raw_text[:10],
                                                   "truncated": [{"field": "rawOutput", "originalBytes": len(raw_text)}]}}}}}),
    ({"toolCall": {"n:c1": {"toolCallId": "n:c1", "status": "completed", "rawOutput": raw_out, "createdSeq": "1"}}}, None, [],
     {"state": {"entities": {"toolCall": {"n:c1": {"toolCallId": "n:c1", "status": "completed", "createdSeq": "1", "rawOutput": raw_text[:10],
                                                   "truncated": [{"field": "rawOutput", "originalBytes": len(raw_text)}]}}}}}))
bound_vec("output", {"Output": 8}, "Command output over its bound keeps its tail",
    ([{"sessionUpdate": "tool_call_update", "toolCallId": "n:c1", "status": "completed", "detail": {"type": "command", "command": "make", "output": "0123456789abcdef"}}],
     {"state": {"entities": {"toolCall": {"n:c1": {"toolCallId": "n:c1", "status": "completed",
         "detail": {"type": "command", "command": "make", "output": "89abcdef"},
         "truncated": [{"field": "detail.output", "originalBytes": 16}]}}}}}),
    ({"terminal": {"n:x1": {"terminalId": "n:x1", "output": "0123456789abcdef", "exitStatus": {"exitCode": 0}, "createdSeq": "1"}}}, None, [],
     {"state": {"entities": {"terminal": {"n:x1": {"terminalId": "n:x1", "exitStatus": {"exitCode": 0}, "createdSeq": "1", "output": "89abcdef",
                                                   "truncated": [{"field": "output", "originalBytes": 16}]}}}}}))
three_entries = [{"content": c, "status": "pending"} for c in ("a", "b", "c")]
bound_vec("list-entries", {"ListEntries": 2}, "A plan with more entries than the list bound has its entries omitted",
    ([{"sessionUpdate": "plan_update", "planId": "n:p1", "type": "items", "entries": three_entries}],
     {"state": {"entities": {"plan": {"n:p1": {"planId": "n:p1", "type": "items", "complete": True, "incomplete": True,
                                               "omitted": [omitted_rec("entries", three_entries)]}}}},
      "losses": [{"kind": "omitted", "refs": [ref("plan", "n:p1")]}]}),
    ({"plan": {"n:p1": {"planId": "n:p1", "type": "items", "complete": True, "entries": three_entries, "createdSeq": "1"}}}, None, [],
     {"state": {"entities": {"plan": {"n:p1": {"planId": "n:p1", "type": "items", "complete": True, "createdSeq": "1", "incomplete": True,
                                               "omitted": [omitted_rec("entries", three_entries)]}}}},
      "losses": [{"kind": "omitted", "refs": [ref("plan", "n:p1")]}]}))
opts = [{"id": f"o{i}", "name": f"O{i}", "type": "boolean", "currentValue": True} for i in range(3)]
bound_vec("list-entries-display", {"ListEntries": 2}, "A display list over the list bound is cut to its first entries",
    ([{"sessionUpdate": "config_option_update", "configOptions": opts}],
     {"state": {"session": {"sessionId": SID, "configOptions": opts[:2], "truncated": [{"field": "configOptions", "originalCount": 3}]}}}),
    None)
items3 = [{"type": "content", "content": tpart(s)} for s in ("1", "2", "3")]
bound_vec("tool-content-items", {"ToolContentItems": 2}, "A tool call's display content is cut to its first items",
    ([{"sessionUpdate": "tool_call_update", "toolCallId": "n:c1", "status": "pending", "content": items3}],
     {"state": {"entities": {"toolCall": {"n:c1": {"toolCallId": "n:c1", "status": "pending", "content": items3[:2],
                                                   "truncated": [{"field": "content", "originalCount": 3}]}}}}}),
    ({"toolCall": {"n:c1": {"toolCallId": "n:c1", "status": "pending", "content": items3, "createdSeq": "1"}}}, None, [],
     {"state": {"entities": {"toolCall": {"n:c1": {"toolCallId": "n:c1", "status": "pending", "createdSeq": "1", "content": items3[:2],
                                                   "truncated": [{"field": "content", "originalCount": 3}]}}}}}))
bound_vec("encoded-update", {"EncodedUpdate": 300}, "An entry over the encoded-update bound is rejected before decoding",
    ([turn_start("n:t1", "n:u1"), prompt("n:u1", "Hi"), {"sessionUpdate": "session_info_update", "title": "x" * 400}],
     {"projection": incomplete("data_lost", messages=[user_msg("Hi")]), "losses": [{"kind": "resource_exhausted"}]}),
    ({"message": {"n:m1": {"messageId": "n:m1", "content": [tpart("x" * 400)], "createdSeq": "1"}}}, None, [],
     {"authoritative": False, "losses": [{"kind": "resource_exhausted"}]}))
bound_vec("object-keys", {"ObjectKeys": 6}, "An entry with more keys in an object than the key bound is rejected",
    ([{"sessionUpdate": "raw", "codec": "test", "type": "k", "data": {k: 1 for k in "abcdefg"}, "affectsHistory": False}],
     {"losses": [{"kind": "resource_exhausted"}]}),
    ({"message": {"n:m1": {"messageId": "n:m1", "content": [tpart("x")], "createdSeq": "1"}}}, None, [],
     {"authoritative": False, "losses": [{"kind": "resource_exhausted"}]}))
bound_vec("json-depth", {"JSONDepth": 4}, "An entry nested deeper than the depth bound is rejected",
    ([{"sessionUpdate": "raw", "codec": "test", "type": "d", "data": {"a": {"b": {"c": 1}}}, "affectsHistory": False}],
     {"losses": [{"kind": "resource_exhausted"}]}),
    ({"message": {"n:m1": {"messageId": "n:m1", "content": [tpart("x")], "createdSeq": "1"}}}, None, [],
     {"authoritative": False, "losses": [{"kind": "resource_exhausted"}]}))
live3 = {f"n:a{i}": {"messageId": f"n:a{i}", "content": [tpart(str(i))], "createdSeq": str(i)} for i in (1, 2, 3)}
bound_vec("live-entities", {"LiveEntities": 2}, "Past the live-entity bound the oldest live entity is evicted",
    ([{"sessionUpdate": "agent_message_chunk", "messageId": f"n:a{i}", "content": tpart(str(i))} for i in (1, 2, 3)],
     {"state": {"entities": {"message": {k: {kk: vv for kk, vv in v.items() if kk != "createdSeq"} for k, v in live3.items() if k != "n:a1"}}},
      "projection": {"complete": False, "reasons": [{"code": "data_lost", "ref": ref("message", "n:a1")}]},
      "losses": [{"kind": "resource_exhausted", "refs": [ref("message", "n:a1")]}]}),
    ({"message": live3}, None, [],
     {"state": {"entities": {"message": {k: v for k, v in live3.items() if k != "n:a1"}}},
      "projection": {"complete": False, "reasons": [{"code": "data_lost", "ref": ref("message", "n:a1")}]},
      "losses": [{"kind": "resource_exhausted", "refs": [ref("message", "n:a1")]}]}))
bound_vec("tombstones", {"Tombstones": 1, "LiveEntities": 1}, "Past the tombstone bound the reader stops: state is no longer authoritative",
    ([{"sessionUpdate": "agent_message_chunk", "messageId": f"n:a{i}", "content": tpart(str(i))} for i in (1, 2, 3)],
     {"authoritative": False, "losses": [{"kind": "resource_exhausted", "refs": [ref("message", "n:a1")]},
                                         {"kind": "resource_exhausted", "refs": [ref("message", "n:a2")]},
                                         {"kind": "resource_exhausted"}]}),
    ({"message": {"n:u1": u1}}, {"tombstones": [ref("message", "n:z1"), ref("message", "n:z2")]}, [],
     {"authoritative": False, "losses": [{"kind": "resource_exhausted"}]}))
bound_vec("loss-records", {"LossRecords": 2}, "Past the loss-record bound the last record summarizes the rest",
    ([{"sessionUpdate": "tool_call_update", "toolCallId": "d:x", "status": "pending"} for _ in range(3)],
     {"schemaInvalidEntries": [1, 2, 3], "losses": [{"kind": "invalid"}, {"kind": "summarized", "count": 2}]}),
    ({"message": {"n:u1": u1}}, {"losses": [{"kind": "dropped"}, {"kind": "dropped"}, {"kind": "dropped"}]}, [],
     {"losses": [{"kind": "dropped"}, {"kind": "summarized", "count": 2}]}))
bound_vec("duplicate-window", {"DuplicateWindow": 1}, "A repeated entry outside the duplicate window cannot be shown to be one: a conflict",
    ([{"sessionUpdate": "session_info_update", "title": "a"}, {"sessionUpdate": "session_info_update", "title": "b"},
      {"seq": "1", "update": {"sessionUpdate": "session_info_update", "title": "a"}}],
     {"authoritative": False, "losses": [{"kind": "seq_conflict"}]}),
    ({"message": {"n:u1": u1}}, None, [{"seq": "5", "update": {"sessionUpdate": "session_info_update", "title": "old"}}],
     {"authoritative": False, "losses": [{"kind": "seq_conflict"}]}))
bound_vec("memory-budget", {"MemoryBudget": 1}, "With nothing left to evict under the memory budget the reader stops",
    ([{"sessionUpdate": "agent_message_chunk", "messageId": "n:a1", "content": tpart("x")}],
     {"authoritative": False, "losses": [{"kind": "resource_exhausted", "refs": [ref("message", "n:a1")]}, {"kind": "resource_exhausted"}]}),
    ({"message": {"n:u1": u1}}, None, [],
     {"authoritative": False, "losses": [{"kind": "unreadable"}, {"kind": "resource_exhausted"}]}))

vec("duplicate-member-names-unreadable",
    "An entry with two members of one name is not I-JSON: it is unreadable, not folded with one of the values.",
    ["§3.1", "§20.7"],
    None,
    {"logLines": [json.dumps(header()),
                  '{"seq": "1", "update": {"sessionUpdate": "session_info_update", "title": "a", "title": "b"}}'],
     "schemaInvalidEntries": [1],
     "state": {"session": {"sessionId": SID}},
     "losses": [{"kind": "unreadable"}]})


# ================================================================== review 5
# ---- nested bounds: within SemanticJSON, over a bound inside
nested_sp = {"mode": "append", "content": [tpart("x" * 20)]}
bound_vec("nested-text-in-system-prompt", {"TextPart": 10}, "A text Part inside a system prompt is held to the text bound",
    ([{"sessionUpdate": "session_info_update", "systemPrompt": nested_sp}],
     {"state": {"session": {"sessionId": SID, "incomplete": True, "omitted": [omitted_rec("systemPrompt", nested_sp)]}},
      "losses": [{"kind": "omitted", "refs": [ref("session", SID)]}]}),
    ({"message": {"n:u1": u1}}, {"session": {"sessionId": SID, "systemPrompt": nested_sp}}, [],
     {"state": {"session": {"sessionId": SID, "incomplete": True, "omitted": [omitted_rec("systemPrompt", nested_sp)]},
                "entities": {"message": {"n:u1": u1}}},
      "losses": [{"kind": "omitted", "refs": [ref("session", SID)]}]}))
media_result = {"call_id": "c1", "content": [{"type": "image", "media": {"mime_type": "image/png", "data": "aGVsbG8gd29ybGQh"}}]}
bound_vec("nested-media-in-result", {"InlineMedia": 8}, "Inline media inside a tool result is held to the media bound",
    ([{"sessionUpdate": "tool_call_update", "toolCallId": "n:c1", "status": "completed", "result": media_result}],
     {"state": {"entities": {"toolCall": {"n:c1": {"toolCallId": "n:c1", "status": "completed", "incomplete": True,
                                                   "omitted": [omitted_rec("result", media_result)]}}}},
      "losses": [{"kind": "omitted", "refs": [ref("toolCall", "n:c1")]}]}),
    ({"toolCall": {"n:c1": {"toolCallId": "n:c1", "status": "completed", "result": media_result, "createdSeq": "1"}}}, None, [],
     {"state": {"entities": {"toolCall": {"n:c1": {"toolCallId": "n:c1", "status": "completed", "createdSeq": "1", "incomplete": True,
                                                   "omitted": [omitted_rec("result", media_result)]}}}},
      "losses": [{"kind": "omitted", "refs": [ref("toolCall", "n:c1")]}]}))
repl = [{"role": "user", "parts": [text("a"), text("b"), text("c")]}]
bound_vec("nested-list-in-replacement", {"ListEntries": 2}, "A list inside a compaction's replacement is held to the list bound",
    ([{"sessionUpdate": "compaction_update", "compactionId": "n:k1", "status": "completed", "replacement": repl}],
     {"state": {"entities": {"compaction": {"n:k1": {"compactionId": "n:k1", "status": "completed", "incomplete": True,
                                                     "omitted": [omitted_rec("replacement", repl)]}}}},
      "losses": [{"kind": "omitted", "refs": [ref("compaction", "n:k1")]}]}),
    ({"compaction": {"n:k1": {"compactionId": "n:k1", "status": "completed", "replacement": repl, "createdSeq": "1"}}}, None, [],
     {"state": {"entities": {"compaction": {"n:k1": {"compactionId": "n:k1", "status": "completed", "createdSeq": "1", "incomplete": True,
                                                     "omitted": [omitted_rec("replacement", repl)]}}}},
      "losses": [{"kind": "omitted", "refs": [ref("compaction", "n:k1")]}]}))
exp_content = [{"kind": "resource_link", "link": {"uri": "file:///w/b", "name": "b"}, "delivery": "expanded",
                "expansion": [text("1"), text("2"), text("3")]}]
bound_vec("nested-expansion-list", {"ListEntries": 2}, "A resource link's expansion is held to the list bound",
    ([{"sessionUpdate": "user_message", "messageId": "n:m1", "content": exp_content}],
     {"state": {"entities": {"message": {"n:m1": {"messageId": "n:m1", "incomplete": True, "omitted": [omitted_rec("content", exp_content)]}}}},
      "losses": [{"kind": "omitted", "refs": [ref("message", "n:m1")]}]}),
    ({"message": {"n:m1": {"messageId": "n:m1", "content": exp_content, "createdSeq": "1"}}}, None, [],
     {"state": {"entities": {"message": {"n:m1": {"messageId": "n:m1", "createdSeq": "1", "incomplete": True,
                                                  "omitted": [omitted_rec("content", exp_content)]}}}},
      "losses": [{"kind": "omitted", "refs": [ref("message", "n:m1")]}]}))

# ---- display-list cuts, ordinary and restored
matches3 = [{"path": f"/w/{i}"} for i in range(3)]
bound_vec("detail-matches-cut", {"ListEntries": 2}, "A command's matches are a display list, cut to their first entries",
    ([{"sessionUpdate": "tool_call_update", "toolCallId": "n:c1", "status": "completed", "detail": {"type": "search", "query": "q", "scope": "files", "matches": matches3}}],
     {"state": {"entities": {"toolCall": {"n:c1": {"toolCallId": "n:c1", "status": "completed",
         "detail": {"type": "search", "query": "q", "scope": "files", "matches": matches3[:2]},
         "truncated": [{"field": "detail.matches", "originalCount": 3}]}}}}}),
    ({"toolCall": {"n:c1": {"toolCallId": "n:c1", "status": "completed", "createdSeq": "1",
                            "detail": {"type": "search", "query": "q", "scope": "files", "matches": matches3}}}}, None, [],
     {"state": {"entities": {"toolCall": {"n:c1": {"toolCallId": "n:c1", "status": "completed", "createdSeq": "1",
         "detail": {"type": "search", "query": "q", "scope": "files", "matches": matches3[:2]},
         "truncated": [{"field": "detail.matches", "originalCount": 3}]}}}}}))
changes3 = [{"operation": "modify", "path": f"/w/{i}"} for i in range(3)]
bound_vec("detail-changes-cut", {"ListEntries": 2}, "A file change's changes are a display list, cut to their first entries",
    ([{"sessionUpdate": "tool_call_update", "toolCallId": "n:c1", "status": "completed", "detail": {"type": "file_change", "changes": changes3}}],
     {"state": {"entities": {"toolCall": {"n:c1": {"toolCallId": "n:c1", "status": "completed",
         "detail": {"type": "file_change", "changes": changes3[:2]}, "truncated": [{"field": "detail.changes", "originalCount": 3}]}}}}}),
    None)
actions3 = [{"type": "read", "command": f"cat {i}"} for i in range(3)]
bound_vec("detail-actions-cut", {"ListEntries": 2}, "A command's actions are a display list, cut to their first entries",
    ([{"sessionUpdate": "tool_call_update", "toolCallId": "n:c1", "status": "completed", "detail": {"type": "command", "command": "x", "actions": actions3}}],
     {"state": {"entities": {"toolCall": {"n:c1": {"toolCallId": "n:c1", "status": "completed",
         "detail": {"type": "command", "command": "x", "actions": actions3[:2]}, "truncated": [{"field": "detail.actions", "originalCount": 3}]}}}}}),
    None)
locs3 = [{"path": f"/w/{i}"} for i in range(3)]
bound_vec("locations-cut", {"ListEntries": 2}, "A tool call's locations are a display list, cut to their first entries",
    ([{"sessionUpdate": "tool_call_update", "toolCallId": "n:c1", "status": "pending", "locations": locs3}],
     {"state": {"entities": {"toolCall": {"n:c1": {"toolCallId": "n:c1", "status": "pending", "locations": locs3[:2],
                                                   "truncated": [{"field": "locations", "originalCount": 3}]}}}}}),
    ({"toolCall": {"n:c1": {"toolCallId": "n:c1", "status": "pending", "locations": locs3, "createdSeq": "1"}}}, None, [],
     {"state": {"entities": {"toolCall": {"n:c1": {"toolCallId": "n:c1", "status": "pending", "createdSeq": "1", "locations": locs3[:2],
                                                   "truncated": [{"field": "locations", "originalCount": 3}]}}}}}))
cmds3 = [{"name": f"c{i}", "description": "d"} for i in range(3)]
bound_vec("commands-cut", {"ListEntries": 2}, "The session's commands are a display list, cut to their first entries",
    ([{"sessionUpdate": "available_commands_update", "availableCommands": cmds3}],
     {"state": {"session": {"sessionId": SID, "commands": cmds3[:2], "truncated": [{"field": "commands", "originalCount": 3}]}}}),
    ({"message": {"n:u1": u1}}, {"session": {"sessionId": SID, "commands": cmds3}}, [],
     {"state": {"session": {"sessionId": SID, "commands": cmds3[:2], "truncated": [{"field": "commands", "originalCount": 3}]}}}))
vec("bound-list-entries-display-restored",
    "Restored config options are a display list, cut to their first entries.",
    ["§20.7", "§20.6"],
    restoring_log({"message": {"n:u1": u1}}, extra={"session": {"sessionId": SID, "configOptions": opts}}),
    {"limits": {"ListEntries": 2},
     "state": {"session": {"sessionId": SID, "configOptions": opts[:2], "truncated": [{"field": "configOptions", "originalCount": 3}]}}})

# ---- the budget is measured in canonical bytes
jcs_msg = {"messageId": "n:j1", "content": [part({"type": "text", "text": " " * 10, "citations": [{"type": "url", "start": 1.0}]})]}
jcs_state = dict(jcs_msg, createdSeq="1")
jcs_used = 64 + len(jcs.canonical_bytes({"sessionId": SID})) + len(jcs.canonical_bytes(jcs_state))
jcs_entry = {"sessionUpdate": "user_message", **jcs_msg}
vec("budget-measured-canonically-fits",
    "The budget counts canonical bytes: U+2028 as three bytes and 1.0 as 1, so an entity at exactly the budget fits.",
    ["§3.1", "§20.7"],
    [header()] + entries(jcs_entry),
    {"limits": {"MemoryBudget": jcs_used}, "state": {"entities": {"message": {"n:j1": jcs_state}}}})
vec("budget-measured-canonically-over",
    "One byte less than the canonical size of what is retained evicts the entity.",
    ["§3.1", "§20.7"],
    [header()] + entries(jcs_entry),
    {"limits": {"MemoryBudget": jcs_used - 1}, "state": {"entities": {"message": {}}},
     "losses": [{"kind": "resource_exhausted", "refs": [ref("message", "n:j1")]}]})

# ---- a part arriving after its checkpoint was settled
vec("checkpoint-late-part",
    "A part of a checkpoint that was already checked arrives later: it starts a new assembly, which is not usable.",
    ["§20.6"],
    [header()] + entries(*start_log) + [{"seq": "2", "update": {"sessionUpdate": "agent_message", "messageId": "n:a1", "content": [tpart("x")]}},
                                        {"seq": "3", "update": g1}, {"seq": "4", "update": g1}],
    {"losses": [{"kind": "unreadable"}]})

# ---- reasons are bounded in projections and restorations
vec("projection-reasons-bounded",
    "Past the bound, a projection keeps a reason without its ref, once per code.",
    ["§16.6", "§20.7"],
    [header()] + entries(*[{"sessionUpdate": "tool_call_update", "toolCallId": f"n:c{i}", "status": "completed",
                            "result": {"call_id": f"c{i}"}} for i in (1, 2, 3)]),
    {"limits": {"LossRecords": 1},
     "projection": {"complete": False, "reasons": [{"code": "unknown_delivery", "ref": ref("toolCall", "n:c1")}, {"code": "unknown_delivery"}]}})
vec("restored-reasons-bounded",
    "Reasons restored from a checkpoint go through the same bound.",
    ["§20.6", "§20.7"],
    restoring_log({"message": {"n:u1": u1}}, extra={"reasons": [{"code": "unknown_update", "ref": ref("message", f"n:x{i}")} for i in (1, 2, 3)]}),
    {"limits": {"LossRecords": 1},
     "projection": {"complete": False, "reasons": [{"code": "unknown_update", "ref": ref("message", "n:x1")}, {"code": "unknown_update"}]}})


# ================================================================== review 6
# ---- arbitrary JSON in semantic values is not read as Parts, and no property name is exempt
typed_input = {"type": "note", "text": "y" * 20}
vec("tool-input-with-type-key-kept",
    "Tool arguments with a type and a long text are arbitrary JSON, not a Part: the text bound does not apply.",
    ["§20.7"],
    [header()] + entries({"sessionUpdate": "tool_call_update", "toolCallId": "n:c1", "status": "pending", "input": typed_input}),
    {"limits": {"TextPart": 10},
     "state": {"entities": {"toolCall": {"n:c1": {"toolCallId": "n:c1", "status": "pending", "input": typed_input}}}}})
raw_input = {"raw": [1, 2, 3], "extra": {"items": [1, 2, 3]}}
vec("tool-input-list-under-raw-bounded",
    "A list inside tool arguments is held to the list bound whatever its property name, raw and extra included.",
    ["§20.7"],
    [header()] + entries({"sessionUpdate": "tool_call_update", "toolCallId": "n:c1", "status": "pending", "input": raw_input}),
    {"limits": {"ListEntries": 2},
     "state": {"entities": {"toolCall": {"n:c1": {"toolCallId": "n:c1", "status": "pending", "incomplete": True,
                                                  "omitted": [omitted_rec("input", raw_input)]}}}},
     "losses": [{"kind": "omitted", "refs": [ref("toolCall", "n:c1")]}]})

# ---- held entries count in canonical form while restoring
held_update = {"sessionUpdate": "agent_message", "messageId": "n:a1", "status": "final"}
held_canon = jcs.canonical_bytes({"seq": "12", "update": held_update})
rp1, rp2 = checkpoint_parts("n:cpH", "10", cp_state, [{"message": {"n:u1": u1}}, {"message": {"n:a1": a1}}])
estimate = 64 * 4 + 2 * len(jcs.canonical_bytes(cp_state)) + 2 * len(held_canon) + 1000
budget = 3 * estimate
pad = " " * (4 * budget)
padded = '{"seq": "12",' + pad + '"update": ' + json.dumps(held_update) + "}"
reformatted = '{ "update" : {"status":"final","messageId":"n:a1","sessionUpdate":"agent_message"},' + pad + ' "seq":"12" }'
vec("replay-budget-counts-canonical-held-entries",
    "Entries held while restoring count in canonical form: whitespace does not use the budget, a reformatted copy is a "
    "duplicate, and the held entry is replayed after the checkpoint is restored.",
    ["§3.4", "§20.6", "§20.7"],
    None,
    {"logLines": [json.dumps(header(truncatedBefore="11")),
                  json.dumps({"seq": "11", "update": rp1}),
                  padded, reformatted,
                  json.dumps({"seq": "13", "update": rp2})],
     "limits": {"MemoryBudget": budget, "EncodedUpdate": 8 * budget},
     "state": {"entities": {"message": {"n:u1": u1, "n:a1": dict(a1, status="final")}}}})

# ------------------------------------------------------------------ context replacements (§6, §7.5)
vec("context-result-replaces-result",
    "A tool result the agent replaced in its context: the projection gives the replacement, the state keeps the original.",
    ["§7.5", "§16.1"],
    [header()] + entries(*tool_turn_start(), result(),
                         {"sessionUpdate": "tool_call_update", "toolCallId": "n:c1",
                          "contextResult": {"call_id": "c1", "content": [text("[elided]")]}},
                         step("n:s2", "n:t1", status="running", inputs=[href("toolCall", "n:c1")]),
                         answer("n:a2", "n:s2", "ok"),
                         step("n:s2", "n:t1", status="completed", output=[href("message", "n:a2")]),
                         turn_end("n:t1")),
    {"projection": complete(user_msg("Read a"), asst(TOOL_CALL_PART),
                            {"role": "tool", "parts": [{"type": "tool_result", "tool_result": {"call_id": "c1", "content": [text("[elided]")]}}]},
                            asst(text("ok")))})

vec("context-omitted-result",
    "A delivered tool result the agent later dropped from its context contributes nothing from then on; the step "
    "that listed it is not in conflict.",
    ["§7.5", "§16.1"],
    [header()] + entries(*tool_turn_start(), result(),
                         step("n:s2", "n:t1", status="running", inputs=[href("toolCall", "n:c1")]),
                         answer("n:a2", "n:s2", "ok"),
                         step("n:s2", "n:t1", status="completed", output=[href("message", "n:a2")]),
                         {"sessionUpdate": "tool_call_update", "toolCallId": "n:c1", "contextOmitted": True},
                         turn_end("n:t1")),
    {"projection": complete(user_msg("Read a"), asst(TOOL_CALL_PART), asst(text("ok")))})

vec("context-content-in-step-output",
    "An agent message the agent replaced in its context enters the step's output as the replacement.",
    ["§6", "§16.1"],
    [header()] + entries(turn_start("n:t1", "n:u1"), prompt("n:u1", "Hi"), step("n:s1", "n:t1", status="running"),
                         answer("n:a1", "n:s1", "a long answer"),
                         {"sessionUpdate": "agent_message", "messageId": "n:a1", "contextContent": [tpart("short")]},
                         step("n:s1", "n:t1", status="completed", output=[href("message", "n:a1")]), turn_end("n:t1")),
    {"projection": complete(user_msg("Hi"), asst(text("short")))})

# ------------------------------------------------------------------ unreported context (§16.7)
def injected(cid, native, content=None, **k):
    u = {"sessionUpdate": "injected_context_update", "contextId": cid, "nativeType": native, **k}
    if content is not None: u["content"] = content
    return u
ONE_TURN = turn("n:t1", "n:u1", "Hi", "n:s1", "n:a1", "Hello")
ONE_TURN_MSGS = [user_msg("Hi"), asst(text("Hello"))]

vec("unreported-from-header",
    "The codec's statement in the header reaches the projection, each value once and in code-point order. "
    "It does not make the projection incomplete.",
    ["§3.1", "§16.7"],
    [header(unreported=["system_prompt", "injected_context", "system_prompt"])] + entries(*ONE_TURN),
    {"projection": {**complete(*ONE_TURN_MSGS), "unreported": ["injected_context", "system_prompt"]}})

vec("injected-context-never-history",
    "An injected context with content is kept in the state but never enters the messages, wherever it stands; "
    "it adds injected_context to unreported and leaves the projection complete.",
    ["§16.1", "§16.7"],
    [header()] + entries(ONE_TURN[0], ONE_TURN[1],
                         injected("n:x1", "date", [tpart("Today is a synthetic day.")]),
                         *ONE_TURN[2:]),
    {"state": {"entities": {
        "turn": {"n:t1": {"turnId": "n:t1", "status": "completed", "promptMessageId": "n:u1", "stopReason": "end_turn"}},
        "message": {"n:u1": {"messageId": "n:u1", "content": [tpart("Hi")], "delivery": "prompt", "deliveryState": "delivered"},
                    "n:a1": {"messageId": "n:a1", "status": "final", "stepId": "n:s1", "content": [tpart("Hello")]}},
        "step": {"n:s1": {"stepId": "n:s1", "turnId": "n:t1", "status": "completed", "output": [href("message", "n:a1")]}},
        "injectedContext": {"n:x1": {"contextId": "n:x1", "nativeType": "date",
                                     "content": [tpart("Today is a synthetic day.")]}}}},
     "projection": {**complete(*ONE_TURN_MSGS), "unreported": ["injected_context"]}})

vec("injected-context-without-content",
    "An injected context whose content the source does not hold counts the same.",
    ["§16.7"],
    [header(unreported=["system_prompt"])] + entries(*ONE_TURN, injected("n:x1", "environment")),
    {"projection": {**complete(*ONE_TURN_MSGS), "unreported": ["injected_context", "system_prompt"]}})

vec("unreported-header-and-log-once",
    "A header that already states injected_context and an injected context in the log give the value once.",
    ["§16.7"],
    [header(unreported=["injected_context"])] + entries(*ONE_TURN, injected("n:x1", "date"), injected("n:x2", "date")),
    {"projection": {**complete(*ONE_TURN_MSGS), "unreported": ["injected_context"]}})

vec("unreported-empty-statement",
    "An empty list states that the agent adds nothing unreported: the projection carries it as an empty list.",
    ["§16.7"],
    [header(unreported=[])] + entries(*ONE_TURN),
    {"projection": {**complete(*ONE_TURN_MSGS), "unreported": []}})

vec("unreported-absent-without-statement",
    "Without a statement and without injected context, the projection has no unreported field (null in the "
    "expectation: the field must be absent).",
    ["§16.7"],
    [header()] + entries(*ONE_TURN),
    {"projection": {"complete": True, "reasons": [], "unreported": None}})

vec("injected-context-retracted",
    "A retracted injected context no longer counts.",
    ["§3.5", "§16.7"],
    [header()] + entries(*ONE_TURN, injected("n:x1", "date"),
                         {"sessionUpdate": "injected_context_update", "contextId": "n:x1",
                          "retracted": {"reason": "superseded"}}),
    {"projection": {"complete": True, "reasons": [], "unreported": None}})

# ------------------------------------------------------------------ write
os.makedirs(out, exist_ok=True)
for f in os.listdir(out):
    if f.endswith(".json"):
        os.remove(os.path.join(out, f))
for name, v in vectors.items():
    with open(os.path.join(out, name + ".json"), "w") as f:
        json.dump(v, f, indent=2, ensure_ascii=False)
        f.write("\n")
jcs_cases = [
    ("integer", "1"), ("trailing-zero", "1.0"), ("exponent", "1e2"), ("negative-zero", "-0"),
    ("small", "1.5e-7"), ("tiny-plain", "0.000001"), ("large-exponent", "1e21"), ("beyond-2-53", "9007199254740993"),
    ("long-integer", "123456789012345678901"), ("fraction", "0.1"), ("negative", "-12.5e3"),
    # Distinct inputs with one canonical form, so one digest (§9.3): an input digest is no commitment to
    # exact values.
    ("same-digest-a", '{"path": "a.txt", "offset": 9007199254740993}'),
    ("same-digest-b", '{"path": "a.txt", "offset": 9007199254740992}'),
    ("same-digest-c", '{"path": "a.txt", "offset": 123456789012345678901}'),
    ("same-digest-d", '{"path": "a.txt", "offset": 123456789012345680000}'),
    ("utf16-key-order", r'{"\u20ac": 1, "\ud83d\ude00": 2, "\ufb33": 3, "a": 4, "": 0}'),
    ("escapes", r'"\u0001\b\f\n\r\t\"\\/\u2028\u00e9"'),
    ("nested", '{"b": [1.0, {"y": null, "x": true}], "a": "z"}'),
]
jdir = os.path.join(os.path.dirname(out.rstrip("/")), "jcs")
os.makedirs(jdir, exist_ok=True)
import base64
jcs_rejected = [
    ("duplicate-name", b'{"a": 1, "a": 2}'),
    ("nested-duplicate-name", b'{"x": {"b": 1, "b": 1}}'),
    ("trailing-garbage", b'{"a": 1} garbage'),
    ("trailing-value", b'{"a": 1} {"b": 2}'),
    ("invalid-utf8", b'{"a": "\xff"}'.replace(b"\\xff", b"\xff")),
    ("lone-high-surrogate", b'"\\ud800"'.replace(b"\\\\", b"\\")),
    ("lone-low-surrogate", b'"\\udc00x"'.replace(b"\\\\", b"\\")),
    ("reversed-surrogates", b'"\\udc00\\ud800"'.replace(b"\\\\", b"\\")),
]
for n, raw in jcs_rejected:
    try:
        jcs.canonical_raw(raw)
    except ValueError:
        continue
    raise SystemExit(f"the Python reference accepts {n}")
out_cases = [{"name": n, "input": i, "canonical": jcs.canonical_text(i)} for n, i in jcs_cases]
out_cases += [{"name": n, "inputBase64": base64.b64encode(raw).decode(), "rejected": True} for n, raw in jcs_rejected]
with open(os.path.join(jdir, "vectors.json"), "w") as f:
    json.dump(out_cases, f, indent=2, ensure_ascii=False)
    f.write("\n")
print(len(vectors), "vectors,", len(jcs_cases), "JCS vectors")
