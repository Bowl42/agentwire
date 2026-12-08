#!/usr/bin/env python3
"""Generate schema/agentwire.schema.json from the definitions below.

The definitions follow spec/neutral.md; change both together. Usage: gen.py schema

Every entity kind is defined once, field by field with its class (neutral.md §3.2):
  id      required identity       link   optional identity (assignable once)
  once    set-once                patch  patchable            clear  clearable (takes null)
  pend    patchable while the entity is pending, set-once after
From that, the generator writes a <Kind>Patch schema (what updates carry) and a <Kind>State schema
(what the fold holds). The modelwire types come from schema/modelwire-neutral.schema.json, which
tools/mwschema generates from the pinned Go types.
"""
import json, os, sys

out = sys.argv[1]
MW = "modelwire-neutral.schema.json"
BASE = "https://github.com/Bowl42/agentwire/schema/"

def ref(n): return {"$ref": f"#/$defs/{n}"}
def mw(n): return {"$ref": f"{MW}#/$defs/{n}"}
def arr(x, **k): return {"type": "array", "items": x, **k}
def nullable(x): return {"anyOf": [x, {"type": "null"}]}
S = {"type": "string"}
B = {"type": "boolean"}
U = {"type": "integer", "minimum": 0}
I = {"type": "integer"}
NUM = {"type": "number"}
J = {}
def enum(*v, closed=False):
    s = {"type": "string", "maxLength": 255}
    if closed: s["enum"] = list(v)
    else: s["examples"] = list(v)
    return s
def obj(props, req=(), d=None):
    o = {"type": "object", "properties": props}
    if req: o["required"] = list(req)
    if d: o["description"] = d
    o["additionalProperties"] = True  # unknown neutral fields are kept where they are (§19)
    return o

defs = {}

# ---------------------------------------------------------------- primitives
defs["Id"] = {"anyOf": [
    {"type": "string", "pattern": "^n:[^\\x00-\\x1f\\x7f]{1,200}$"},
    {"type": "string", "pattern": "^d:[a-z2-7]{32}$"}],
    "description": "A persistent id (§2.3). The 200-byte bound of n: ids is checked by package validate (bytes, not characters)."}
defs["Seq"] = {"type": "string", "pattern": "^(0|[1-9][0-9]{0,19})$",
               "description": "Decimal uint64 (§3.1). The upper bound 18446744073709551615 is checked by package validate."}
defs["Time"] = {"type": "string", "format": "date-time"}
defs["Digest"] = {"type": "string", "pattern": "^[0-9a-f]{64}$"}
defs["EntityKind"] = enum("session", "turn", "step", "message", "toolCall", "terminal", "request", "plan",
                          "planEntry", "compaction", "hookRun", "injectedContext", "sessionMessage", "subagent",
                          closed=True)
defs["EntityRef"] = obj({"kind": ref("EntityKind"), "id": ref("Id"), "sessionId": ref("Id"), "planId": ref("Id")},
                        ["kind", "id"])
defs["HistoryRef"] = obj({"ref": ref("EntityRef"), "part": U}, ["ref"])
defs["Extra"] = {"type": "object", "additionalProperties": {"type": "object"},
                 "description": "Native leftovers by codec, then field (§19)."}
defs["NativeIdDigest"] = obj({"bytes": U, "sha256": ref("Digest")}, ["bytes", "sha256"])
defs["Native"] = obj({"codec": S, "id": {"anyOf": [{"type": "string", "maxLength": 1279}, ref("NativeIdDigest")]},
                      "correlation": {"anyOf": [S, I]}, "type": S, "idAbsent": B},
                     d="§2.3, §19. A native id over its bound is kept as {bytes, sha256}; idAbsent: the protocol sent no id.")
defs["Retracted"] = obj({"reason": S, "at": ref("Time")})
defs["Omitted"] = obj({"field": S, "reason": enum("bounds", "redacted"), "bytes": U, "bytesAtLeast": U,
                       "sha256": ref("Digest")}, ["field"])
defs["Truncated"] = obj({"field": S, "originalBytes": U, "originalCount": U}, ["field"])

# ---------------------------------------------------------------- shared value types
defs["ContentMeta"] = obj({"uri": S, "name": S, "title": S, "description": S, "size": U, "width": U, "height": U,
                           "sha256": ref("Digest"),
                           "annotations": {"type": "object", "description": "v1:Annotations"},
                           "embedded": enum("text", "blob", closed=True), "extra": ref("Extra")})
defs["ResourceLink"] = obj({"uri": S, "name": S, "title": S, "description": S, "mimeType": S, "size": U,
                            "annotations": {"type": "object", "description": "v1:Annotations"},
                            "extra": ref("Extra")}, ["uri", "name"])
defs["Content"] = {"oneOf": [
    obj({"kind": {"const": "part"}, "part": mw("Part"), "meta": ref("ContentMeta"), "extra": ref("Extra")}, ["kind", "part"]),
    obj({"kind": {"const": "resource_link"}, "link": ref("ResourceLink"),
         "delivery": enum("none", "expanded", closed=True), "expansion": arr(mw("Part")), "extra": ref("Extra")},
        ["kind", "link"])]}
defs["Implementation"] = obj({"name": S, "title": S, "version": S}, ["name"])
defs["StopReason"] = enum("end_turn", "max_tokens", "max_turn_requests", "refusal", "cancelled", "error",
                          "max_budget", "interrupted")
defs["ErrorInfo"] = obj({"message": S, "code": S, "model": mw("Error"),
                         "retry": obj({"attempt": U, "maxAttempts": U, "delayMs": U}),
                         "ref": ref("EntityRef"), "data": J}, ["message"])
defs["WorkState"] = obj({"state": enum("running", "cancelling", "idle", "requires_action", "unknown"),
                            "stopReason": ref("StopReason"), "error": ref("ErrorInfo"),
                            "background": arr(ref("EntityRef"))}, ["state"])
defs["ConfigOption"] = obj({"id": S, "name": S, "description": S,
                            "category": enum("mode", "model", "model_config", "speed", "thought_level"),
                            "type": enum("select", "boolean"), "currentValue": {"anyOf": [S, B]},
                            "options": {"type": "array", "description": "v1:SessionConfigSelectOptions"}},
                           ["id", "name", "type", "currentValue"], d="v1:SessionConfigOption; options may be absent (§4.3).")
defs["ModeState"] = obj({"currentModeId": S, "availableModes": {"type": "array", "description": "[v1:SessionMode]"}},
                        ["currentModeId"])
defs["Command"] = obj({"name": S, "description": S, "input": obj({"hint": S}),
                       "source": enum("builtin", "skill", "plugin", "mcp", "user", "project")}, ["name"])
defs["SystemPrompt"] = obj({"mode": enum("append", "override"), "content": arr(ref("Content"))}, ["mode", "content"])
defs["ToolInfo"] = obj({"name": S, "description": S, "server": S, "inputSchema": J}, ["name"])
defs["ForkedFrom"] = obj({"sessionId": ref("Id"), "kind": enum("fork", "branch", closed=True), "at": ref("EntityRef")},
                         ["sessionId", "kind"])
defs["Usage"] = obj({"used": U, "size": U, "cost": mw("Cost"), "total": mw("Usage"),
                     "byModel": {"type": "object", "additionalProperties": obj(
                         {"usage": mw("Usage"), "cost": mw("Cost"), "contextWindow": U, "maxOutputTokens": U})},
                     "rateLimits": arr(obj({"id": S, "usedPercent": NUM, "windowMinutes": U, "resetsAt": ref("Time"),
                                            "status": enum("ok", "warning", "reached")}, ["id"]))})
defs["Cancellation"] = obj({"requestedAt": ref("Time"), "by": enum("user", "client", "host", "agent"),
                            "actionId": S, "reason": S}, ["by"])
defs["OutputRef"] = ref("HistoryRef")
defs["ToolKind"] = enum("read", "edit", "delete", "move", "search", "execute", "think", "fetch", "switch_mode", "other")
defs["ToolCallStatus"] = enum("pending", "in_progress", "paused", "completed", "failed", "cancelled", "declined", "interrupted")
defs["FileChange"] = obj({"operation": enum("add", "delete", "modify", "move", "copy", "write"), "path": S, "oldPath": S,
                          "oldText": S, "newText": S, "patch": S,
                          "edits": arr(obj({"oldText": S, "newText": S, "replaceAll": B}, ["oldText", "newText"])),
                          "fileType": enum("text", "binary", "directory", "symlink")}, ["operation", "path"])
defs["CommandAction"] = obj({"type": enum("read", "list_files", "search", "unknown"), "command": S, "path": S, "query": S},
                            ["type", "command"])
defs["Detail"] = obj({
    "type": enum("command", "file_change", "read", "search", "fetch", "todo", "plan_exit", "question", "subagent",
                 "watch", "mcp", "tool"),
    "command": S, "argv": arr(S), "cwd": S, "background": B, "terminalId": ref("Id"), "output": S, "stdout": S, "stderr": S,
    "exitCode": I, "signal": S, "timedOut": B, "actions": arr(ref("CommandAction")), "changes": arr(ref("FileChange")),
    "path": S, "line": U, "limit": U, "query": S, "scope": enum("files", "content", "web"), "glob": S,
    "matches": arr(obj({"path": S, "line": U, "text": S, "url": S, "title": S})), "url": S, "prompt": S, "status": I,
    "contentType": S, "planId": ref("Id"), "modeId": S, "requestId": ref("Id"),
    "action": enum("spawn", "send", "wait", "resume", "interrupt", "close", "list"), "sessionIds": arr(ref("Id")),
    "agentType": S, "until": ref("Time"), "server": S, "tool": S},
    d="Patched field by field; type is set once (§7.3). Which fields go with which type is checked by the reducers.")
defs["ToolCallContent"] = {"oneOf": [
    obj({"type": {"const": "content"}, "content": ref("Content")}, ["type", "content"]),
    obj({"type": {"const": "diff"}, "path": S, "oldText": nullable(S), "newText": S}, ["type", "path", "newText"]),
    obj({"type": {"const": "terminal"}, "terminalId": ref("Id")}, ["type", "terminalId"]),
    obj({"type": {"const": "session"}, "sessionId": ref("Id")}, ["type", "sessionId"])]}
defs["PermissionOption"] = obj({"optionId": S, "name": S, "kind": enum("allow_once", "allow_always", "reject_once", "reject_always"),
                                "effect": enum("allow", "reject", "allow_modified", closed=True)},
                               ["optionId", "name", "kind"])
defs["Rule"] = obj({"optionId": S, "scope": enum("session", "project", "user"), "kind": S, "value": J},
                   ["optionId", "kind", "value"])
defs["Subject"] = obj({"type": enum("tool_call", "command", "network", "permissions", "data_release"), "toolCallId": ref("Id"), "command": S,
                       "cwd": S, "terminalId": ref("Id"), "host": S, "protocol": S, "permissions": J,
                       "destination": S, "categories": arr(S), "count": U}, ["type"])
defs["Permission"] = obj({"title": S, "description": S, "subject": ref("Subject"), "options": arr(ref("PermissionOption")),
                          "rules": arr(ref("Rule")), "reason": S, "paths": arr(S)})
defs["Question"] = obj({"id": S, "header": S, "question": S, "options": arr(obj({"label": S, "description": S}, ["label"])),
                        "multiSelect": B, "allowOther": B, "secret": B}, ["id", "question"])
defs["QuestionRequest"] = obj({"message": S, "mode": enum("form", "url"),
                               "schema": {"type": "object", "description": "v1:ElicitationSchema"}, "url": S,
                               "questions": arr(ref("Question"))}, ["message", "mode"])
defs["Answer"] = obj({"revision": U, "inputDigest": ref("Digest"), "acknowledged": B, "actionId": S,
                      "outcome": enum("selected", "cancelled", closed=True), "optionId": S, "message": S, "updatedInput": J,
                      "rules": arr(ref("Rule")), "interrupt": B, "action": enum("accept", "decline", "cancel"),
                      "content": {"type": "object", "additionalProperties": {"anyOf": [
                          {"type": "string"}, {"type": "number"}, {"type": "boolean"}, {"type": "array", "items": {"type": "string"}}]},
                          "description": "By question id or form property: a string, number or boolean, or strings for a multi-select (§9.2)."},
                      "notes": {"type": "object", "additionalProperties": {"type": "string"},
                                "description": "Free text the user adds beside a question's answer, by question id (§9.2)."}},
                     ["revision"])
defs["PlanEntry"] = obj({"id": ref("Id"), "content": S, "priority": enum("high", "medium", "low"),
                         "status": enum("pending", "in_progress", "completed"), "activeForm": S}, ["content", "status"])
defs["PlanEntryPatch"] = obj({"id": ref("Id"), "content": S, "priority": enum("high", "medium", "low"),
                              "status": enum("pending", "in_progress", "completed"), "activeForm": S}, ["id"],
                             d="An entry operation's entry (§10.1): the id and the fields it replaces.")
defs["Reason"] = obj({"code": enum("log_not_exact", "unknown_position", "unknown_delivery", "unknown_order",
                                   "reference_delivery", "missing_output", "output_ref_out_of_range",
                                   "compaction_unreconstructible", "cancelled_content", "incomplete_entity",
                                   "unknown_update", "required_feature", "not_authoritative", "data_lost", "missing_reference"),
                      "ref": ref("EntityRef")}, ["code"])
defs["UnreportedContext"] = enum("system_prompt", "tool_definitions", "injected_context")
defs["LossKind"] = enum("dropped", "omitted", "truncated", "unreconciled", "resource_exhausted", "unreadable",
                        "conflict", "invalid", "late_chunk", "seq_conflict", "checkpoint_refused", "summarized", "redacted")
defs["LossRecord"] = obj({"kind": ref("LossKind"), "refs": arr(ref("EntityRef")), "detail": S, "count": U}, ["kind"])

# ---------------------------------------------------------------- entity kinds
COMMON = [("native", ref("Native"), "once"), ("extra", ref("Extra"), "patch"), ("retracted", ref("Retracted"), "clear"),
          ("omitted", arr(ref("Omitted")), "patch"), ("truncated", arr(ref("Truncated")), "patch"),
          ("incomplete", B, "patch")]
KINDS = {}
def kind(name, idfield, fields):
    KINDS[name] = (idfield, fields + COMMON)

kind("session", "sessionId", [
    ("sessionId", ref("Id"), "id"), ("parentSessionId", ref("Id"), "link"), ("cwd", S, "clear"),
    ("additionalDirectories", arr(S), "clear"), ("title", S, "clear"), ("updatedAt", ref("Time"), "clear"),
    ("agent", ref("Implementation"), "once"), ("systemPrompt", ref("SystemPrompt"), "patch"),
    ("tools", arr(ref("ToolInfo")), "patch"), ("mcpServers", arr(obj({"name": S, "status": S}, ["name"])), "patch"),
    ("forkedFrom", ref("ForkedFrom"), "once"), ("agentType", S, "once"), ("unresolvedParent", J, "once"),
    # fields with their own updates (§4); in state only
    ("state", ref("WorkState"), "state"), ("configOptions", arr(ref("ConfigOption")), "state"),
    ("modes", ref("ModeState"), "state"), ("commands", arr(ref("Command")), "state"), ("usage", ref("Usage"), "state")])
kind("turn", "turnId", [
    ("turnId", ref("Id"), "id"), ("status", enum("running", "completed"), "patch"), ("promptMessageId", ref("Id"), "once"),
    ("causedBy", ref("EntityRef"), "once"), ("cancellation", ref("Cancellation"), "once"),
    ("stopReason", ref("StopReason"), "once"), ("error", ref("ErrorInfo"), "once"), ("startedAt", ref("Time"), "once"),
    ("endedAt", ref("Time"), "once"), ("durationMs", U, "once"), ("usage", mw("Usage"), "patch"),
    ("cost", mw("Cost"), "patch"), ("modelRequests", U, "patch"), ("diff", S, "patch")])
kind("step", "stepId", [
    ("stepId", ref("Id"), "id"), ("turnId", ref("Id"), "link"), ("responseId", S, "once"), ("attempt", U, "once"),
    ("retryOf", ref("Id"), "once"), ("model", S, "once"),
    ("status", enum("pending", "running", "completed", "failed", "cancelled"), "patch"),
    ("stopReason", mw("StopReason"), "once"), ("stopDetail", S, "once"), ("error", ref("ErrorInfo"), "once"),
    ("usage", mw("Usage"), "patch"), ("cost", mw("Cost"), "patch"),
    ("inputs", arr(ref("HistoryRef")), "patch"), ("output", arr(ref("OutputRef")), "patch"),
    ("seqOrderIsModelOrder", B, "once"), ("startedAt", ref("Time"), "once"), ("endedAt", ref("Time"), "once"),
    ("durationMs", U, "once")])
kind("message", "messageId", [
    ("messageId", ref("Id"), "id"), ("content", arr(ref("Content")), "clear"),
    ("status", enum("live", "final", "cancelled"), "patch"), ("stepId", ref("Id"), "link"),
    ("delivery", enum("prompt", "steer", "queued", closed=True), "once"),
    ("deliveryState", enum("pending", "delivered", "withdrawn", closed=True), "patch"),
    ("deliveredTurnId", ref("Id"), "once"), ("contextContent", arr(ref("Content")), "clear"), ("actionId", S, "once"),
    ("source", enum("user", "command", "synthetic"), "once"), ("command", obj({"name": S, "input": S}, ["name"]), "once"),
    ("causedBy", ref("EntityRef"), "once"), ("model", S, "once"), ("cancelledKept", B, "once"),
    ("phase", enum("commentary", "final_answer"), "once")])
kind("toolCall", "toolCallId", [
    ("toolCallId", ref("Id"), "id"), ("title", S, "patch"), ("name", S, "once"), ("kind", ref("ToolKind"), "patch"),
    ("status", ref("ToolCallStatus"), "patch"), ("input", J, "pend"), ("dispatchedInput", J, "once"),
    ("modelPart", mw("Part"), "once"),
    ("content", arr(ref("ToolCallContent")), "clear"), ("locations", arr(obj({"path": S, "line": U}, ["path"])), "clear"),
    ("rawOutput", J, "patch"), ("detail", ref("Detail"), "patch"), ("result", mw("ToolResult"), "patch"), ("contextResult", mw("ToolResult"), "clear"), ("contextOmitted", B, "patch"),
    ("modelResultPart", mw("Part"), "patch"),
    ("resultDelivery", enum("delivered", "not_delivered", closed=True), "patch"), ("server", S, "once"),
    ("stepId", ref("Id"), "link"), ("parentToolCallId", ref("Id"), "link"), ("initiator", enum("model", "user"), "once"),
    ("startedAt", ref("Time"), "once"), ("endedAt", ref("Time"), "once"), ("durationMs", U, "once")])
kind("terminal", "terminalId", [
    ("terminalId", ref("Id"), "id"), ("command", S, "once"), ("cwd", S, "once"), ("output", S, "patch"),
    ("exitStatus", obj({"exitCode": I, "signal": S}), "once"), ("toolCallId", ref("Id"), "link"),
    ("status", enum("running", "exited", "cancelled", "interrupted"), "patch")])
kind("request", "requestId", [
    ("requestId", ref("Id"), "id"), ("type", enum("permission", "question", closed=True), "once"),
    ("revision", U, "patch"), ("status", enum("pending", "submitted", "answered", "cancelled", "expired"), "patch"),
    ("toolCallId", ref("Id"), "link"), ("permission", ref("Permission"), "patch"),
    ("question", ref("QuestionRequest"), "patch"), ("presentedInput", J, "patch"), ("inputDigest", ref("Digest"), "patch"),
    ("answer", ref("Answer"), "once"), ("answeredBy", enum("user", "policy", "hook"), "once"),
    ("expiresAt", ref("Time"), "patch")])
kind("plan", "planId", [
    ("planId", ref("Id"), "id"), ("type", enum("items", "markdown", closed=True), "once"),
    ("entries", arr(ref("PlanEntry")), "patch"), ("content", S, "patch"), ("path", S, "patch"),
    ("explanation", S, "patch"), ("toolCallId", ref("Id"), "link"), ("complete", B, "patch")])
kind("compaction", "compactionId", [
    ("compactionId", ref("Id"), "id"), ("status", enum("in_progress", "completed", "failed", "cancelled"), "patch"),
    ("summary", arr(ref("Content")), "clear"), ("contextSummary", arr(ref("Content")), "clear"), ("error", S, "clear"), ("trigger", enum("manual", "auto"), "once"),
    ("instructions", S, "once"), ("tokensBefore", U, "once"), ("tokensAfter", U, "once"), ("durationMs", U, "once"),
    ("replaces", obj({"through": ref("HistoryRef")}, ["through"]), "once"), ("retained", arr(ref("HistoryRef")), "once"),
    ("summaryRole", enum("user", "system", "assistant"), "once"), ("replacement", arr(mw("Message")), "once")])
kind("hookRun", "hookId", [
    ("hookId", ref("Id"), "id"), ("event", S, "once"), ("name", S, "once"),
    ("status", enum("running", "completed", "failed", "cancelled"), "patch"), ("output", S, "patch"),
    ("exitCode", I, "once"), ("toolCallId", ref("Id"), "link")])
kind("injectedContext", "contextId", [
    ("contextId", ref("Id"), "id"), ("nativeType", S, "once"), ("content", arr(ref("Content")), "once")])
kind("sessionMessage", "messageId", [
    ("messageId", ref("Id"), "id"), ("correlationId", ref("Id"), "once"), ("senderSessionId", ref("Id"), "clear"),
    ("recipientSessionId", ref("Id"), "clear"), ("senderMessageId", ref("Id"), "clear"),
    ("recipientMessageId", ref("Id"), "clear"), ("content", arr(ref("Content")), "clear")])
kind("subagent", "sessionId", [
    ("sessionId", ref("Id"), "id"), ("title", S, "clear"), ("description", S, "clear"),
    ("capabilities", {"type": "object"}, "clear"), ("state", ref("WorkState"), "clear"), ("cwd", S, "clear"),
    ("additionalDirectories", arr(S), "clear"), ("agentType", S, "once"), ("toolCallId", ref("Id"), "link")])

def cap(k): return k[0].upper() + k[1:]
for k, (idf, fields) in KINDS.items():
    pprops, sprops = {}, {}
    for name, sch, cls in fields:
        if cls != "state":
            p = dict(nullable(sch) if cls == "clear" else sch)
            p["x-agentwire-class"] = {"id": "identity", "link": "link", "once": "set-once", "patch": "patchable",
                                      "clear": "clearable", "pend": "patchable-while-pending"}[cls]
            pprops[name] = p
        sprops[name] = sch
    pprops["correction"] = B
    sprops["createdSeq"] = ref("Seq")
    sprops["createdAt"] = ref("Time")
    sprops["updatedAt"] = ref("Time")
    defs[cap(k) + "Patch"] = obj(pprops, [idf], d=f"What updates of a {k} carry (§3.2): the id, and any other field.")
    defs[cap(k) + "State"] = obj(sprops, [idf] + (["createdSeq"] if k != "session" else []),
                                 d=f"A {k} as the fold holds it (§3.2), with createdSeq, createdAt and updatedAt.")

# ---------------------------------------------------------------- updates
def update(name, *parts, extra_props=None, req=()):
    head = {"type": "object", "properties": {"sessionUpdate": {"const": name}, **(extra_props or {})},
            "required": ["sessionUpdate", *req]}
    return {"allOf": [head, *parts]}

U_ = {}
U_["session_info_update"] = update("session_info_update", obj({k: v for k, v in defs["SessionPatch"]["properties"].items()
                                                               if k != "sessionId"}))
U_["config_option_update"] = update("config_option_update", extra_props={"configOptions": arr(ref("ConfigOption"))}, req=["configOptions"])
U_["current_mode_update"] = update("current_mode_update", extra_props={"currentModeId": S}, req=["currentModeId"])
U_["available_commands_update"] = update("available_commands_update", extra_props={"availableCommands": arr(ref("Command"))},
                                         req=["availableCommands"])
U_["turn_update"] = update("turn_update", ref("TurnPatch"))
U_["step_update"] = update("step_update", ref("StepPatch"))
for m in ("user_message", "agent_message", "agent_thought"):
    U_[m] = update(m, ref("MessagePatch"))
defs["Chunk"] = {"oneOf": [obj({"content": ref("Content")}, ["content"]), obj({"delta": mw("Delta")}, ["delta"])],
                 "description": "A new content entry, or a continuation of the last entry's Part (§6.1)."}
for m in ("user_message_chunk", "agent_message_chunk", "agent_thought_chunk"):
    U_[m] = update(m, ref("Chunk"), extra_props={"messageId": ref("Id"), "extra": ref("Extra")}, req=["messageId"])
U_["tool_call_update"] = update("tool_call_update", ref("ToolCallPatch"))
U_["tool_call_content_chunk"] = update("tool_call_content_chunk", extra_props={"toolCallId": ref("Id"),
                                       "content": ref("ToolCallContent")}, req=["toolCallId", "content"])
U_["terminal_update"] = update("terminal_update", ref("TerminalPatch"))
U_["terminal_output_chunk"] = update("terminal_output_chunk", extra_props={"terminalId": ref("Id"), "data": S},
                                     req=["terminalId", "data"])
U_["request_update"] = update("request_update", ref("RequestPatch"))
U_["hook_update"] = update("hook_update", ref("HookRunPatch"))
U_["injected_context_update"] = update("injected_context_update", ref("InjectedContextPatch"))
U_["plan"] = update("plan", extra_props={"planId": ref("Id"), "entries": arr(ref("PlanEntry"))}, req=["entries"])
U_["plan_update"] = update("plan_update", ref("PlanPatch"), extra_props={}, req=["planId", "type"])
U_["plan_removed"] = update("plan_removed", extra_props={"planId": ref("Id")}, req=["planId"])
U_["plan_entry_update"] = update("plan_entry_update", extra_props={"planId": ref("Id"), "entry": ref("PlanEntryPatch"),
                                 "after": nullable(ref("Id"))}, req=["planId", "entry"])
U_["plan_entry_removed"] = update("plan_entry_removed", extra_props={"planId": ref("Id"), "entryId": ref("Id")},
                                  req=["planId", "entryId"])
U_["subagent_update"] = update("subagent_update", ref("SubagentPatch"))
U_["session_message"] = update("session_message", ref("SessionMessagePatch"))
U_["session_message_chunk"] = update("session_message_chunk", ref("Chunk"), extra_props={"messageId": ref("Id")}, req=["messageId"])
U_["compaction_update"] = update("compaction_update", ref("CompactionPatch"))
U_["compaction_summary_chunk"] = update("compaction_summary_chunk", ref("Chunk"), extra_props={"compactionId": ref("Id")},
                                        req=["compactionId"])
U_["usage_update"] = update("usage_update", ref("Usage"))
U_["notice"] = update("notice", extra_props={"severity": enum("info", "warning", "error"),
                      "title": {"type": "string", "minLength": 1}, "description": S}, req=["severity", "title"])
U_["error"] = update("error", ref("ErrorInfo"))
U_["raw"] = update("raw", extra_props={"codec": S, "type": S, "data": J}, req=["codec", "type"])
U_["loss"] = update("loss", ref("LossRecord"))

# ---------------------------------------------------------------- folded state, checkpoints, projection
ent_props = {k: {"type": "object", "additionalProperties": ref(cap(k) + "State")} for k in KINDS if k != "session"}
defs["Entities"] = {"type": "object", "properties": ent_props, "additionalProperties": False,
                    "description": "Every entity by kind, then id, in its state schema."}
U_["state_update"] = update("state_update", extra_props={"state": nullable(ref("WorkState"))}, req=["state"])
defs["CheckpointState"] = obj({
    "session": ref("SessionState"), "entities": ref("Entities"), "requires": arr(S), "authoritative": B,
    "reasons": arr(ref("Reason")), "losses": arr(ref("LossRecord")), "tombstones": arr(ref("EntityRef")),
    "pendingChildren": {"type": "array"}}, ["entities"], d="One part of a checkpoint (§20.6): part 1 holds every field but entities; any part holds entities.")
U_["checkpoint"] = update("checkpoint", extra_props={
    "checkpointId": ref("Id"), "asOfSeq": ref("Seq"), "part": {"type": "integer", "minimum": 1},
    "parts": {"type": "integer", "minimum": 1}, "stateDigest": ref("Digest"), "state": ref("CheckpointState")},
    req=["checkpointId", "asOfSeq", "part", "parts", "stateDigest", "state"])
defs["State_"] = obj({"session": ref("SessionState"), "entities": ref("Entities")}, ["session", "entities"],
                     d="The folded state conformance vectors compare: the session and every entity.")
defs["Projection"] = obj({"system": arr(mw("Part")), "tools": arr(ref("ToolInfo")), "messages": arr(mw("Message")),
                          "complete": B, "reasons": arr(ref("Reason")),
                          "unreported": arr(ref("UnreportedContext")), "origin": S}, ["messages", "complete", "reasons"])

# ---------------------------------------------------------------- header, entries, update dispatch, actions
defs["Header"] = obj({"agentwire": {"const": 1}, "namespace": S, "sessionId": ref("Id"), "codec": S, "codecVersion": S,
                      "source": enum("live", "transcript", "imported"),
                      "history": enum("exact", "partial", "display_only", closed=True), "requires": arr(S),
                      "truncatedBefore": ref("Seq"), "unreported": arr(ref("UnreportedContext"))},
                     ["agentwire", "namespace", "sessionId", "history"])
defs["Entry"] = obj({"seq": ref("Seq"), "at": ref("Time"), "turnId": ref("Id"), "requires": arr(S), "affectsHistory": B,
                     "update": ref("Update")}, ["seq", "update"])
for name, body in U_.items():
    defs["Update_" + name] = body
defs["Update"] = {"type": "object", "required": ["sessionUpdate"],
                  "properties": {"sessionUpdate": {"type": "string", "minLength": 1, "maxLength": 255}},
                  "allOf": [{"if": {"properties": {"sessionUpdate": {"const": n}}, "required": ["sessionUpdate"]},
                             "then": ref("Update_" + n)} for n in sorted(U_)],
                  "description": "Known update types are validated; unknown ones are kept and skipped (§3.6)."}
def action(name, props, req):
    return obj({"action": {"const": name}, "actionId": {"type": "string", "minLength": 1, "maxLength": 255},
                "sessionId": ref("Id"), **props}, ["action", "actionId", "sessionId", *req])
defs["Action"] = {"oneOf": [
    action("prompt", {"content": arr(ref("Content")), "delivery": enum("prompt", "steer", "queued", closed=True),
                      "expectedTurnId": ref("Id"), "allowQueueFallback": B}, ["content", "delivery"]),
    action("withdraw", {"messageId": ref("Id")}, ["messageId"]),
    action("cancel", {"scope": enum("turn", "queued", "tool_call", closed=True), "turnId": ref("Id"), "toolCallId": ref("Id")},
           ["scope"]),
    action("answer", {"requestId": ref("Id"), "revision": U, "inputDigest": ref("Digest"), "answer": ref("Answer")},
           ["requestId", "revision", "answer"]),
    action("configure", {"configId": S, "value": {"anyOf": [S, B]}}, ["configId", "value"]),
    action("compact", {"instructions": S}, []),
    action("continue", {"turnId": ref("Id")}, ["turnId"]),
    action("fork", {"at": ref("EntityRef")}, ["at"])]}

main = {"$schema": "https://json-schema.org/draft/2020-12/schema", "$id": BASE + "agentwire.schema.json",
        "title": "agentwire neutral form, draft 2",
        "description": "Generated by tools/schema/gen.py from spec/neutral.md. Shape only; semantics are the prose's, "
                       "and configuration-dependent bounds are package validate's.",
        "$defs": dict(sorted(defs.items()))}
def close(o):
    """The closed variant: every object that declares properties accepts no others. Readers use it beside
    the open schema to find unknown fields (§16.4); freeform objects (Extra, annotations, data) stay open."""
    if isinstance(o, dict):
        c = {k: close(v) for k, v in o.items()}
        if "properties" in c and c.get("additionalProperties") is True:
            c["additionalProperties"] = False
        return c
    if isinstance(o, list):
        return [close(x) for x in o]
    return o

def flatten_updates(doc):
    """In the closed variant, each update's allOf of its head and its body becomes one object (or one per
    alternative), so that closing does not make the head reject the body's fields or the reverse."""
    d = doc["$defs"]
    def resolve(s):
        while "$ref" in s and s["$ref"].startswith("#/$defs/"):
            s = d[s["$ref"][len("#/$defs/"):]]
        return s
    def merge(a, b):
        props = dict(a.get("properties", {}))
        props.update(b.get("properties", {}))
        req = list(dict.fromkeys(a.get("required", []) + b.get("required", [])))
        m = {"type": "object", "properties": props, "additionalProperties": True}
        if req: m["required"] = req
        return m
    for name in [n for n in d if n.startswith("Update_")]:
        parts = d[name]["allOf"]
        alts = [{"type": "object", "properties": {}}]
        for p in parts:
            p = resolve(p)
            if "allOf" in p:
                p = merge(resolve(p["allOf"][0]), {})
            if "oneOf" in p:
                alts = [merge(a, resolve(o)) for a in alts for o in p["oneOf"]]
            else:
                alts = [merge(a, p) for a in alts]
        d[name] = alts[0] if len(alts) == 1 else {"oneOf": alts}
    return doc

closed = close(flatten_updates(json.loads(json.dumps(main))))
closed["$id"] = BASE + "agentwire.closed.schema.json"
closed["title"] = main["title"] + ", closed"
closed["description"] = ("The closed variant of agentwire.schema.json: objects with declared properties accept no others. "
                         "A value valid against the open schema but not this one holds unknown fields (§16.4).")
os.makedirs(out, exist_ok=True)
for name, doc in (("agentwire.schema.json", main), ("agentwire.closed.schema.json", closed)):
    with open(os.path.join(out, name), "w") as f:
        json.dump(doc, f, indent=2, ensure_ascii=False)
        f.write("\n")
print("updates:", len(U_), "kinds:", len(KINDS))
