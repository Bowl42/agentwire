# Codecs

Status: draft 2. For each agent protocol, this file says:

- what maps to what in the neutral form ([neutral.md](neutral.md));
- what is lost;
- which ids correspond between live and stored forms;
- what history fidelity a decoded log has;
- which content is model-API content that modelwire decodes.

**Unconfirmed** marks a statement that no primary source confirms: no
schema, type declarations, source code or official documentation of the
agent. A codec decodes such a shape where present, never depends on it, and
reports what it cannot read. Each unconfirmed id correspondence is to be
verified against a real agent driven by a fake model, as the plan in
README.md describes.

## 1. Common rules

### 1.1 What a codec does

A codec has two directions:

- **Decode:** the agent's output, live or stored, becomes a neutral log (neutral.md §3).
- **Encode:** client actions (neutral.md §18: `prompt`, `withdraw`, `cancel`, `answer`, `configure`, `compact`) become the agent's input. `continue` and `fork` are rejected by every codec here: none of the four agents is confirmed to have such a request over the protocol its codec reads. A host that runs its own loop carries them out itself.

The ACP codec has both sides:

- **ACP in** decodes an ACP agent.
- **ACP out** serves a neutral log to ACP clients, as an ACP agent.

Running the agent's process, permission policy, credentials and storage are
the host's (README, principle 3). Where a protocol needs an answer that is
not a user decision, the codec hands it to the host and does not choose it.
Examples:

- Codex `item/tool/call` (client-implemented tools);
- Claude Code `hook_callback` and `mcp_message`;
- ACP `fs/*`.

Every decoded request gets `revision` and `inputDigest` (neutral.md §9).
A codec raises the revision when the agent re-asks about the same tool call
with other options or input. An encoder sends an `answer` only:

- for a request pending on the live connection;
- through its correlation id;
- matching the current revision and digest.

### 1.2 Loss reporting

Every decode and encode returns, beside its output, loss records
`{kind, path?, refs?, detail?}`. A decoder also writes them into the log as
`loss` updates (neutral.md §17). `kind` is one of:

- the neutral `loss` kinds;
- `approximated`: a value written in a nearby form, such as a decimal cost written as a JSON number;
- `unconfirmed`: a value read from a shape this file marks unconfirmed.

Nothing is dropped silently, including another codec's `extra` and `raw`
updates.

### 1.3 Identity

Codecs follow neutral.md §2. For each codec, a table lists every entity
kind with:

- its **derivation**: the native id used verbatim (`n:`), or the inputs of a derived id (`d:`), in order;
- its **live ↔ stored** correspondence: either *demonstrated*, with the evidence, or *unconfirmed*.

Where correspondence is unconfirmed, a host decoding both forms keeps a
reconciliation map (neutral.md §2.4). It fills the map only from the
evidence the table names as admissible, and otherwise reports
`unreconciled`.

Transport ids (JSON-RPC ids, control `request_id`s, stream indexes) are
correlation ids, never persistent ids (neutral.md §2.2).

### 1.4 History fidelity

Each codec says which `history` value (neutral.md §16.5) its logs carry and
why, and how it fills:

- Step `output`, which sets the model's order;
- `deliveryState`;
- Step `inputs` and `resultDelivery`, explicit where the agent shows what each request carried; otherwise any default rule the codec declares *verified* (neutral.md §16.2);
- compaction `replaces` / `retained` / `replacement`.

### 1.5 Model content

Content in a model API's shape is decoded with modelwire (README, principle
4), in the dialects `anthropic.messages` and `openai.responses`
(modelwire `catalog/registry.json`). Such Parts carry `Origin` = the
dialect. Single messages, items and events (not whole HTTP answers or framed
streams) use the APIs listed in §6 (R2, R3). Grouping, duplicate
suppression and the rule that a final form replaces streamed content are
agentwire's, never modelwire's.

### 1.6 Native versions

| Codec | Written against |
|---|---|
| `acp` | ACP schema v1 (`protocolVersion` 1), release 1.22.0, commit `927e318` (2026-11-26); v2 draft (preview) at the same commit. Verified against Antigravity CLI (`agy acp`) 1.5.18 driven by a synthetic Gemini model (`tools/acpslice`) |
| `claude-code` | Claude Code 2.1.332. Types from `@anthropic-ai/claude-agent-sdk` 0.3.332 (`sdk.d.ts`, `sdk-tools.d.ts`) |
| `codex` | `openai/codex` commit `a9d7206` (2026-11-26): `codex-rs/app-server-protocol` (v2), `codex-rs/protocol`, `codex-rs/history`, `codex-rs/rollout`. Verified against Codex CLI 0.172.0 (`rust-v0.172.0`) driven by a synthetic model (`tools/codexslice`) |
| `pi` | `badlogic/pi-mono` commit `b062860` (2026-11-26), packages `pi-coding-agent`, `pi-agent-core`, `pi-ai` 1.6.1. Verified against `@earendil-works/pi-coding-agent` 1.6.1 driven by a synthetic model (`tools/pislice`) |

## 2. ACP

ACP is the base, so most mappings are by name (neutral.md §3.7). This
section covers what is not.

### 2.1 Identity

| Kind | Derivation | Live ↔ stored |
|---|---|---|
| session | `n:` `sessionId` | demonstrated: `session/load` takes the same `sessionId` (`v1:LoadSessionRequest.sessionId`) |
| turn | `d:` (sessionId, ordinal of the prompt in the session); in a replay, a `user_message_chunk` outside a turn starts the next | demonstrated (slice, agy 1.5.18): the replay's turn takes the live turn's ordinal |
| message | `n:` `messageId` where sent; else `d:` (sessionId, turn ordinal, message ordinal in turn, the prompt's user message counting as the first) | agent messages and thoughts without ids: demonstrated (slice): the replay split them by the same rule, in the same order. The prompt's user message: unconfirmed: the client's `messageId` is its id live, and the slice's agent replayed the prompt as a chunk without it |
| toolCall | `n:` `toolCallId` | demonstrated (slice): the replay repeated every live `toolCallId` |
| plan, compaction, child session | `n:` `planId`, `compactionId`, child `sessionId` | unconfirmed: ACP says replay follows live semantics and ids are not reused for other entities (ACP v1 docs, Prompt Turn, Session compaction), not that replay repeats the live ids |
| request | `d:` (sessionId, method, toolCallId or elicitationId, ordinal) | n/a: requests are not replayed |

*Demonstrated (slice)* means shown against `agy acp` 1.5.18 on the fixture
`conformance/codecs/acp/slice-turn`, by `acp` tests (`TestReplayIdentity`).

ACP v1 makes `messageId` optional. Without it, a new message starts:

- where the update variant changes;
- where a tool call or plan update comes between chunks;
- where a turn ends.

That rule is the codec's own (ACP v1 docs, Message IDs).

### 2.2 ACP in (decoding an ACP agent)

The input is the connection's messages in order, each with the side that
sent it (`{from: agent | client, message}`): requests and responses of both
sides as well as notifications. Messages that set up the connection or a
session (`initialize`, `authenticate`, `session/new`, `session/load`,
`session/resume`, `session/list`, `session/close`), settings
(`session/set_mode`, `session/set_model`, `session/set_config_option`),
`session/cancel`, the client's file and terminal services, and their
responses, are kept whole as `raw` updates without history effect, which
ACP out writes back unchanged. Any other message the codec keeps whole (an
unknown method, a message with members beyond JSON-RPC's, an update that
does not fit its neutral shape) is `raw` that may affect history; what the codec reads from them (agent info, modes,
configuration) it writes as well, marked as derived from that message
(`raw.data.derived`, the number of following entries), so ACP out does not
write it twice.

| ACP | Neutral |
|---|---|
| `initialize` response `agentInfo` | `Session.agent` |
| `session/new`, `session/load`, `session/resume` responses | `current_mode_update`, `config_option_update` |
| `session/prompt` request | `turn_update` running + `user_message` `delivery: prompt`, `deliveryState: delivered`; the JSON-RPC id is the turn's `native.correlation` |
| `session/prompt` response | `turn_update` completed, `stopReason` |
| error response to `session/prompt` | `stopReason: error`, `error` = `v1:Error` |
| `user_message_chunk`, `agent_message_chunk`, `agent_thought_chunk` | message chunks, each block a new content entry (neutral.md §6.1), never a `delta`: ACP gives no evidence that a chunk continues the previous block, and new entries keep chunk boundaries for the round trip. Thought text → `reasoning` Part. |
| `resource_link` block | `resource_link` entry, `delivery` absent: ACP does not say what an agent sends the model for it |
| `tool_call` / `tool_call_update` | `tool_call_update`; `extra.acp.sessionUpdate` keeps which |
| `plan` | `plan`, `planId` the session's unnamed plan id (neutral.md §10); `plan_update`, `plan_removed` the same |
| `subagent_update` | the parent's subagent record (neutral.md §11.1) |
| `session_message`, `session_message_chunk` | the same, in the log their outer `sessionId` names |
| `compaction_update`, `compaction_summary_chunk`, `usage_update`, `notice`, `available_commands_update`, `current_mode_update`, `config_option_update`, `session_info_update` | the same |
| `session/request_permission` | `request_update` pending, `type: permission`, `revision` 1, `permission.options` and `subject` the tool call; the JSON-RPC id is its `native.correlation`; `toolCall` applied to the ToolCall first (its update marked as carried by the request, `extra.acp["@inRequest"]`); `inputDigest` from its `rawInput` |
| a second request about the same tool call with other options or input | a new revision of the pending request, if the first is still pending; otherwise a new request |
| our response sent | `answered` (ACP has no acknowledgement), `answer.acknowledged: false` |
| `elicitation/create`; response; `elicitation/complete` | `request_update` `type: question`: `question` = `{message, mode, schema: requestedSchema}`, `toolCallId` where given (slice: the agent names the tool call that asked); pending → answered, `answer` = `{action, content}` |
| `tool_call` / `tool_call_update` fields | `rawInput` → `input`, `rawOutput`, `title`, `kind`, `status`, `content` (content blocks as content entries), `locations`; fields ACP does not define (the slice's agent adds `name` and `args`) → `extra.acp` |
| prompt response `usage` (unstable) | Turn `usage` (`inputTokens` → input, `outputTokens` → output, `cachedReadTokens` → cache read, `thoughtTokens` → reasoning); the object kept in `extra.acp.usage` |
| `session/load` replay | after history in the same log, the replay is decoded apart and compared: if it holds no update the codec does not know, the log holds every turn, message and tool call it names (the prompt's user message matched by its turn, as §2.1 shows), each message's content is the same (chunk boundaries aside) and each tool-call field it states has the log's value, it adds nothing and its updates are kept as `raw` without history effect; otherwise they are kept as `raw` that may affect history and the replay is reported `unreconciled`. Held replayed messages count against the memory budget. A log that starts with the replay decodes it as history; its ordinal-derived ids assume the replay is the session's whole history from its first turn, which `session/load` gives |
| `terminal/*` (this codec as client) | `terminal_update`, `terminal_output_chunk` |
| v2 draft names (`user_message`, `agent_message`, `agent_thought`, `tool_call_content_chunk`, `terminal_update`, `terminal_output_chunk`, `state_update`) | the same |
| unknown `sessionUpdate` | `raw` with `affectsHistory` absent (so the projection becomes incomplete) |
| any `_meta` | `extra.acp._meta` |

`session/cancel` sent by this codec sets the turn's `cancellation`. The
outcome comes only from the prompt response.

Unreported context (neutral.md §16.7): ACP carries the conversation the
agent reports, not its model requests. For agents the codec has verified,
by `agentInfo` name and version, it states what they add: Antigravity ACP
Server 1.5.18 → `[injected_context, system_prompt, tool_definitions]` (slice:
the model received the prompt wrapped with time and settings metadata, a
system instruction and tool definitions, none of which the ACP messages
carry; structure in the fixture's `capture.json`). Other agents get no
statement.

History fidelity: `partial`. ACP does not expose:

- model steps: no `output` order beyond `seq`;
- tool results as the model saw them: no `result`;
- compaction ranges.

### 2.3 ACP out (serving ACP clients)

The encoder writes each neutral update as its ACP counterpart, where the
client's capabilities allow:

- `plan_update` / `plan_removed`: `v1:ClientCapabilities.plan`;
- `compaction_*`: `session.compaction`;
- `notice`: `session.notices`;
- `subagent_update`, `session_message*`: `subagents`;
- elicitation modes: `elicitation.form` / `elicitation.url`.

A neutral value with no ACP place goes into the nearest object's `_meta`
under `io.github.bowl42.agentwire/<field>` (reverse-DNS, ACP v1 docs,
Extensibility) and is reported `approximated`.

| Neutral | ACP out |
|---|---|
| `turn_update` | the response to the pending `session/prompt`; an agent-started turn writes only its updates |
| `stopReason` `error`, `max_budget`, `interrupted`, unknown | JSON-RPC error response, the neutral value in `data` |
| `cancellation`, state `cancelling` | nothing until the outcome (v1 has no such state) |
| `step_update`, `hook_update`, `checkpoint`, `loss` | `_meta` or dropped, reported |
| `raw` | dropped, reported |
| `injected_context_update`, header `unreported` | dropped, reported |
| `error` (non-final) | `notice` with `severity: error` |
| `user_message` `steer` / `queued` | `user_message_chunk` at its delivery position (when `delivered`); pending and withdrawn ones are not sent |
| ToolCall `detail`, `result`, `modelPart` | `_meta`; `content` derived from `detail` when empty |
| status `paused` / `cancelled` / `declined` / `interrupted` | `in_progress` / `failed` / `failed` / `failed`, neutral value in `_meta` |
| `file_change` with `patch` but no `newText` | the patch as a text `content` item (v1 `Diff` needs `newText`) |
| plan entry operations | a materialized `plan_update` after each, only while the plan is `complete` |
| plans without client `plan` capability | the unnamed plan as `plan`; others dropped |
| PlanEntry without `priority` | `medium`, `_meta.priorityUnstated` |
| ConfigOption without `options` | `options: [currentValue]` |
| `usage_update` without both `used` and `size` | not sent |
| `cost` | JSON number |
| `retracted` | not expressible in v1; `_meta`, reported |
| An answer's `message`, `updatedInput`, `rules`, `interrupt` and `notes` | the client's result `_meta.agentwire`, which the decoder reads back into the answer |
| A permission option's `effect` | the option's `_meta.agentwire.effect`, which the decoder reads back |
| Request revisions, `answeredBy` | `_meta`; a new revision of a pending request is sent as a new `session/request_permission` after the earlier one is withdrawn by cancelling it |
| `questions` | form `requestedSchema`, list in `_meta`; `secret` questions not sent |
| agent-owned Terminal | `command.output` as text content; `terminal_update` in `_meta` |
| content entries | `part` with `meta` → the ACP block with `uri` / `annotations` from `meta`; `resource_link` → a `resource_link` block (its `expansion` is not sent) |
| omitted semantic fields | the entity is sent without them, `_meta.omitted`; a request with omitted fields is sent with reject options only |

**Two entry points.** General encoding (`EncodeReport`) writes any log and
reports, entry by entry, what has no ACP place or is not encoded yet; it
never drops anything silently. Encoding is bounded as decoding is: limits
are checked, the header and every entry pass the native-line checks and the
encoded-update bound, the messages written stay within `MemoryBudget`, and
the identities and requests it tracks within `Tombstones`. The strict round
trip (`Encode`) writes a log
ACP in decoded, unmodified, back as its connection, and fails where general
encoding would report a loss.

**Stream, not state.** ACP out encodes a log's entries in order, one ACP
message per update, keeping chunk boundaries. It does not serialize folded
state. That holds for live delivery and for `session/load` replay of a
stored log alike.

**Ids back to ACP:**

- `n:<x>` is written as `x`.
- A `d:` id is written back from the entity's retained native identity (neutral.md §2.3), never as the hash:
  - with `native.id` (an ACP id too long for `n:`), as that id;
  - with `native.idAbsent: true` (a `messageId` ACP did not send), left out, where ACP allows that.
- A `d:` id with neither, for an entity from another codec, is written as the opaque string where ACP takes one.
- A native id kept only as `{bytes, sha256}` cannot be written back. The encoder reports `dropped` and writes no hash in its place. That breaks the round-trip profile, so ACP in keeps every ACP id whole: its native-id bound (1279 bytes) covers ACP ids in the profile.
- JSON-RPC ids are the connection's own. The encoder assigns them and keeps the map from requests to them for that connection.

**Content entries back to ACP:**

- A `part` entry becomes its block, with `uri`, `annotations` and the embedded form taken from `meta`.
- A `resource_link` entry becomes a `resource_link` block, with `annotations` from `link`.
- `extra.acp` fields go back in place.

**Round-trip profile.** ACP in followed by ACP out gives back
equivalent messages only for this profile:

- ACP v1 stable methods and types, with no unstable methods (`v1u:`);
- a client advertising the same capabilities on both sides;
- `messageId` present on every chunk;
- no value over a bound.

Equivalent means:

- equal after RFC 8785 canonicalization;
- except the JSON-RPC ids the encoder assigns, and `_meta` keys the encoder adds under its own prefix.

Outside the profile, every difference is reported as a loss.

## 3. Claude Code

Claude Code speaks newline-delimited JSON on stdio. It is run as `claude -p
--input-format stream-json --output-format stream-json --verbose`, with
`--include-partial-messages` for deltas and `--permission-prompt-tool stdio`
for the control protocol. These flag names come from the SDK bundle's
argument list; their meanings are documented only for the first four.
Messages are `SDKMessage` (`sdk.d.ts:6026`), which is declared open:
"Consumers should ignore types and subtypes they do not recognize". The
codec decodes those as `raw`.

### 3.1 Identity

| Kind | Derivation | Live ↔ transcript |
|---|---|---|
| session | `n:` `session_id` | demonstrated: the transcript file is named by the session id (Claude Code docs, sessions) |
| turn | `d:` (session, prompt message `uuid`) | demonstrated (slice) |
| user message | `n:` `uuid` | demonstrated (slice): the `uuid` the host gives a prompt on stdin is the transcript line's `uuid`; a tool-result `user` line has the same `uuid` in both forms |
| step | `d:` (`message.id`, attempt) | demonstrated (slice) |
| agent message / thought | `d:` (`message.id`, attempt, block index); block index is `content_block_start.index` live and `apiBlockIndex` in the transcript | demonstrated (slice): each fragment has the same `uuid` and `message.id` in both forms, and its `apiBlockIndex` is the stream index of the same block |
| tool call | `n:` `tool_use.id` | demonstrated (slice) |
| request | `d:` (session, `tool_use_id`, ordinal); control `request_id` is its correlation | n/a: not in the transcript |
| compaction | `d:` (session, ordinal of compaction in the session) | unconfirmed |
| child session | `n:` `agent_id`, else `d:` (session, `parent_tool_use_id`) | unconfirmed: `agent_id` also names the subagent transcript file (`sdk.d.ts:1246`), which supports it |
| terminal | `n:` `task_id` | n/a |

Admissible reconciliation evidence (§1.3), all of them exact matches of ids
issued by the agent or the model API:

- `uuid`;
- `message.id` together with the block index;
- `tool_use.id`;
- `agent_id`.

Text, timestamps and order are not evidence.

*Demonstrated (slice)* means shown against a real Claude Code 2.1.332
driven by the synthetic model of `tools/claudeslice`, on the fixture
`conformance/codecs/claude-code/turn-tool-permission`: one turn with
thinking, text and a tool call in one response, a permission request, the
tool result and a final answer. `claudecode` tests check the native
evidence on the raw lines (`TestNativeEvidence`) and that both forms decode
to the same ids (`TestIdentityAcrossForms`). It holds for that version and
that shape of turn; rows still unconfirmed have not been exercised
(compaction, subagents, retries, several attempts of one response).

Observed in the slice besides: the stream does not echo the host's prompt
(without `--replay-user-messages`); `result` and `system/status` carry
`user_message_uuid(s)` naming the prompt the turn answers; every transcript
fragment of a response repeats the response's `stop_reason`, while stream
fragments carry none.

### 3.2 stream-json: decoding

| Message (`type` / `subtype`) | Neutral |
|---|---|
| `system/init` (`:6741`) | `session_info_update`: `cwd`; `tools` (names only); `mcpServers`; `agent` = `{name: "claude-code", version: claude_code_version}` |
| | `config_option_update`: `model` (category `model`), `permissionMode` (category `mode`, values `default \| acceptEdits \| bypassPermissions \| plan \| dontAsk \| auto`), `effort` (category `thought_level`). Only the current value: `options` absent |
| | `available_commands_update` from `slash_commands` (names only; superseded by `commands_changed`) |
| `system/commands_changed` (`:4147`) | `available_commands_update`: `name`, `description`, `input.hint` = `argumentHint`; `source: builtin` where `builtin` |
| `stream_event` (`:6189`) | `event` is an Anthropic raw stream event, decoded with the stream decoder of §3.8. `message_start` → `step_update` running (`model`, `responseId`, usage so far). Step `output` lists the response's blocks in index order; it is written once, when the response ends (`message_delta`, or the input's end), so its size stays linear in the blocks; until then the blocks' entities carry `stepId`. Text/thinking deltas → `agent_message_chunk` / `agent_thought_chunk`. `content_block_start` `tool_use` → `tool_call_update` `pending` with `name`. `input_json_delta` → partial input in `extra`. `message_delta` → `step_update` (`stopReason`, `usage`) |
| `assistant` (`:4004`) | `message` is a `BetaMessage` with one block, decoded as §3.8 says. It is the block's authoritative snapshot (neutral.md §3.3): it replaces what the stream accumulated for that block and is never merged with it. Its block index is the stream block open when it arrives (observed: a fragment comes between its block's `content_block_start` and `content_block_stop`), whose type must agree. Without stream events (no `--include-partial-messages`), or with no block or a block of another type open, the index is not evidenced: the codec takes the fragment's position among its `message.id`'s fragments and labels the log `partial`. text → `agent_message` final; `thinking` / `redacted_thinking` → `agent_thought` final (signature / data kept); `tool_use` → `tool_call_update` with `input`, `kind`, `detail` (§3.4); server tool blocks → tool calls (neutral.md §7.5) |
| | `error` (`:4094`) → `error` with `code` = the value |
| | `supersedes` → `retracted` on the named messages |
| | `parent_tool_use_id` set → into the child session |
| | `user_message_uuid` / `user_message_uuids` → those user messages `deliveryState: delivered` (the assistant answers them), positioned before this step |
| `user` (`:7109`) | `message` is an Anthropic `MessageParam`, decoded with `anthropic.Messages.DecodeMessages` (§3.8). It may yield several `mw.Message`s: tool results as tool messages, other blocks as a user message |
| | `tool_result` blocks → `tool_call_update`: `result`; `status` `completed` or `failed` (`is_error`); `rawOutput` = `tool_use_result`; detail outputs (§3.4) |
| | text / image / document blocks → `user_message` |
| | `isReplay` → the prompt already recorded, same id |
| | `isSynthetic` → `source: synthetic` |
| | messages this codec sent: `priority` `next` / absent while a turn runs → `delivery: steer`; `later` → `queued`; `deliveryState: pending` until delivery is reported (above, or a transcript `queued_command`) |
| | positions: a `user` message is what Claude Code sent the model before the next assistant message (the Messages API requires tool results in the user message that follows the tool use). So its tool results and other blocks become the next step's `inputs`, in the message's block order, and the results get `resultDelivery: delivered`. Each tool result's position is therefore explicit |
| | `origin.kind`: `human` → `source: user`; `task-notification` → `source: synthetic`; `peer` → `session_message` |
| `result` (`:6387`, `:6485`) | `turn_update` completed (Table 3.3). `duration_ms` → `durationMs`; `num_turns` → `modelRequests`; `usage` → Turn `usage`; `errors` → Turn `error.message` |
| | `total_cost_usd` (cumulative) → `usage_update.cost` |
| | `modelUsage` → `usage_update.byModel` (`contextWindow`, `maxOutputTokens`, `costUSD`) |
| `system/compact_boundary` (`:4155`) | `compaction_update` `completed`: `trigger`, `tokensBefore` = `pre_tokens`, `tokensAfter` = `post_tokens`, `durationMs`; `replaces.through` = the last history item before the boundary; `retained` from `preserved_messages.uuids` (**unconfirmed** that these are the stream `uuid`s), absent when the boundary has no `preserved_messages`; `summaryRole: user`, with the summary from the `isCompactSummary` user line (**unconfirmed**) |
| the next `user` with `isCompactSummary` (transcript, observed) | the compaction's `summary`, not a user message. **Unconfirmed** |
| `system/status` (`:6723`) | `status: compacting` → `compaction_update` `in_progress`; `compact_result: failed` → `failed` with `error` = `compact_error`; `permissionMode` → `config_option_update` |
| `system/session_state_changed` (`:6668`) | `state_update` (`idle \| running \| requires_action`) |
| `system/api_retry` (`:3982`) | `error`: `retry` = `{attempt, maxAttempts: max_retries, delayMs: retry_delay_ms}`, `data.status` = `error_status` |
| `system/hook_started`, `hook_progress`, `hook_response` | `hook_update` |
| `system/task_started`, `task_progress`, `task_updated`, `task_notification` | by `task_type`: a shell or monitor (`local_bash`, observed value; **unconfirmed** list) → `terminal_update` with `toolCallId`; a subagent → the subagent record's `state` (running; `completed` → idle `end_turn`, `failed` → idle `error`, `stopped`/`killed` → idle `cancelled`); other types → `raw` |
| | a notification the agent receives as input (`origin.kind: task-notification`) → synthetic `user_message` with `causedBy` the terminal or subagent's tool call; a turn the agent starts for it gets the same `causedBy` (neutral.md §8.1) |
| `system/background_tasks_changed` (`:4108`) | `state_update`, idle `background` |
| `system/permission_denied` (`:6227`) | `request_update` answered, `answeredBy: policy`, `reason` = `decision_reason`; ToolCall `status: declined` |
| `system/informational` (`:5926`), `system/notification` (`:6174`) | `notice` (`warning` → `warning`; other levels → `info`) |
| `system/local_command_output` (`:5966`) | `notice` `info`. The model does not run local commands |
| `system/model_refusal_fallback` (`:6119`) | `retracted` on `retracted_message_uuids`, `notice`, `config_option_update` (model) |
| `system/conversation_reset` (`:5796`) | the session ends. `new_conversation_id` starts a new session log |
| `rate_limit_event` (`:6345`) | `usage_update.rateLimits` |
| `keep_alive` | nothing |
| `tool_progress`, `tool_use_summary`, `prompt_suggestion`, `auth_status`, `active_goal`, `system/thinking_tokens`, `memory_recall`, `files_persisted`, `elicitation_complete`, `plugin_install`, `mirror_error`, `session_writes_lost`, `worker_shutting_down`, `control_request_progress` | `raw` |
| control `can_use_tool` (`:5392`) | `request_update` pending, `revision` 1, `presentedInput` = `input` (what Claude Code asks about, after any hook rewrote it), `inputDigest` of `input`, `toolCallId` = `tool_use_id`, `reason` = `decision_reason`, `paths` = `[blocked_path]`, `title` / `description` as given. `tool_name` `AskUserQuestion` → `type: question` with `questions`; otherwise `type: permission` with options `allow` (`allow_once`), `allow_always` (only with `permission_suggestions`, which become its `rules`), `deny` (`reject_once`), `deny_stop` (`reject_once`, `interrupt`) |
| control `elicitation` (`:4316`) | `request_update` `type: question`, `mode` form or url, `schema` = `requested_schema` |
| control `request_user_dialog` (`:5666`) | `request_update` `type: question`, `extra` = `dialog_kind`, `payload` (shapes undeclared: **unconfirmed**) |
| `control_cancel_request` (`:4303`) | that request `status: expired` |
| our `control_response` | `answered`, `answer.acknowledged: false` (no acknowledgement exists). An allow with `updatedInput`: `answer.updatedInput`, and the tool call's `dispatchedInput`, as Claude Code runs the call with it |
| our control `interrupt` | Turn `cancellation` (`by` as the action says); state `cancelling` until `result` |
| control `hook_callback`, `mcp_message` | to the host (§1.1) |

### 3.3 Turn outcome

| `result` | `stopReason` |
|---|---|
| `success` | from `terminal_reason` where given: `max_turns` → `max_turn_requests`; `aborted_streaming`, `aborted_tools` → `cancelled`; `budget_exhausted` → `max_budget`; `completed` → `end_turn` |
| | else from `stop_reason`: `end_turn` → `end_turn`, `max_tokens` → `max_tokens`, `refusal` → `refusal` |
| `error_max_turns` | `max_turn_requests` |
| `error_max_budget_usd` | `max_budget` |
| `error_during_execution` after this codec sent `interrupt` | `cancelled`. Interrupting ends the turn this way (Agent SDK docs, streaming vs single mode) |
| `error_during_execution` otherwise | `error`, `error.code` = `terminal_reason` |
| `error_max_structured_output_retries` | `error`, same code |

### 3.4 Tool details

From the input and output types of `sdk-tools.d.ts`. `rawOutput` is
`tool_use_result` in every case.

| Tool | `kind` | `detail` |
|---|---|---|
| `Bash` (`:809`, output `:3453`) | `execute` | `command`; `background` = `run_in_background`; `stdout`, `stderr`; `terminalId` = `backgroundTaskId`; `timedOut` from `timedOutAfterMs`. No exit code in the output: `exitCode` absent |
| `Read` (`:877`) | `read` | `path` = `file_path`, `line` = `offset`, `limit` |
| `Edit` (`:859`, `:3590`) | `edit` | `file_change`, one change `modify`: `edits: [{oldText: old_string, newText: new_string, replaceAll}]`; `oldText` = output `originalFile`; `patch` from output `gitDiff` where given |
| `Write` (`:899`, `:3642`) | `edit` | `file_change`: `operation` `add` (output `type: create`) or `modify` (`update`); `newText` = `content`; `oldText` = `originalFile` |
| `NotebookEdit` (`:1006`) | `edit` | `file_change` `modify`, `oldText` / `newText` = `original_file` / `updated_file` |
| `Glob` (`:909`) | `search` | `scope: files`, `query` = `pattern`, `path`, matches from `filenames` |
| `Grep` (`:919`) | `search` | `scope: content`, `query` = `pattern`, `path`, `glob` |
| `WebSearch` (`:1121`) | `search` | `scope: web`, matches from `results` (`title`, `url`) |
| `WebFetch` (`:1107`) | `fetch` | `url`, `prompt`, `status` = `code` |
| `TodoWrite` | `think` | `todo` → `plan` update: `planId` = `d:` (`claude-code`, `plan`, `todo`), entries from `todos` (`content`, `status`, `activeForm`) |
| `TaskCreate`, `TaskUpdate` | `think` | `todo` → entry operations on plan `d:` (`claude-code`, `plan`, `tasks`) (neutral.md §10.1): `TaskCreate` → `plan_entry_update` with `id` = output `task.id`, appended; `TaskUpdate` → `plan_entry_update` by `taskId`; `status: deleted` → `plan_entry_removed`. The plan stays `complete: false` until a `TaskList` output (`:4223`) states all entries, which becomes a `plan_update` |
| `ExitPlanMode` (`:843`, `:3563`) | `switch_mode` | `plan_exit` → `plan` update `type: markdown`, `content` = `plan`, `path` = `filePath`; the approval is the `can_use_tool` request |
| `EnterPlanMode` | `switch_mode` | `tool` |
| `AskUserQuestion` (`:1135`) | `other` | `question`. The answer is encoded as `updatedInput.answers`, keyed by question text (Agent SDK docs, user input) |
| `Agent` (`:767`, `:102`) | `other` | `subagent` `spawn`: `agentType` = `subagent_type`, `prompt`, `background` = `run_in_background`, `sessionIds` = `[agentId]` from the output |
| `SendMessage` | `other` | `subagent` `send`. Input undeclared: **unconfirmed** |
| `TaskStop` (`:981`) | `execute` | `tool`; the stopped terminal or subagent gets its final state from the task messages |
| `Monitor` (`:2976`, output `:4298`) | `execute` | `watch`: `terminalId` = output `taskId`, `until` from `timeout_ms` (neutral.md §8.1) |
| `mcp__<server>__<tool>` | `other` | `mcp`: `server`, `tool`. Name split **unconfirmed** (no declaration; the `can_use_tool` request's `mcp_server.name` confirms the server where present) |
| any other | `other` | `tool` |

### 3.5 Encoding

| Action (neutral.md §18) | stdin |
|---|---|
| `prompt` `prompt` | `{type: "user", message: {role: "user", content}, parent_tool_use_id: null, uuid}`; `uuid` is the new message's id; `part` entries encoded with `anthropic.Messages.EncodeMessages` (§3.8). A `resource_link` entry has no place in a Messages API message. One with a `file:` URI is written as the text `@<path>`, Claude Code's file mention, and reported `approximated`; its `delivery` stays absent, because that `-p` mode expands it is **unconfirmed**. Any other reference rejects the action |
| `prompt` `steer` | same, `priority: "next"` |
| `prompt` `queued` | same, `priority: "later"` |
| `withdraw` | `control_request` `cancel_async_message` (`message_uuid`, `sdk.d.ts:4296`); `deliveryState: withdrawn` only when its response says `cancelled: true`. A uuid already coalesced into a running turn cannot be withdrawn |
| `cancel` `turn` | `control_request` `interrupt` |
| `cancel` `queued` | `interrupt` with `cancel_queued: true`. The response's `cancelled` uuids become `withdrawn` |
| `answer` (permission) | `control_response` with a `PermissionResult`: allow → `{behavior: "allow", updatedInput, updatedPermissions: rules}`; deny → `{behavior: "deny", message, interrupt}`. Only for a request pending on this process, matching `revision` and `inputDigest` |
| `answer` (`AskUserQuestion`) | allow with `updatedInput: {questions, answers}`; how a multi-select's labels are written into `answers` is **unconfirmed**. An answer with `notes` is rejected: no native place for a note is confirmed |
| `answer` (elicitation) | MCP `ElicitResult` (`action`, `content`) |
| `configure` model / mode | `control_request` `set_model` / `set_permission_mode` |
| `configure` effort | rejected on a running process: the host restarts it with `--effort`. `set_max_thinking_tokens` takes tokens, not a level. **Unconfirmed** that no effort control exists |
| `compact` | prompt `/compact <instructions>` |

### 3.6 History fidelity

A log is `exact` when it holds neither subagent lines nor compaction;
otherwise `partial`:

- The compaction summary (the `isCompactSummary` line) and `preserved_messages` are unconfirmed.
- Subagent work is forwarded only in part.
- A transcript lacks the stream's steps of failed attempts.

Claude Code adds to the model's input what neither form reports as
conversation, so both forms' headers carry `unreported: [injected_context,
system_prompt, tool_definitions]` (neutral.md §16.7). Evidence, from Claude
Code 2.1.332 in the slice (the requests the synthetic model received,
compared with both forms; their payloads are not committed, their structure
is: `capture.json` in the fixture, checked by `TestCaptureStructure`):

- The system prompt is sent and appears in neither form.
- Every request carries tool definitions with input schemas; `system/init` gives tool names only, and the transcript none.
- The first request's user message held, before the prompt's text, one `<system-reminder>` text block for each `attachment` line with `rendered` content that the transcript wrote before it; the stream shows none of them.
- After the tool ran, the transcript wrote a `total_tokens_reminder` attachment, and the request carried its text appended to the tool result's content. Both forms give the result without it.

A projection is therefore complete as to the conversation Claude Code
reports, with `system` absent; it is not the request Claude Code sent.

### 3.7 Transcript (JSONL)

`~/.claude/projects/<project>/<session-id>.jsonl`, and subagents in
`<project>/<session-id>/subagents/agent-<agentId>.jsonl` (`sdk.d.ts:1246`).
The documentation says: "The entry format is internal to Claude Code and
changes between versions" (Claude Code docs, sessions). Everything below
other than the existence of `type`, `uuid`, `timestamp` and `parentUuid`
(`sdk.d.ts:7521`, `:971`) is **unconfirmed** (observed in Claude Code
2.1.332). The codec decodes what it recognizes and keeps every other line as
`raw`.

| Line `type` | Neutral |
|---|---|
| `user`, `assistant` | as in §3.2, from `message`. `toolUseResult` (camelCase here) → `rawOutput`. `isMeta` → `source: synthetic`. `isSidechain` → a subagent's line. `isApiErrorMessage` → `error`, not an agent message |
| | Text blocks that are Claude Code's own markup are recognized and the markup dropped: `<command-name>` → `source: command`; `<local-command-stdout>` → `notice`; `[Request interrupted by user]` → no message, the turn ends `cancelled` |
| `system` `compact_boundary` | `compaction_update` completed from `compactMetadata` (`trigger`, `preTokens`, `postTokens`, `durationMs`) |
| `system` `api_error` | `error` with `retry` (`retryAttempt`, `maxRetries`, `retryInMs`) |
| `attachment` `file` (observed) | the `expansion` of the `resource_link` of the mention it answers, matched by path (**unconfirmed**); otherwise a synthetic `user_message` |
| `attachment` `queued_command` | a `user_message` delivered mid-turn: `delivery: steer`, `deliveryState: delivered` at this line |
| `attachment` of a type recognized as injected context: `environment`, `model`, `date`, `total_tokens_reminder`, `deferred_tools_delta`, `agent_listing_delta`, `skill_listing`, `remote_session_change` (demonstrated for 2.1.332, §3.6). The list is closed: a new type is added only with evidence. `file` and `queued_command` are reported conversation and never in it (rows above) | `injected_context_update`: `contextId` = `n:` `uuid`, `nativeType` = `attachment.type`, `content` = a text part per `rendered` entry's `content`, where present |
| `attachment` `session_context`, `prompt_snapshot` (observed: no `rendered`, and nothing of them in the request) | `raw`, `affectsHistory: false` |
| other `attachment`s | `raw` |
| `queue-operation` (`enqueue`, `dequeue`, `remove`) | with `content`: `user_message` `delivery: queued`, `deliveryState: pending`; `dequeue` → `delivered`; `remove` → `withdrawn`. Without `content` (observed for a prompt taken at once: `enqueue` and `dequeue` with neither content nor `uuid`): `raw`, `affectsHistory: false`; the `user` line that follows is the prompt |
| `custom-title` | `session_info_update` `title` |
| `mode` | `config_option_update` (mode) |
| `cost-state` | `usage_update` `cost`, `byModel` |
| `last-prompt` | its `leafUuid` names the branch Claude Code resumes, which a host may show as current. Each path decodes as its own log (neutral.md §3.5): the trunk follows the earliest child line at each fork (by file order) and has the session id; every other branch has `d:` (`claude-code`, `session`, `session_id`, `uuid` of its first line off its parent path) and `forkedFrom` `{kind: branch, at: the last shared entity}` |
| `api-request`, `api-request-blob`, `api-request-shape` | dropped and reported. Request bodies, not conversation |
| `summary`, `file-history-snapshot`, others | `raw` |

The transcript has no `result` line. A turn ends where the next prompt
begins, with `stopReason` absent. The file's end does not end the last
turn: a transcript may be read while Claude Code still writes it, so that
turn stays `running`. An `assistant` line without `apiBlockIndex` takes its
position among its `message.id`'s fragments, which is not evidence: the
log is labelled `partial`. Live decoding has more
than the transcript: steps' usage per stream, turn outcomes, requests,
hook runs, state.

### 3.8 Model content

| Where | Shape | modelwire |
|---|---|---|
| `assistant.message` | Anthropic `BetaMessage`, one block per message | `anthropic.Messages.DecodeResponse(nil, message)` per line |
| `user.message` | Anthropic `MessageParam` | `anthropic.Messages.DecodeMessages([][]byte{message})` → `*dialect.Messages`; `EncodeMessages` for stdin |
| `stream_event.event` | Anthropic raw stream event, no SSE framing | `anthropic.Messages.NewEventDecoder(...)` → `*dialect.EventDecoder`, `Feed`, `End` |
| `message.usage`, `result.usage` | Anthropic `Usage` | `DecodeUsage` |
| `modelUsage` | Claude Code's own (`ModelUsage`, camelCase) | mapped by the codec |

Use of these APIs:

- **One stream decoder per native response stream.** `NewEventDecoder(dialect.WithMaxEvent(n))`, with `n` the native-event limit (neutral.md §20.4). A new decoder starts at each `message_start` of one `parent_tool_use_id` (main thread or one subagent), since subagent streams interleave. A decoder is not safe for concurrent use: each is fed by one goroutine, in line order.
- **Feeding.** Each `stream_event` is fed as `Feed("", event)`: the name is empty, so the decoder reads the data's own `type`. A call returns zero or more neutral events, applied in order before the next native line. Zero events is normal (a ping). Results may alias the fed bytes, so the codec copies what it keeps past the next line.
- **Errors while feeding.**
  - An error event of the stream comes back both as an event and as the error. The codec writes it once, as an `error` update with `model` = the `mw.Error`, and stops feeding that decoder; later calls would return the same error.
  - `ErrEventTooLarge` is a `loss` (`omitted`) for the step's open entities, which become `incomplete`.
  - A `Feed` after the terminal event (the error wraps `io.EOF`) is a `loss` (`invalid`): a line arrived for a stream already ended.
- **Ending.** `End()` is called at `message_stop`, and when the stream ends any other way: an interrupt, a `result`, process exit, the end of the input (a capture that stops mid-response). It returns nil after the terminal event. `ErrTruncated` or `io.ErrUnexpectedEOF` (at the same point as on the SSE path) becomes a `loss` (`unreadable`) for the step, and the step's live entities become `incomplete` and keep their status (neutral.md §17). The step gets a status only from the agent's own report.
- **Fragments.** Each `assistant` line is decoded on its own: `DecodeResponse(nil, line.message)`. Its block is an authoritative snapshot of that block's entity. Grouping by `message.id`, suppressing a fragment seen twice, and replacing streamed content are agentwire's. A fragment is seen twice when its `uuid` was seen within the duplicate window (neutral.md §20.4, `DuplicateWindow` uuids, each with the SHA-256 of its `message`'s canonical form): with an equal digest it is skipped; with another digest it is a conflicting replay, skipped and reported as the loss `conflict` with the block's ref. The first stays.
- **`neutral.MergeResponses`** (parts concatenated without deduplication; other fields from the last non-empty) is used only over the transcript fragments of one `message.id`, to obtain the step's stop reason and usage. It is never used to combine streamed accumulation with a fragment.
- **User messages.** `DecodeMessages([][]byte{message})` decodes one `MessageParam`. In the result, `Messages[i].Parts[j]` came from raw `From[i][j]`, here always 0. The result may hold several segments in order: user, tool, user, as the blocks alternate. The codec keeps every segment in that order. Each tool segment's results give their tool calls' `result` (ids from `ToolResult.CallID`). Each user segment becomes the content entries of one user message. Its id is derived from the line's `uuid` and the segment's index, except the first, whose id is the `uuid` itself. The next step's `inputs` list the results and user messages in segment order.
- **Encoding.** `EncodeMessages(ms, opts...)` renders the stdin content. Tool messages fold into the adjacent user message, so the output may be shorter than the input. `[]dialect.Note`s are reported `approximated`. A `*dialect.IssueError` rejects the action (neutral.md §18).

### 3.9 Input and bounds

One log is one session: a line naming a session id other than the first
the input names fails the decode (in a stream, the host's lines before
Claude Code names the session carry an empty id and are exempt).

Every native line is checked before use: within `NativeEvent` bytes,
I-JSON, within `JSONDepth` and `ObjectKeys` (neutral.md §20.4). The input
as a whole is within `MemoryBudget`. Lines are read twice, once for the
session id and version and once to decode, so no decoded line outlives its
turn. What the codec keeps is bounded:

- each entry it writes is encoded when written, within `EncodedUpdate`, and the log as a whole, header included, within `MemoryBudget`; the header is within `EncodedUpdate` too;
- steps, requests and open blocks it tracks within `LiveEntities`;
- fragment digests within `DuplicateWindow`;
- the ids of ended responses within `Tombstones`. A fragment, or a `message_start`, of a response it remembers as ended is recorded as `invalid` (the repeated stream's events are then skipped) and never reopens its step. Past the bound it forgets the oldest, records `resource_exhausted` once and labels the log `partial`: from then on any response it does not track may be a forgotten one, with or without a `message_start`, so its step, blocks and tool calls get ids of their own (derived with an `unverified` ordinal); results and requests that name such a tool call by its tool-use id reach it, through a mapping kept once per tool-use id and never forgotten (within `Tombstones`; over it the decode fails, since a result that missed it would reach an earlier call). History already written is never replaced.

Limits a host supplies are checked against their hard bounds before use.
Over a bound the decode fails, naming it; it never truncates silently.

### 3.10 Lost

| Native | Neutral | Lost |
|---|---|---|
| Control requests the declarations omit (`side_question`, `get_plan`, ...) | — | handed to the host, not mapped |
| `system/init` | `tools` | names only: descriptions and schemas |
| `SDKContextUsage` categories | `usage_update` | only `used` = `total_tokens`, `size` = `raw_max_tokens` |
| `result` | Turn | only cumulative cost: no turn cost |
| A subagent's work | child session | only what Claude Code forwards (tool use; text with `--forward-subagent-text`), unless the subagent transcript is decoded |

## 4. Codex

### 4.1 App-server (v2)

JSON-RPC-like messages over stdio, without the `jsonrpc` member
(`app-server-protocol/src/rpc.rs:1-2`). Notifications arrive as
`{method, params, emittedAtMs?}` (`common.rs:2236`). `emittedAtMs` → `at`.

Identity:

| Kind | Derivation | App-server ↔ rollout |
|---|---|---|
| session | `n:` Thread `id` | demonstrated: the rollout file name and `session_meta.id` carry the thread id (`rollout_file_name.rs:39-73`, `protocol.rs:3549`); and in the slice |
| turn | `n:` Turn `id` | demonstrated (slice): `turn/started` `turn.id` = `task_started.turn_id` = the `turn_id` of the rollout's `item_completed` lines |
| user message | `n:` the client's id (`clientId`, which `clientUserMessageId` sets), else `n:` the item `id` | demonstrated (slice): the app-server `userMessage` `{id, clientId}` equal the rollout `item_completed` `UserMessage` `{id, client_id}`, for the prompt and the steer. The rollout's user `response_item` has an id of its own; it is paired with its `item_completed` by write order: `record_user_prompt_and_emit_turn_item` (`core/src/session/mod.rs`) records the response item, then emits the item, so within a turn the k-th user-typed `response_item` is the k-th `UserMessage` `item_completed` |
| agent message, thought | `n:` item `id` | demonstrated (slice): `agentMessage` and `reasoning` item ids equal their `response_item` ids, which come from the model |
| tool call | `n:` item `id` = `call_id` | demonstrated (slice): the `commandExecution` id is the `function_call`'s `call_id` |
| step | rollout: `d:` (turn, ordinal of the run of output items in the turn), `responseId` from the `token_usage_record` that follows the run (observed); app-server: none (it reports no steps without the experimental raw events) | n/a: the app-server has no steps |
| request | `d:` (thread, `itemId`, ordinal); the server request id is its correlation | n/a |
| child session | `n:` child thread id | demonstrated as for sessions |

Admissible reconciliation evidence: equal thread ids, turn ids, item ids,
`call_id`s and client message ids. *Demonstrated (slice)* means shown
against Codex 0.172.0 on the fixture `conformance/codecs/codex/turn-approval-steer`, by
`codex` tests (`TestNativeEvidence`, `TestIdentityAcrossForms`).


| Notification | Neutral |
|---|---|
| `thread/started` (`thread.rs:2305`) | Session: `cwd`; `title` = `name`; `agent.version` = `cliVersion`; `forkedFrom` = `forkedFromId`; `config_option_update` (`model`, `reasoningEffort` → `thought_level`) |
| | `parentThreadId` → a child of that session (`subagent_update` on the parent, `title` = `agentNickname`, `agentType` = `agentRole`) |
| `thread/status/changed` (`thread.rs:2312`) | `state_update`: `idle` → `idle`; `active` → `running`, or `requires_action` when `activeFlags` has `waitingOnApproval` / `waitingOnUserInput`; `notLoaded`, `systemError` → `unknown` (`systemError` also an `error`) |
| `thread/name/updated` | `session_info_update` `title` |
| `thread/settings/updated` (`thread.rs:323`) | `config_option_update`: `model`, `effort`; `approvalPolicy` + `sandboxPolicy` as category `mode` (values as Codex names them) |
| `turn/started` (`turn.rs:607`) | `turn_update` running |
| `turn/completed` (`turn.rs:624`) | `turn_update` completed: `status` `completed` → `end_turn`, `interrupted` → `cancelled`, `failed` → `error` with `error` = `TurnError` (`message`, `code` = `codexErrorInfo` variant name); `durationMs`; `startedAt` / `endedAt` from seconds |
| `turn/diff/updated` (`turn.rs:634`) | Turn `diff` |
| `turn/plan/updated` (`turn.rs:643`) | `plan_update`, `planId` = `d:` (turn, `plan`), `type: items`, entries `content` = `step`, `status` (`inProgress` → `in_progress`); `explanation` |
| `item/started`, `item/completed` (`item.rs:1434`, `:1531`) | the item, live then final (Table 4.2). `startedAtMs` / `completedAtMs` → `startedAt` / `endedAt` |
| `item/agentMessage/delta` | `agent_message_chunk` |
| `item/reasoning/summaryPartAdded`, `item/reasoning/summaryTextDelta` (with `summaryIndex`), `item/reasoning/textDelta` (`contentIndex`) | `agent_thought_chunk` to the summary or raw reasoning Part of that index |
| `item/plan/delta` | accumulated; the plan is replaced at `item/completed` |
| `item/commandExecution/outputDelta` | `terminal_output_chunk` to terminal `<itemId>` (created at `item/started`, `detail.terminalId`) |
| `item/commandExecution/terminalInteraction` | `extra` (stdin written to the process) |
| `item/fileChange/patchUpdated` | `detail.changes` replaced |
| `item/mcpToolCall/progress` | `tool_call_content_chunk`, text |
| `thread/tokenUsage/updated` (`thread.rs:2211`) | `usage_update`: `total` from `tokenUsage.total`, `size` = `modelContextWindow`. `last` is the last model request's usage. It names no request, so it goes in `extra`, never onto a guessed Step |
| `rawResponse/completed` (experimental) | `step_update`: `stepId` = `responseId`, `usage` |
| `error` (`notification.rs:62`) | `error`: `message`, `code` from `codexErrorInfo`; `willRetry` → `retry: {}` |
| `account/rateLimits/updated` (`account.rs:821`) | `usage_update.rateLimits`: `primary` / `secondary` → `{id, usedPercent, windowMinutes, resetsAt}` |
| `serverRequest/resolved` | after our answer: `submitted` → `answered` (`acknowledged: true`); without one: `expired` |
| our `turn/interrupt` | Turn `cancellation`; state `cancelling` until `turn/completed` (its response is held until the turn ends, so it is not an acknowledgement either) |
| our `turn/steer` accepted | the message stays `deliveryState: pending`. It becomes `delivered` at the `item/started` of a `userMessage` whose `clientId` is the message's id (demonstrated (slice): a steer sent while a command waited for approval yielded its item after the command's output, when it entered the model's input) |
| `hook/started`, `hook/completed` | `hook_update` |
| `warning`, `guardianWarning`, `deprecationNotice`, `configWarning`, `model/rerouted` | `notice` (`model/rerouted` also `config_option_update`) |
| `skills/changed` | `available_commands_update` after `skills/list` (`source: skill`) |
| `thread/compacted` (deprecated) | nothing (the `contextCompaction` item carries it) |
| `account/rateLimits/updated`, `account/updated`, `account/login/completed`, `remoteControl/status/changed`, `thread/readState/changed`, `thread/name/updated` (beside its mapping), `skills/changed` (beside its mapping), `thread/compacted` | known not to change the model history: `raw`, `affectsHistory: false` where not mapped |
| `rawResponseItem/completed`, `item/autoApprovalReview/*` and any other notification | `raw`, affecting history: a notification the codec does not know may change it |

### 4.2 Thread items

`ThreadItem` (`item.rs:322-523`):

| Item | Neutral |
|---|---|
| `userMessage` | `user_message` (id: §4.1; this slice maps `text` input, and keeps any other input as `raw` with the loss `dropped` on the message): `UserInput` (`turn.rs:487`) → content entries: `text` → text Part; `image` → image Part (`Media.URL` or `FileID`); `audio` → audio Part. `localImage`, `localAudio` → `resource_link` (`uri` = `file:` path) with `delivery: expanded` and no `expansion`: Codex reads the file and sends its bytes, which the item does not carry. `mention` → `resource_link` (`uri` = `file:` path, `name`), `delivery` absent: what Codex sends the model for a mention is **unconfirmed**. `skill` → `source: command`, `command.name`. `delivery` from the request that sent it (`turn/start` → `prompt`, `turn/steer` → `steer`) |
| `hookPrompt` | `user_message` `source: synthetic` |
| `agentMessage` | `agent_message`; `phase`; `memoryCitation`, `questions`, `moderation` → `extra` |
| `reasoning` | `agent_thought`: each `summary[i]` → reasoning Part `Summary: true`; each `content[i]` → reasoning Part |
| `plan` | `plan_update` `type: markdown`, `planId` = item id |
| `commandExecution` | `tool_call_update` |
| | `kind` from `commandActions`: all `read` → `read`; all `listFiles` / `search` → `search`; else `execute` |
| | `detail.command`: `command`, `cwd`, `exitCode`, `output` = `aggregatedOutput`, `actions`, `durationMs` |
| | `status`: `inProgress` → `in_progress`, `completed`, `failed`, `declined` |
| | `source` `userShell` → `initiator: user` |
| `fileChange` | `tool_call_update` `kind: edit`, `detail.file_change`: each change's `kind` `add` → `add`, `delete` → `delete`, `update` → `modify`, or `move` with `oldPath` = `path` and `path` = `movePath`; `patch` = `diff` (for `add`, whether `diff` is a diff or the content is **unconfirmed**) |
| `mcpToolCall` (`mcp.rs:252`) | `tool_call_update`, `detail.mcp`: `server`, `tool`; `input` = `arguments`; `result` from `result.content` (MCP content blocks, mapped by the codec); `rawOutput` = `result`; `error` → `failed` |
| `dynamicToolCall` | `tool_call_update` `detail.tool`, `name` = `tool`; `result` from `contentItems`, `success` |
| `collabAgentToolCall` | `tool_call_update` `detail.subagent`, `sessionIds` = `receiverThreadIds`, `prompt` |
| | `action`: `spawnAgent` → `spawn`; `sendInput`, `sendMessage`, `followupTask` → `send`; `wait`; `resumeAgent` → `resume`; `interruptAgent` → `interrupt`; `closeAgent` → `close`; `listAgents` → `list` |
| | `agentsStates` → `subagent_update` per thread: `running`, `pendingInit` → running; `completed` → idle `end_turn`; `errored` → idle `error`; `interrupted` → idle `cancelled`; `shutdown`, `notFound` → `unknown` |
| `subAgentActivity` | `subagent_update` for `agentThreadId` (`started`, `interacted` → running; `completed` → idle; `interrupted` → idle `cancelled`) |
| `webSearch` | `tool_call_update`: action `search` → `kind: search`, `scope: web`, `query`; `openPage` → `kind: fetch`, `url`; `findInPage` → `kind: search`, `scope: content`, `path` = `url`, `query` = `pattern` |
| `imageView` | `tool_call_update` `kind: read`, `detail.read` `path` |
| `sleep`, `imageGeneration` | `tool_call_update` `detail.tool` |
| `enteredReviewMode` | `notice` `info` |
| `exitedReviewMode` | `agent_message` with the review text, `extra.codex.review` |
| `contextCompaction` | `compaction_update` (`in_progress` at start, `completed` at completion), with no summary, `replaces` or `replacement`: app-server gives none, so the projection is `partial` from it on |
| `functionCallOutput` | `extra` on the matching tool call |

### 4.3 Server requests

| Request | Neutral |
|---|---|
| `item/commandExecution/requestApproval` (`item.rs:1674`) | `type: permission`. `subject` `command` (`command`, `cwd`), or `network` when `networkApprovalContext` is set. `reason`. `toolCallId` = `itemId` |
| | Options from `availableDecisions`, else `accept`, `acceptForSession`, `decline`, `cancel` (neutral.md §9.1) |
| | `proposedExecpolicyAmendment` and `proposedNetworkPolicyAmendments` → an `allow_always` option with that rule |
| `item/fileChange/requestApproval` (`:1775`) | `type: permission`, `subject` the tool call, `reason`, `paths` = `[grantRoot]` |
| `item/permissions/requestApproval` (`permissions.rs:846`) | `type: permission`, `subject` `permissions`. The answer's granted profile and `scope` (`turn` / `session`) → answer `rules` |
| `item/tool/requestUserInput` (`:1977`) | `type: question`, `questions` (`id`, `header`, `question`, `options`, `allowOther` = `isOther`, `secret` = `isSecret`). Answer `{answers: {id: {answers}}}`: Codex's list holds one string for a single-choice or free-text question, which `content` gives as that string, and the choices of a `multiSelect` one. An answer with `notes` is rejected: Codex has no place for a note |
| `mcpServer/elicitation/request` (`mcp.rs:448`) | `type: question`, form or url as in ACP. Codex's own modes (`openai/form`, `openai/userVerification`) in `extra` (**unconfirmed** shapes) |
| `item/tool/call` (`:1807`) | to the host (§1.1). The call is a tool call item already |

### 4.4 Encoding

| Action | Request |
|---|---|
| prompt | `turn/start` (`threadId`, `input`, `clientUserMessageId` = the message id) |
| steer | `turn/steer` with `expectedTurnId`; rejected by Codex when the turn is not steerable (`activeTurnNotSteerable`). The encoder does not fall back to queueing unless the action allows it |
| queued | held by the host until the turn ends, then `turn/start`. `thread/queue/*` exists (`common.rs`), but its semantics are **unconfirmed** |
| cancel | `turn/interrupt` (`threadId`, `turnId`) |
| answers | the server request's response (`decision`, `answers`, `action`, ...) |
| model, effort, mode | `thread/settings/update`, or overrides on the next `turn/start` |
| compact | `thread/compact/start` (no instructions: dropped and reported) |

### 4.5 Rollout (JSONL)

`$CODEX_HOME/sessions/.../rollout-<time>-<threadId>.jsonl`
(`rollout_file_name.rs:39`). That the directories are by date is
**unconfirmed**. Each line is `{timestamp, ordinal?, type, payload}`
(`history/src/lib.rs:672`). `timestamp` → `at`. What a rollout holds depends
on the thread's history mode (`rollout/src/policy.rs`), which
`session_meta.history_mode` names: `legacy` or `paginated` (observed:
0.172.0 wrote `paginated` for a thread started over the app-server).

| `type` | Neutral |
|---|---|
| `session_meta` (`protocol.rs:3549`) | Session: `sessionId` = `id`, `cwd`, `agent.version` = `cli_version`, `forkedFrom` = `forked_from_id`, parent from `parent_thread_id`, `agentType` = `agent_role`; `dynamic_tools` → `tools`; `context_window` → `usage.size`. `base_instructions` is not what Codex sends (slice: the instructions sent, as the first developer item, are consistent with it with text removed), so it goes to `extra`, never to `systemPrompt` |
| `turn_context` (`:3728`) | `config_option_update` (`model`, `effort`, `approval_policy` / permission profile as mode) for `turn_id` |
| `response_item` | an OpenAI Responses item, decoded with `responses.Responses.DecodeMessages` (§4.7) |
| | `message` `user` → `user_message`, `deliveryState: delivered`: the first the user typed in a turn is its prompt, later ones `delivery: steer`. In paginated mode its id comes from its `item_completed` (§4.1). Which items the user typed: `internal_chat_message_metadata_passthrough.content_item_metadata[].provenance.type` `user` (observed); others (`harness`, `skills`, ...) are Codex's own and get `source: synthetic`; they are still conversation, sent as the rollout holds them (slice) |
| | `message` `developer` (or `system`) before any other message → Session `systemPrompt`, `mode: append` (they are `System` in modelwire's reading). Later ones modelwire reads as a system message in the conversation, which the neutral form has no entity for: `raw`, affecting history |
| | `message` `assistant` → `agent_message` (`phase`) |
| | `reasoning` → `agent_thought` (summary, content, `encrypted_content` kept) |
| | `function_call`, `custom_tool_call`, `local_shell_call`, `web_search_call`, `tool_search_call`, `image_generation_call` → tool calls by `call_id` |
| | `function_call_output`, `custom_tool_call_output`, `tool_search_output` → their `result` |
| | `compaction` / `context_compaction` → the compaction's encrypted summary |
| | Codex's own types (`additional_tools`, `agent_message`, `configuration_update`) → `extra` / `raw` |
| `compacted` (`lib.rs:593`) | `compaction_update` completed: `summary` = `message` (text, display); `replacement` = `replacement_history`, decoded with one `DecodeMessages` call of its own (no item offset), semantic; `replaces.through` = the last entity before the line |
| `event_msg` `task_started` / `turn_started` (`:2502`) | `turn_update` running |
| `event_msg` `task_complete` (`:2472`) | `turn_update` completed (`error` → `stopReason: error`), `durationMs` |
| `event_msg` `turn_aborted` (`:4721`) | `turn_update` completed: `interrupted` → `cancelled`; `budget_limited` → `max_budget`; `replaced`, `review_ended` kept as strings |
| `event_msg` `token_count` (`:2600`) | `usage_update` (`total`, `size` = `model_context_window`, `rateLimits`). `last_token_usage` → the usage of Step `d:` (turn, ordinal of the report in the turn) |
| `event_msg` `thread_rolled_back` (`:4162`) | `retracted` on the last `num_turns` turns and their entities |
| `event_msg` `patch_apply_end` (`:4207`) | the file change's final `status`, changes with `newText` (`add`), `oldText` (`delete`) or `patch` (`update`) |
| `event_msg` `mcp_tool_call_end`, `web_search_end` | results of those calls |
| `event_msg` `item_completed` (paginated mode, `:2223`) | `UserMessage`: the id of the user `response_item` it pairs with (§4.1). `CommandExecution`: the tool call's `detail` (`command`, `cwd`, `exitCode`, `durationMs`) and `status`. Items that repeat a `response_item` under the same id (`AgentMessage`, `Reasoning`) are not decoded twice. Other items as in Table 4.2 (`TurnItem`, snake_case fields) |
| `event_msg` `user_message`, `agent_message`, `agent_reasoning`, `context_compacted`, review events (legacy mode) | `user_message` marks which user-role `response_item`s the user typed. Those without one are written by Codex (instructions, environment context) and get `source: synthetic`. That this distinguishes them reliably is **unconfirmed**. The others repeat `response_item` content and are not decoded twice |
| `inter_agent_communication` (`:983`) | `session_message` |
| `dynamic_tools_updated` | `session_info_update` `tools` |
| `token_usage_record` | the `responseId` of the turn's last step (observed: one follows each run of output items, naming that response) |
| `world_state`, `event_msg` `thread_settings_applied` | `raw`, `affectsHistory: false` (slice: every item the model received, except the instructions, is a `response_item` of the rollout, so these added nothing to its input) |
| `retained_context`, `security_risk_score`, `realtime_item` | `raw` (payloads not read: **unconfirmed**) |

Tool details from the rollout come from the tool names Codex gives the
model:

- `shell`, `exec_command` → `command`;
- `apply_patch` → `file_change`, parsed from Codex's patch format;
- `update_plan` → `plan`;
- `spawn_agent`, `send_input`, `resume_agent`, `wait`, `close_agent` → `subagent`;
- `request_user_input` → `question`;
- others → `tool`.

The argument schemas are in `codex-rs/core`, outside the protocol crates.
Mapping by name is **unconfirmed** beyond the names.

Not in a rollout, by its persistence policy:

- deltas;
- approval requests and their answers;
- non-final errors and retries;
- the turn diff;
- live plan updates (they arrive only as `update_plan` calls).

### 4.6 History fidelity

- **App-server:** `partial`. Items carry no step order beyond their sequence. They carry no tool `result` as the model saw it (`aggregatedOutput` is display), so `resultDelivery` and positions stay unknown. There is no compaction range.
- **Rollout:** the `response_item`s are the model conversation in order. The input items (`message` with role `user` or `developer`, `function_call_output`, `custom_tool_call_output`, ...) between two runs of output items are the `inputs` of the step the second run belongs to, in file order. That makes their positions explicit and their results `delivered`. Steps come from item order: one assistant step per run of output items between inputs. In the slice's turn (two responses) each run was one response, named by the `token_usage_record` after it, and the next request listed the rollout's items in file order; that every run is one response is shown for that turn only, and the `token_usage_record` after each run lets a reader check it. A rollout is `exact` where every compaction has a `replacement_history`, and `partial` otherwise. Items of a type the codec does not know stay `raw` and leave the projection incomplete.

Unreported context (neutral.md §16.7), for Codex 0.172.0, from the
requests the synthetic model received compared with both forms (structure
in the fixture's `capture.json`, checked by `TestCaptureStructure`):

- Both forms: `system_prompt` (the instructions are sent as the first developer item, in neither form; their text is consistent with the rollout's `base_instructions` with text removed, every character of it appearing there in order, and how Codex derives it is not known) and `tool_definitions` (every request carries the tools with their parameters; neither form holds them).
- App-server also `injected_context`: the developer and environment items Codex adds are sent, and the rollout holds them, but the app-server reports no item for them.

### 4.7 Model content

| Where | Shape | modelwire |
|---|---|---|
| rollout `response_item` | OpenAI Responses item | `responses.Responses.DecodeMessages(raw, dialect.WithItemOffset(items, messages))`, one raw per item (below) |
| `rawResponseItem/completed` (experimental) | the same | the same |
| app-server ThreadItems, `UserInput` | Codex's own | mapped by the codec |
| `TokenUsage`, `TokenUsageBreakdown` | Codex's own | mapped by the codec to `mw.Usage` (input includes cached input, as `cached_input_tokens` is part of `input_tokens`: **unconfirmed**) |

Use of `DecodeMessages` on a rollout:

- **Batches.** Items are read in bounded batches: one raw per `response_item` payload, in file order, each call within modelwire's request bound (`DefaultMaxBody`, 32 MiB, across all raws of the call) and within the codec's list bound. A file is never read in one unbounded call. Every call after the first passes `WithItemOffset(items, messages)`: the counts of items and messages decoded before.
- **Roles and runs.** modelwire decodes an item of no known type differently when it continues a run that a tool output started in the same call (it joins the tool message) than when it starts a call (it becomes the assistant's). The codec therefore never takes an item's side from the role of the message modelwire put it in. It maps each part to its item through `From`, and decides from the item's own type whether it is an input (user, developer and system messages, tool outputs) or an output (assistant messages, reasoning, calls). An item of unknown type is an input inside a tool run (right after a tool output, or after an unknown item that is), as modelwire places it in one list; otherwise an output, as modelwire places it after a user message or at a call's start. That state carries across calls, so:
  - no run is carried into the next batch or held back, and an idle flush needs no decoding again: the entities of a batch are final, and a log read in batches, with or without idle flushes, is the log read whole;
  - items of unknown type become `raw` updates that affect history (neutral.md §16.4), on whichever side.
  - Items without an id get `Group` `input_<items+i>`, which is the same across the pieces as in a whole read.
  - Leading `system` / `developer` items go to `System` only in the first call (`messages` = 0).
- **Ids.** `From[i][j]` names the item each part came from. The codec gives each entity the ids of its items (`call_id`, item `id`, else the item's position), so an entity's id does not depend on how the file was cut into calls.
- **Merging across calls.** modelwire does not merge across calls: adjacent assistant items, or tool outputs, that two calls split are two messages. The codec joins them by its step grouping (§4.6), keyed by the items' positions. Split points therefore never change the steps.
- **No encoding.** modelwire offers no Responses encoder (`EncodeMessages` is Anthropic only). The codec therefore offers no action that writes items (`thread/inject_items`).

### 4.8 Lost

| Native | Lost |
|---|---|
| `contextCompaction` (app-server) | the summary (only the rollout's `compacted.message` holds text) |
| `thread/tokenUsage/updated` | `used`: no statement of tokens now in context, so ACP gets no `usage_update` |
| review mode (`review/start` results) | as notices and messages only |
| Codex-specific modes of elicitations, `availableDecisions` beyond the four, approval `additionalPermissions` | kept in `extra`, not modelled |

## 5. pi

### 5.1 RPC mode

`pi --mode rpc`: JSON lines over stdio, LF only, without splitting on
U+2028/U+2029 (`coding-agent/src/modes/rpc/jsonl.ts:8-33`). Commands are
`rpc-types.ts:20-74`. Events are `AgentSessionEvent`
(`agent-session.ts:210-251`), written through `toJsonEvent`
(`modes/json-event.ts`).

Identity: pi's live events carry no message ids, and session-file entry
ids are known only after they are written (`get_entries`). The codec derives
ids from what both carry:

| Kind | Derivation | RPC ↔ session file |
|---|---|---|
| session | `n:` `sessionId` (`get_state`, file header `id`) | demonstrated: both name the session's id (`rpc-types.ts:96-109`; `session-manager.ts` header) |
| message | `d:` (session, role, message `timestamp` in Unix ms, ordinal among the log's earlier messages with that role and timestamp, wherever they stand) | demonstrated (slice): every `message_end` carries the very message object the file's `message` entry stores, timestamps included (equal as JSON values, for system, user, assistant and tool-result messages) |
| content block inside a message | the message's derivation plus the block index | as message |
| tool call | `n:` `toolCall.id` | demonstrated (slice), as message |
| turn | `d:` (session, prompt message id) | as message |
| step | `d:` (session, assistant message id) | as message |
| compaction | `n:` the session entry id (`compaction_end.result`, `get_entries`) | demonstrated: the entry id is the file's own |

Admissible reconciliation evidence: equal `toolCall.id`s, and equal
`(role, timestamp)` when the pair is unique in both forms.

Entry ids are kept in `native.id`. Live, they are known from a `get_entries`
response, whose entries carry the same message objects (slice).
*Demonstrated (slice)* means shown against pi 1.6.1 on the fixture
`conformance/codecs/pi/turn-tool-context-edit`, by `pi` tests
(`TestNativeEvidence`, `TestIdentityAcrossForms`).

| Event | Neutral |
|---|---|
| `agent_start` | `turn_update` running (with the prompt's id) |
| `agent_end` (`willRetry`), `agent_settled` (`aborted`) | `turn_update` completed when settled, `stopReason` from the last assistant message (Table 5.2); `state_update` `idle` |
| `turn_start`, `turn_end` | `step_update` running / completed (pi's "turn" is one model response and its tool calls) |
| `message_start` / `message_update` / `message_end` (`assistantMessageEvent`) | `text_*` → `agent_message` chunks; `thinking_*` → `agent_thought` chunks; `toolcall_start` → `tool_call_update` pending (`name`); `toolcall_delta` → partial input in `extra`; `toolcall_end` → `input`; `message_end` → all final (authoritative), Step `usage`, `stopReason` |
| `message_start` / `message_end` for `user` | `user_message` |
| `message_start` / `message_end` for `toolResult` | `result` |
| `message_start` / `message_end` for `system` | `session_info_update`: `systemPrompt` (`mode: override`) of the replayed system messages, `content` followed by the `sections` in order, joined by blank lines, as pi renders it (slice: equal to the system prompt sent); `tools`, always the whole current list (`[]` once the last is removed), with the complete definitions of `toolsAdded` (`name`, `description`, `inputSchema` = `parameters`; slice: equal to the tools sent), less `toolsRemoved` |
| `tool_execution_start` | `tool_call_update` `in_progress`; `parentToolCallId` |
| `tool_execution_update` | `tool_call_content_chunk` from `partialResult` text |
| `tool_execution_end` | `status` (`isError` → `failed`), `rawOutput` = `result.details`, `durationMs`, detail outputs (§5.3) |
| `queue_update` | queued `user_message`s (§5.4) |
| `compaction_start` (`reason`) | `compaction_update` `in_progress`: `trigger` `manual`, or `auto` for `threshold` / `overflow` (the native reason kept in `extra`) |
| `compaction_end` | `completed` / `cancelled` (`aborted`) / `failed` (`errorMessage`); `summary`; `retained` from `firstKeptEntryId` onward; `tokensBefore`; `tokensAfter` = `estimatedTokensAfter` |
| `auto_retry_start` | `error`, `retry` = `{attempt, maxAttempts, delayMs}`, `message` = `errorMessage` |
| `auto_retry_end` | the retry's outcome: `finalError` → `error` |
| `summarization_retry_*` | `error` with `retry` |
| `thinking_level_changed` | `config_option_update` (`thought_level`) |
| `session_info_changed` | `session_info_update` `title` |
| `extension_ui_request` dialogs | `request_update` `type: question`: `select` → one single-select question; `confirm` → a boolean form; `input` → a string form; `editor` → a string form (`extra.multiline`). `timeout` → `expired` when it passes |
| `extension_ui_request` `notify` | `notice` |
| `extension_ui_request` `setStatus`, `setWidget`, `setTitle`, `set_editor_text` | `raw` (UI state, not conversation) |
| `bash_execution_update` and the `bash` command's result | `tool_call_update` `initiator: user`, `detail.command` (`output`, `exitCode`, `truncated` → `truncated`) |
| `extension_error` | `error` |
| `entry_appended` | a `context_edit` entry: as in the session file (§5.5). Its `targetId` is an entry id, which live events do not carry; the edit waits until a `get_entries` response maps the id to its message. While it waits, the session is `incomplete` (the projection cannot show the edit yet); a `get_entries` that resolves it applies the edit and clears that, and an edit still waiting at the end is reported `unreconciled`. Other entries: `raw` |
| our `get_entries` and its response | entry ids → `native.id` of the messages they store, matched by their message objects (identical objects held more than once are not matched: `unreconciled`); waiting context edits resolved |

pi has no permissions, plans or subagents built in. Extensions add them,
and their dialogs come through `extension_ui_request`. A permission an
extension asks for is therefore a question, not a permission request. The
codec cannot tell an extension's permission gate from any other dialog.

### 5.2 Turn outcome

From the final assistant message's `stopReason` (`pi-ai/src/types.ts:507`):

| `stopReason` | Neutral |
|---|---|
| `stop` | `end_turn` |
| `length` | `max_tokens` |
| `error` | `error` (`errorMessage`, `diagnostics` in `data`) |
| `aborted` | `cancelled` |
| `deferred` | kept as `deferred` |
| `toolUse` | not final: the turn goes on |

### 5.3 Tool details

From `coding-agent/src/core/tools/*.ts`:

| Tool | `kind` | `detail` |
|---|---|---|
| `bash`, `powershell` | `execute` | `command`; `output` from the result text; `exitCode` from `structuredContent.exit_code` where present (whether it reaches the wire is **unconfirmed**); `details.truncation` → `truncated` |
| `read` | `read` | `path`, `line` = `offset`, `limit` |
| `edit` | `edit` | `file_change` `modify`: `edits` from `edits`, `patch` = `details.patch` |
| `write` | `edit` | `file_change` `write` (pi does not say whether the file existed), `newText` = `content` |
| `grep` | `search` | `scope: content`, `query` = `pattern`, `path`, `glob` |
| `find` | `search` | `scope: files`, `query` = `pattern`, `path` |
| `ls` | `read` | `tool` |
| `codemode` | `execute` | `tool`; its inner calls are tool calls with `parentToolCallId` |
| any other | `other` | `tool` |

### 5.4 Steering and queues

| Neutral | pi |
|---|---|
| prompt | `prompt` |
| steer | `steer` (or `prompt` with `streamingBehavior: "steer"`): delivered after the current tool batch |
| queued | `follow_up`: delivered when the agent would stop |
| `withdraw` | `clear_queue` withdraws all queued messages. A `withdraw` of one message is rejected (pi cannot withdraw one) unless it is the only one queued |

`queue_update` lists the queued texts without ids. A message this codec
queued keeps `deliveryState: pending` until pi reports it. pi reports a
queued message being taken as a `message_start` for a user message, which
carries no id that links it to the queued one. The codec does not link them
by text:

- the delivered message is its own entity, `delivered`;
- the queued one is `withdrawn` once `queue_update` no longer lists any queued text;
- the pair is reported `unreconciled`.

The history projection is correct either way: pending and withdrawn
messages are excluded, and the delivered one is included where it was
delivered.

Other actions:

| Action | pi |
|---|---|
| cancel | `abort`. It does not clear the queues (`rpc-commands.md:128`) |
| model | `set_model` |
| effort | `set_thinking_level` |
| compact | `compact` (`customInstructions` = `instructions`) |
| answer a question | `extension_ui_response` (`value`, `confirmed` or `cancelled`). An answer with `notes` is rejected: pi has no place for a note |

### 5.5 Session file

`~/.pi/agent/sessions/<cwd>/<timestamp>_<sessionId>.jsonl`, version 3
(`session-manager.ts`; `docs/session-format.md`). The first line is a header
`{type: "session", id, timestamp, cwd, parentSession?}`. Every other entry
has `id`, `parentId` and `timestamp`, forming a tree.

| Entry | Neutral |
|---|---|
| header | Session (`sessionId` = `id`, `cwd`). `parentSession` is a file path: `forkedFrom.sessionId` is read from that file's header |
| `message` | as the RPC message events (ids from message timestamps, `native.id` = entry id) |
| `message` with role `bashExecution` | user-run tool call (`initiator: user`) |
| `message` with role `custom`, or entry `custom_message` | `user_message` `source: synthetic` (`display` in `extra`) |
| `message` with role `branchSummary` | `user_message` `source: synthetic` (`extra.pi.branchSummary`) |
| `message` with role `compactionSummary` | the compaction's summary |
| `compaction` | `compaction_update` completed: `summary`, `retained` (from `firstKeptEntryId`), `replaces.through`, `tokensBefore`, `trigger` (`fromHook` in `extra`) |
| `branch_summary` | `user_message` `source: synthetic` |
| `model_change`, `thinking_level_change` | `config_option_update` |
| `session_info` | `session_info_update` `title` |
| `context_edit` | On a user message: `replacement: null` → `retracted`; a replacement → its `contextContent` (neutral.md §6). On an assistant message: `null` → `retracted` on all it made, its text and thinking blocks and its tool calls; a replacement is not mapped yet (`raw` and the loss `dropped`). On a tool result: `null` → the tool call's `contextOmitted: true`; a replacement → its `contextResult`, the original result with its content replaced, keeping `CallID`, `IsError` and the rest (neutral.md §7.5). The model sees the replacement (slice: the next request carried it), and the record keeps the original. Of several edits of one entry the latest wins (pi docs, session format): a replacement after a deletion clears `retracted` or `contextOmitted`. A target the log holds more than one identical message for (equal objects) is ambiguous: the edit is reported `unreconciled`, never applied to one of them |
| `usage` | `usage_update` `total` (requests that are not conversation, such as cache warming) |
| `label`, `custom` | `raw` |

The tree: each path from the root to a leaf is one log (neutral.md §3.5):

- The trunk follows the earliest child entry at each fork, by file order, and has the session id.
- Every other branch has `d:` (`pi`, `session`, `sessionId`, id of its first entry off its parent path) and `forkedFrom` `{kind: branch, at: the last shared entry}`.

Which leaf is current is not documented as stored (**unconfirmed** that it
is the newest entry). It does not affect ids. Nothing is retracted for branching. A `fork` into a new
file is a session with `forkedFrom` `{kind: fork}`.

History fidelity is `exact` for a branch's log: the message correspondence
of §5.1 is demonstrated (slice). The parts:

- **Compactions** carry `summary`, `summaryRole: user` (pi converts the summary to a user message, `messages.ts:155-200`), `retained` (the entries from `firstKeptEntryId` up to the compaction; `[]` when pi keeps none), and `replaces.through`.
- **Steps** are pi's `turn_start` / `turn_end` (live) or assistant messages (file), whose content order is the model's.
- **Inputs:** the session's messages are the model context in order. pi builds each request from them (`agent-loop.ts`, `messages.ts:155-200`), so the messages between two assistant messages are the second step's `inputs`, in session order, and tool results are `delivered`.
- **Context edits** give `contextContent`, `contextResult`, retraction or `contextOmitted`.

Unreported context (neutral.md §16.7): by default the codec makes no
statement. Neither form names pi's version or configuration, and an
extension or a provider adapter could add to what pi sends. A host that
vouches for its pi passes a compatibility profile (`Codec.Profile`) naming
a version and configuration verified like the slice; with a known profile,
and a log whose first message is pi's leading system message, the codec
states `[]`. A later system message alone does not count. Known profiles:
`pi-coding-agent@1.6.1` (stock, no extensions that change requests). The
statement rests on pi's design, which the slice confirmed: replaying the
system messages yields the current prompt and tools (`pi-ai/src/types.ts`,
`SystemMessage`), and in the slice the requests the synthetic model
received held nothing the logs do not: the system prompt was the system message rendered as above,
the tools were `toolsAdded`, and the messages were the session's messages
with the context edit applied (structure in the fixture's `capture.json`,
checked by `TestCaptureStructure`). Provider transport fields such as
`cache_control` are not context.

### 5.6 Model content

pi's messages are pi's own neutral shape (`pi-ai/src/types.ts:434-677`), not
a model API's. The codec maps them to `mw.Part` directly:

| pi | mw.Part |
|---|---|
| `TextContent` | `text`, `Signature` = `textSignature` |
| `ThinkingContent` | `reasoning`. `redacted` → `Reasoning.Encrypted` = `thinkingSignature`, otherwise `Signature` = `thinkingSignature` |
| `ImageContent` | `image` Part. pi has no references, so it yields no `resource_link` entries, and an encoder rejects prompts that hold one |
| `ToolCall` | a ToolCall: `input` = `arguments`, `argumentsError` → `extra` and `status: failed` |
| `ToolResultMessage` | `result` |

pi's signatures are opaque data of the provider API that produced the
message (`api`). `Origin` should name that API's modelwire dialect. The
codec maintains a table from pi's `api` names to modelwire dialects; it
holds `anthropic-messages` → `anthropic.messages` (slice: the thinking
signature the Anthropic-style model returned came back in pi's message
unchanged). Without a match, `Origin` is `pi:<api>`, so no other dialect's
encoder sends the signature on.

`Usage` (`input`, `output`, `cacheRead`, `cacheWrite`, `cacheWrite1h`,
`reasoning`, `cost`) is mapped to `mw.Usage`:

- input = `input` + `cacheRead` + `cacheWrite`, the cache counts being separate in pi (**unconfirmed**);
- `cost.total` → `mw.Cost` in USD, its JSON number text kept.

### 5.7 Lost

| Native | Lost |
|---|---|
| Extension UI state (`setStatus`, `setWidget`, ...) | `raw` |
| The session tree's branches | as forked logs; the tree's shape only through `forkedFrom` and `native.id` |
| `get_session_stats` | read on request only: `used` / `size` from `contextUsage` when the host asks |
| `AssistantMessage.diagnostics`, `deferred` handles | `extra` |

## 6. Needs from modelwire

agentwire decodes model content with modelwire. These are the gaps, as
requests to modelwire. R2 and R3 are met, and their use is in §3.8 and
§4.7. Request R1 (source
URI, size, description and dimensions on `mw.Media`) is withdrawn: `mw.Media`
stays what model APIs carry, and agentwire keeps that metadata beside the
Part (neutral.md §6.1). For any content these APIs cannot read, the codec keeps the content
as an `opaque` Part with `Raw`, reports it `unconfirmed`, and marks the
history projection `partial`.

| # | Need | Used by |
|---|---|---|
| R2 | **Met** (modelwire v0.3.0): `(*dialect.API).DecodeMessages(raw [][]byte, opts ...dialect.MessagesOption) (*dialect.Messages, error)` for `anthropic.Messages` (one `MessageParam` per raw) and `responses.Responses` (one item per raw), with `dialect.Messages{System, SystemFrom, Messages, From}`; `dialect.WithItemOffset(items, messages)`; `(*dialect.API).EncodeMessages(ms []neutral.Message, opts ...dialect.CheckOption) ([][]byte, []dialect.Note, error)` (Anthropic only); `neutral.MergeResponses(rs ...*neutral.Response)` | Claude Code `user` / `assistant`, stdin; Codex rollout `response_item`, `replacement_history` |
| R3 | **Met** (modelwire `cd46cfa`, pinned likewise): `(*dialect.API).NewEventDecoder(opts ...dialect.ReadOption) (*dialect.EventDecoder[E], error)`, `Feed(name string, data []byte) ([]E, error)`, `End() error`, bounded by `WithMaxEvent` | Claude Code `stream_event` |
| R4 | A published, versioned JSON Schema of the serialized `neutral` types agentwire embeds (`Part`, `Message`, `ToolResult`, `Usage`, `Cost`, `Error`, `StopReason`, ...), with a stated rule for what a compatible change is | Pinning modelwire's serialized form (neutral.md §21.2) and generating TypeScript types (neutral.md §22) |
| R5 | A way for `neutral.Usage` to say a count was estimated rather than read from the provider: `Estimated bool`, or a basis per count | Usage a host computes itself (its own token counting, a provider that reports none), which a reader must not take for billed or provider-reported counts |
