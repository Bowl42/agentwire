# The neutral form

Status: draft 2. Nothing here is released; names may change before the
first release (§21).

The neutral form says what a conversation with a coding agent is: a
session's ordered log of updates, the state they build up, and the model
history that can be projected from them. A codec decodes an agent's own
protocol into it and encodes client actions back (see
[codecs.md](codecs.md)).

## 1. Sources and notation

**ACP is the base.** Every element below names its ACP counterpart, or says
`extension` and why ACP has no place for it. ACP names are cited from the
JSON Schemas of the ACP repository
(github.com/agentclientprotocol/agent-client-protocol, release 1.22.0,
commit `927e318`, 2026-11-26):

| Citation | File | Status |
|---|---|---|
| `v1:Name` | `schema/v1/schema.json`, `$defs.Name` | stable, `protocolVersion` 1 |
| `v1u:Name` | `schema/v1/schema.unstable.json`, `$defs.Name` | unstable additions to v1 |
| `v2:Name` | `schema/v2/schema.json`, `$defs.Name` | draft (preview) |
| `v2u:Name` | `schema/v2/schema.unstable.json`, `$defs.Name` | unstable additions to the v2 draft |

`v1:Name.field` names a property. A method is cited by its wire name
(`session/prompt`), from `schema/v1/meta.json`. The neutral form follows
v1, the stable protocol.

**v2 is a preview.** Where the v2 draft already gives a v1 extension a
place, the neutral form borrows v2's shape and names, so the extension can
become plain ACP if v2 keeps it. v2 is not stable and may change: a v2
shape used here is an agentwire extension that resembles v2. It is not a
promise of v2 compatibility. If v2 changes before it is stable, agentwire
keeps its own definition and the ACP codec maps between them.

**Model content is modelwire's.** Message content and tool calls in a model
API's shape are types of modelwire's `neutral` package
(github.com/Bowl42/modelwire/neutral, cited `mw.Name`): `mw.Part`,
`mw.Message`, `mw.ToolResult`, `mw.Reasoning`, `mw.Media`, `mw.Usage`,
`mw.Cost`, `mw.Error`, `mw.StopReason`. They are embedded unchanged, with
their own JSON names (snake_case). agentwire's own fields use ACP's
lowerCamelCase. Their serialized form is pinned (§21.2).

**Notation.** Types are written `name: type`. A trailing `?` means
optional, and absent means not known. `[T]` is a list and `{K: V}` a map.
An open enumeration lists its defined values and keeps any other string as
it came (ACP's "custom or future" rule). A decoder never maps an unknown
value to a known one. Examples are JSON. The normative contract is the JSON
Schema generated from this document (§22).

## 2. Identity

### 2.1 Scope

An entity is identified by `(sessionId, kind, id)`. Ids are unique within
one session and one entity kind. A message and a tool call may share an id
string.

The kinds are:

- `session`
- `turn`
- `step`
- `message`
- `toolCall`
- `terminal`
- `request`
- `plan`
- `planEntry` (scoped further by its plan)
- `compaction`
- `hookRun`
- `injectedContext`
- `sessionMessage`
- `subagent` (the parent's record of a child, §11)

A reference to another entity is an **EntityRef** `{kind, id, sessionId?}`.
Without `sessionId`, it means the same session.

Session ids are scoped outside the session. A log store holds logs in
**namespaces**, which the host assigns (one per agent installation, account
or connection target). `(namespace, sessionId)` is globally unique.
`sessionId` alone is unique only within its namespace. The namespace is in
the log header (§3.1), never in entries.

### 2.2 Persistent ids and correlation ids

A **persistent id** names an entity for its whole life and in every stored
copy. A **correlation id** pairs messages on one transport connection:

- JSON-RPC request ids;
- Claude Code control `request_id`;
- Codex server request ids;
- stream content-block indexes.

Correlation ids are never persistent ids. They repeat across connections
and restarts. They are kept in `native.correlation` and are valid only for
the connection that issued them (§9.3).

### 2.3 Forming ids

A persistent id is a string of 1–255 bytes:

- `n:<native>`: the agent's own persistent id for this kind of entity,
  verbatim. Allowed only when it is at most 200 bytes, valid UTF-8, without
  control characters, and documented or demonstrated as persistent (§2.4).
- `d:<hash>`: a derived id. `<hash>` is the lowercase base32 (RFC 4648, no
  padding) of the first 20 bytes of SHA-256 over the derivation input. The
  input is one JSON array in canonical form (RFC 8785), UTF-8:
  `["agentwire/1", <codec>, <kind>, <input>...]`. The inputs are those
  codecs.md lists for that codec and kind, in order:
  - native ids as JSON strings;
  - positions and attempt numbers as JSON integers;
  - an absent input as `null`.

  An array, not a joined string, so no input can be mistaken for two (a
  native id containing a separator). Codec and kind are part of the input,
  so derived ids cannot collide across codecs or kinds. They never collide
  with `n:` ids, by prefix.

Decoders never draw random ids.

`native.id` keeps the native id an entity was formed from. It is bounded
like an id plus 1 KiB. A longer native id is kept as `{bytes, sha256}`
(§20).

A `d:` id is not always synthetic. It may stand for a real native id that
was too long for `n:`, or for a value the native protocol never sent.
`native` says which:

- `native.id` present: the entity had that native id.
- `native.idAbsent: true`: the protocol sent no id, and the entity's id was derived.

An encoder writes a native id back only from `native.id`. It leaves an id
out only where `native.idAbsent` is true. When `native.id` holds only
`{bytes, sha256}`, the original cannot be written back: the encoder reports
the loss and does not write the hash in its place.

### 2.4 Live and stored correspondence

The same entity decoded from a live stream and from a stored transcript
gets the same id only where codecs.md demonstrates it for that codec, codec
version and entity kind, citing evidence. Evidence is a documented field
both formats share, or source code that writes the same value into both.
Elsewhere, correspondence is unknown, and:

- a host that decodes both keeps a persisted **reconciliation map**
  `{(kind, liveId) → storedId}`, built only from evidence a codec states
  (codecs.md lists it per codec);
- an entity with unknown correspondence is kept under its own id, and the
  decoder reports `unreconciled` (§20.4);
- entities are never merged on likeness (equal text, close timestamps).

Repeated decoding of the same input by the same codec version always gives
the same ids.

## 3. The log

### 3.1 Header and entries

A stored log is JSON Lines. The first line is the header:

```json
{"agentwire": 1, "namespace": "ns1", "sessionId": "n:s1", "codec": "claude-code",
 "codecVersion": "0.1.0", "source": "live", "history": "exact", "requires": []}
```

| Field | Meaning |
|---|---|
| `agentwire` | Major version (§21) |
| `namespace`, `sessionId` | §2.1 |
| `codec`, `codecVersion` | Who decoded it. Absent for a log written natively in the neutral form |
| `source` | `live \| transcript \| imported \| string`: where the updates came from |
| `history` | `exact \| partial \| display_only`. What the log supports: exact model-history replay; a projection with gaps the log names; or display only (§16.5) |
| `requires` | Required features (§3.6) |
| `truncatedBefore` | A `seq`: the log does not hold the entries before it, which a store dropped after a checkpoint. Absent: the log holds every entry from the beginning |
| `unreported` | [UnreportedContext]?: what the agent is known to add to the model's input without the log reporting it as conversation, as the codec states from evidence (§16.7). Absent: no statement |

Each later line is an entry:

```json
{"seq": "42", "at": "2026-11-27T10:00:00.120Z", "turnId": "d:...",
 "update": {"sessionUpdate": "agent_message_chunk", "messageId": "d:...",
 "content": {"kind": "part", "part": {"type": "text", "text": "Done."}}}}
```

| Field | Type | Meaning |
|---|---|---|
| `seq` | string | Position in the log: a decimal unsigned 64-bit integer without leading zeros, strictly increasing. A string so that JavaScript reads it exactly |
| `at` | time? | When the agent says the update happened. Never the decoder's clock |
| `turnId` | string? | The turn the update belongs to |
| `requires` | [string]? | Required features of this update (§3.6) |
| `affectsHistory` | bool? | Whether the update changes the model history (§16). Needed only on update types a reader may not know |
| `update` | Update | Discriminated by `sessionUpdate` |

ACP: `v1:SessionNotification` (`sessionId`, `update: v1:SessionUpdate`).
The header and `seq`, `at`, `turnId` are extensions:

- ACP orders updates only by delivery on one connection, so a stored log needs `seq`.
- ACP carries no time on updates.
- ACP v1 ties updates to the `session/prompt` request in flight and has no turn id. The v2 draft drops even that ("Moving beyond the turn").

Times are RFC 3339 strings with their native precision. Durations are
integer milliseconds (`durationMs`).

**Canonical JSON** is RFC 8785 (JCS), exactly. It is used for derived ids
(§2.3), duplicate detection (§3.4), digests (§9, §20.6) and every other
comparison of encoded JSON. In it:

- object members are sorted by the UTF-16 code units of their names;
- strings are escaped as the RFC says;
- numbers are written as ECMAScript writes the IEEE 754 double they denote (so `1.0` and `1` are the same, `1e2` is `100`).

A number that no double holds exactly (an integer beyond 2^53, a decimal
with more digits) canonicalizes to its nearest double, as the RFC requires.
Canonical forms therefore cannot tell such numbers apart. State and
projections keep numbers exactly as written; only the canonical form rounds.

The RFC applies to I-JSON (RFC 7493) only, so JSON that is not I-JSON has
no canonical form and is rejected where agentwire reads it. That covers:

- an object with two members of one name;
- a string with invalid UTF-8, or an unpaired surrogate escape;
- anything after the one value.

### 3.2 State and patches

Each entity kind has two schemas:

- a **state** schema: every field, plus what the reducer sets. `createdSeq` is the `seq` of the entry that created the entity; positions in the history between entities of one kind (turns, steps) follow it. `createdAt` is that entry's `at`, and `updatedAt` the `at` of the latest entry applied to the entity: one not rejected whole, a late chunk being rejected whole (§3.3). An entry without `at` sets neither, and leaves them as they were, so they are absent where the log carries no times. These three are the reader's: an update that carries one is `invalid` there, and the field is ignored;
- a **patch** schema: every field except the required identity fields. Set-once and optional identity fields are in it, so filling them later and correcting them can be expressed.

The first update for an id creates the entity, taking its fields as given.
Later updates are patches. Every field is in exactly one class:

| Class | Rule |
|---|---|
| identity, required | Given at creation (the entity's own id); never changed |
| identity, optional | A link to another entity (`turnId`, `stepId`, a request's `toolCallId`, `parentToolCallId`). It may be assigned by a later patch while absent. Once it has a value, it never changes, not even by correction: an entity that would move belongs to a new entity |
| set-once | The first known value is kept. While absent, a patch may fill it. A later, different value does not replace it: the reader keeps the original and reports `conflict` (§17), unless the patch is a native correction |
| patchable | A present value replaces the stored one. Lists and objects are replaced whole, except where a section defines finer operations (chunks, detail sub-fields, plan entries) |
| clearable | Patchable, and `null` clears it. Only fields this document declares clearable take `null` |
| patchable while pending | Patchable while the entity's `status` is `pending`; set-once from then on. Only a tool call's `input` has this class: its arguments stream while it is pending (§7) |

Presence:

- In a patch, absent means unchanged.
- A value means that value. `false`, `0`, `""` and `[]` are values, not absences.
- `null` is a value only on clearable fields. On any other field it makes that field of the update invalid: the reader ignores the field and reports `invalid`.

Invalid input is rejected as narrowly as it can be, and always reported
`invalid`:

- An update whose entity id is missing or not a valid id (§2.3) is rejected whole.
- An update that is malformed as a whole is rejected whole: a chunk with neither or both of `content` and `delta`, or an entry operation without an entry id.
- Any other field that breaks its schema is ignored alone: a wrong type, a value outside a closed enumeration, an invalid reference. The rest of the update applies.

A **native correction** is an agent's explicit statement that an earlier
value was wrong:

- ACP lets a tool's `name` be corrected (ACP v1 docs, Tool Calls);
- Claude Code `supersedes`.

A patch that applies one carries `correction: true`. It may replace
set-once fields (not identity fields). The old value stays in the earlier
entries.

A **chunk** update (`*_chunk`) adds to one content list (§6.1). Chunks
apply only while that content is open (§3.3).

The patchable and clearable fields of each kind are listed in its section.

### 3.3 Content closing and late enrichment

Two things are kept apart:

- **Closing.** An entity's streamed content is complete. After that, chunks are refused.
- **Freezing.** A field no longer changes. Freezing is decided field by field, by the classes of §3.2, never by an entity becoming final.

The content of an entity closes when:

- a message gets `status: final` or `cancelled`;
- a tool call reaches a final status (§7.2): its `content` closes;
- a compaction leaves `in_progress`: its `summary` closes;
- a terminal gets `exitStatus`: its `output` closes.

After content closes:

- A **late chunk** is dropped and reported `late_chunk`.
- An **authoritative snapshot** still replaces the content: an update carrying the whole content list (`content`, `summary`, `output`). Such a snapshot replaces everything accumulated, whether it arrives with the closing update or later. This covers a compaction summary that a transcript gives in the next line, and a complete message following its streamed form.
- **Every other field keeps its class.** Patchable fields still change (a user message's `deliveryState`, a tool call's `resultDelivery`, a step's `usage`, `retracted`). Set-once fields may still be filled. Optional identity links may still be assigned.

A status that has reached a final value does not go back to a non-final
value. Such a patch is reported `conflict` and not applied, unless it is a
native correction.

A field the closing update leaves out keeps its accumulated value. Nothing
is cleared by omission.

### 3.4 Order, duplicates, gaps, checkpoints

Entries are written in strictly increasing `seq` order, and apply in that
order.

- **Duplicates:** an entry whose `seq` and canonical JSON (RFC 8785) equal those of an applied entry is a duplicate and is ignored.
- **Conflicts:** any other entry whose `seq` is not greater than the last applied one is a conflict. That covers the same `seq` with other content, and an entry out of order. The reader keeps what it applied, reports `seq_conflict`, and treats state from there on as not authoritative.
- **Duplicate window:** a reader remembers the canonical digests of the most recent applied entries, a bounded window (§20.7). An entry at or below the last `seq` that is outside the window cannot be shown to be a duplicate, so it is a conflict.
- **Gaps:** gaps in `seq` mean nothing. `seq` is a position, not a count.
- **Missing data:** data the writer knows is missing is stated by a `loss` update (§17): lost native events, unreadable lines, exhausted decoder resources. Readers never infer missing data from gaps, and never assume completeness where a `loss` says otherwise.
- **Checkpoints:** a checkpoint holds everything a reader needs to continue folding as if it had read the log up to a `seq` (§20.6).

### 3.5 Retraction and branches

Entities are never deleted. When an agent takes something back, the entity
gets `retracted: {reason?: string, at?: time}`. A retracted entity is out
of the model history (§16), but kept for the record. Examples:

- Claude Code `supersedes` and refusal fallbacks;
- Codex `thread/revert` and `thread_rolled_back`;
- pi context edits that drop an entry;
- the outputs of a superseded attempt (§5.4).

`retracted` is clearable on every entity. Extension: ACP removes only plans
(`v1:PlanRemoved`). Its v2 draft clears a message's content
(`content: null`), which loses the record.

**Branch selection is not retraction.** Where an agent keeps a tree of
conversation paths (a pi session file, Claude Code rewinds), each path is its
own session log. A path that leaves another at some point is a fork of it
(`forkedFrom`, §4.1, `kind: branch`). Which branch is current is the host's
choice. Nothing is retracted for it.

Branch logs get session ids that stay the same as the tree grows:

- The **trunk** follows, at every fork in the tree, the child the agent created first. Its log has the native session's id.
- Every other branch is named by its first entry not on the path it left: its session id is `d:` (codec, `session`, native session id, native id of that entry).

A branch's id does not depend on which branch is current, or on how long
the branch grows.

### 3.6 Required features

The base semantics of a major version are what this document defines. A
later minor version may add semantics that change how the fold or the
history projection must read existing data. Each such addition has a
**feature name**: a registered, lowercase, dot-separated string, or an
extension's `<owner>/<name>` (below). Draft 2 registers none.

Features may be required for a whole log (header `requires`) or for one
update (entry `requires`). A reader that does not know a required feature:

- does not produce authoritative state or model-history replay from that point on (the log header: from the start). State folded before the point stays valid;
- forwards and archives the entries unchanged, required features included;
- when rendering, shows an "unsupported content" marker at that point.

An update type that is unknown but not required is kept and skipped, as in
ACP v2's "custom or future session update" rule (`v2:SessionUpdate`). Its
effect on history is governed by `affectsHistory` (§16.4).

**Extensions.** The names this document defines for update types and
features never contain `/`. An extension, an application's own update type
or feature, is named `<owner>/<name>`:

- the owner is lowercase letters, digits, dots and hyphens: a domain the owner controls, or a short name;
- the name is lowercase letters, digits, dots, hyphens and underscores.

A later version of this document can then add names without colliding with
any extension's. Readers treat an extension's update type or feature as
they treat any other they do not know: kept and skipped, its effect on
history by `affectsHistory`, a required one stopping the projection.
A writer gives `affectsHistory: false` to an extension update that does not
change the model history, so that the history stays complete. Data an
extension keeps for itself, out of the conversation, is not written to the
log at all.

### 3.7 Updates

| `sessionUpdate` | Entity / effect | ACP counterpart |
|---|---|---|
| `session_info_update` | Session (§4) | `v1:SessionInfoUpdate` |
| `state_update` | Session.state (§4.2) | `v2:StateUpdate`; v1 only inside `v1:SubagentUpdate.state` |
| `config_option_update` | Session.configOptions (§4.3) | `v1:ConfigOptionUpdate` |
| `current_mode_update` | Session.modes (§4.3) | `v1:CurrentModeUpdate` |
| `available_commands_update` | Session.commands (§4.4) | `v1:AvailableCommandsUpdate` |
| `turn_update` | Turn (§5) | extension |
| `step_update` | Step (§5.4) | extension |
| `user_message`, `agent_message`, `agent_thought` | Message (§6) | `v2:UserMessage`, `v2:AgentMessage`, `v2:AgentThought` |
| `user_message_chunk`, `agent_message_chunk`, `agent_thought_chunk` | Message.content append | `v1:ContentChunk` |
| `tool_call_update` | ToolCall (§7) | `v1:ToolCall` (first) / `v1:ToolCallUpdate` (later); `v2:ToolCallUpdate` |
| `tool_call_content_chunk` | ToolCall.content append | `v2:ToolCallContentChunk` |
| `terminal_update`, `terminal_output_chunk` | Terminal (§8) | `v2:TerminalUpdate`, `v2:TerminalOutputChunk` |
| `request_update` | Request (§9) | extension |
| `hook_update` | HookRun (§14.1) | extension |
| `injected_context_update` | InjectedContext (§16.7) | extension |
| `plan`, `plan_update`, `plan_removed` | Plan (§10) | `v1:Plan`, `v1:PlanUpdate`, `v1:PlanRemoved` |
| `plan_entry_update`, `plan_entry_removed` | PlanEntry (§10.1) | extension |
| `subagent_update` | Subagent record (§11) | `v1:SubagentUpdate` |
| `session_message`, `session_message_chunk` | SessionMessage (§11.2) | `v1:SessionMessage`, `v1:SessionMessageChunk` |
| `compaction_update`, `compaction_summary_chunk` | Compaction (§12) | `v1:CompactionUpdate`, `v1:CompactionSummaryChunk` |
| `usage_update` | Session.usage (§13) | `v1:UsageUpdate` (extended) |
| `notice` | none (not history) | `v1:Notice` |
| `error` | none | extension (§14) |
| `raw` | none | extension (§15) |
| `loss` | none | extension (§17) |
| `checkpoint` | all state | extension (§3.4) |

### 3.8 Strict validation

A reader is tolerant: it applies what it can of an entry and reports the
rest (§3.2, §17). A writer that produces the neutral form, rather than
decoding it, needs to know before it claims an entry as a fact that the
entry is one. A **strict** reader accepts an entry only if a reader applies
it whole:

- **Shape.** The entry and its update are valid against the closed schema of the update's kind. That means a known update type or an extension's (§3.6), no unknown fields (§19), no unknown required feature (§3.6), valid ids and `seq`, and within the bounds (§20). An unknown type without an owner is refused: a later version may define it.
- **State.** Applying it to the state so far records no loss. No field is rejected as invalid (§3.2). No set-once or identity value is contradicted (`conflict`). No chunk goes to closed content (`late_chunk`, §3.3). No `seq` is taken by another entry (§3.4). Nothing is omitted, cut or dropped at the bounds (§20).

An entry a reader would apply in part is refused whole, with what applying
it recorded. A strict reader never reports a partly applied state as a
success. Having refused an entry, it refuses every entry after it, and the
writer folds its log again without the refused entry. An exact duplicate of
an applied entry is accepted and changes nothing (§3.4). Updates that state
what the writer knows is missing or unknown (`loss`, `raw`) are facts like
any other.

Strict validation checks the shape and the state transitions a reader
checks, and nothing more. It does not check authorization, or that an
update can be carried out. It does not check the history's consistency
either, which a projection checks when it is made (the conflicts of §16.1).
Package `fold` implements it as `FeedStrict`.

## 4. Session

| Field | Class | Type | ACP |
|---|---|---|---|
| `sessionId` | identity | string | `v1:SessionId` |
| `parentSessionId` | set-once | string? | outer `sessionId` of the announcing `v1:SubagentUpdate` (§11) |
| `cwd` | clearable | string? | `v1:NewSessionRequest.cwd`, `v1:SessionInfo.cwd` |
| `additionalDirectories` | clearable | [string]? | `v1:SessionInfo.additionalDirectories` |
| `title` | clearable | string? | `v1:SessionInfo.title`, `v1:SessionInfoUpdate.title` |
| `updatedAt` | clearable | time? | `v1:SessionInfo.updatedAt` |
| `agent` | set-once | Implementation? | `v1:InitializeResponse.agentInfo` (`v1:Implementation`: `name`, `title`, `version`) |
| `state` | clearable | State? | §4.2 |
| `configOptions` | patchable | [ConfigOption]? | §4.3 |
| `modes` | patchable | ModeState? | §4.3 |
| `commands` | patchable | [Command]? | §4.4 |
| `usage` | patchable | Usage? | §13 |
| `systemPrompt` | patchable | SystemPrompt? | `v1:SystemPrompt` (`mode`, `content`). Content as `[Content]` (§6.1) |
| `tools` | patchable | [{name, description?, server?, inputSchema?: JSON}]? | extension: the tools the model is offered |
| `mcpServers` | patchable | [{name, status?: string}]? | extension: the MCP servers the agent uses, with their state |
| `forkedFrom` | set-once | {sessionId, kind: `fork \| branch`, at?: EntityRef}? | extension (§4.1) |
| `agentType` | set-once | string? | extension (§11) |

ACP passes MCP servers into a session (`v1:NewSessionRequest.mcpServers`)
but never reports the tools the model ends up with, or the servers' state.
Claude Code `system/init`, pi system messages and Codex dynamic tools report
them. `systemPrompt` and `tools` matter for the history projection (§16).

`session_info_update` patches every Session field that has no update of its
own. The fields with their own update are `state`, `configOptions`, `modes`,
`commands` and `usage`. An ACP encoder writes `title` and `updatedAt`
(`v1:SessionInfoUpdate`) and puts the rest in `_meta`.

### 4.1 Lifecycle

A session is:

- **started**: `session/new`;
- **loaded** with replay: `session/load`;
- **resumed** without replay: `session/resume`;
- **closed**: `session/close`;
- **deleted**: `session/delete`.

These are ACP methods, not log entries. A loaded session's replay is decoded
like live updates. Ids correspond only as §2.4 allows.

A **fork** is a new session whose history starts as a copy of another's, up
to the entity `at`:

- `kind: fork` is a fork made on purpose (Codex `thread/fork`, pi `fork`, Claude Code `--fork-session`).
- `kind: branch` is a path of a tree the agent keeps (§3.5).

ACP: `session/fork` (`v1u:ForkSessionRequest`) is unstable, so `forkedFrom`
is an extension.

### 4.2 State

`state` is what the session's foreground work is doing:
`running | cancelling | idle | requires_action | unknown`, open.

- ACP: `v2:StateUpdate`, for every session. In v1, `v1:StateUpdate` exists only for a child, inside `v1:SubagentUpdate.state`. An ACP v1 encoder writes `state` only for children.
- `idle` may carry `stopReason` and `error` (§5.2), as `v1:IdleStateUpdate` does, and `background: [EntityRef]` (terminals, tool calls, subagents that keep running), after `v2:IdleStateUpdate.background`.
- `cancelling` is an extension (§5.3): cancellation was requested and the turn has not ended. ACP has no such state.

### 4.3 Configuration: model, effort, mode

A session's settings are config options, in ACP's shape
`v1:SessionConfigOption`:

- `id`, `name`, `description?`;
- `category?: mode | model | model_config | speed | thought_level`, open;
- `type: select` with `currentValue` and `options`, or `type: boolean` with `currentValue`.

The model is the option with `category: model`. Reasoning effort is
`thought_level`. The operating or permission mode is `mode`.
`config_option_update` carries the full list, as in ACP.

Extension: `options` of a `select` may be absent. An agent may name its
model without listing the others. ACP requires `options`
(`v1:SessionConfigSelect`). An ACP encoder writes the current value as the
only option and reports the loss.

`modes` is the older `v1:SessionModeState`, patched by
`current_mode_update`. ACP says config options supersede modes (ACP v1
docs, Session Config Options). The neutral form keeps `modes` only so that
ACP round-trips. Other codecs leave it absent.

### 4.4 Commands

`commands: [Command]` is `v1:AvailableCommand`: `name`, `description`,
`input?` (`v1:UnstructuredCommandInput`: `hint`). It is replaced whole.

Extension: `source?: builtin | skill | plugin | mcp | user | project`,
open. ACP has no field for where a command comes from. Its unstable v2 adds
skills as a separate entity (`v2u:Skill`).

## 5. Turn

A **turn** is the agent's work on one prompt. It starts when the agent takes
the prompt and ends with an outcome. A turn the agent starts on its own,
without a prompt (a background task finishing, a wake-up), has no
`promptMessageId`.

| Field | Class | Type | Meaning |
|---|---|---|---|
| `turnId` | identity | string | |
| `status` | patchable | `running \| completed`, open | |
| `promptMessageId` | set-once | string? | The user message that started it |
| `causedBy` | set-once | EntityRef? | For a turn the agent started: what woke it (a terminal, a tool call) |
| `cancellation` | set-once | Cancellation? | §5.3 |
| `stopReason` | set-once | StopReason? | §5.2 |
| `error` | set-once | Error? | §14. With `stopReason: error` |
| `startedAt` | set-once | time? | |
| `endedAt`, `durationMs` | set-once | time?, int? | |
| `usage` | patchable | mw.Usage? | The whole turn, as the agent sums it (§13) |
| `cost` | patchable | mw.Cost? | |
| `modelRequests` | patchable | int? | Model requests in the turn (Claude Code `num_turns`) |
| `diff` | patchable | string? | The turn's file changes as one unified diff, as the agent reports it (Codex `turn/diff/updated`) |

ACP:

- v1: a turn is one `session/prompt` request (`v1:PromptRequest`), ending with `v1:PromptResponse.stopReason`.
- v1u: `v1u:PromptResponse.usage` (`v1u:Usage`).
- v2 draft: `session/prompt` only inserts a message (`v2:PromptResponse.messageId`). `v2:IdleStateUpdate.stopReason` ends the work.

`turn_update` is an extension. A stored log must say where turns begin and
end, and why they ended.

### 5.1 Prompts

A turn starts with its prompt, a `user_message` with `delivery: prompt`.
Prompts sent while a turn runs are steering or queued (§5.3, §6.2).

### 5.2 Outcome

`StopReason`, open:

| Value | Meaning | ACP |
|---|---|---|
| `end_turn` | The agent finished | `v1:StopReason` |
| `max_tokens` | The model's output limit ended it | `v1:StopReason` |
| `max_turn_requests` | The agent's limit on model requests ended it | `v1:StopReason` |
| `refusal` | The agent or model refused to continue | `v1:StopReason` |
| `cancelled` | Stopped at the client's or user's request (§5.3) | `v1:StopReason` |
| `error` | Something failed; `error` says what | `v1:IdleStateUpdate` (`v1:ErrorStopReason`); for a v1 top-level prompt, a JSON-RPC error response |
| `max_budget` | A cost or token budget ended it | extension (Claude Code `error_max_budget_usd`) |
| `interrupted` | The agent stopped without ending the turn (its process exited, the connection was lost), and whoever writes the log closed it: a decoder that saw the agent stop, or a native writer recovering from its own records (§7.2) | extension: ACP assumes the agent always answers `session/prompt` |

A native outcome without a match keeps its own string.

### 5.3 Cancellation and steering

**Cancellation** stops a turn at the client's or user's request. These are
the same act:

- ACP `session/cancel` (`v1:CancelNotification`);
- Claude Code `interrupt`;
- Codex `turn/interrupt`;
- pi `abort`.

When cancellation is requested:

- The Turn gets `cancellation: {requestedAt?, by: user | client | host | agent, actionId?, reason?}` (`by` open).
- The session state becomes `cancelling`.

Requesting is not ending:

- A decoder never infers that the agent acknowledged the request, and never marks tool calls `cancelled` because a cancel was sent. Only the agent's own reports change their status. ACP v1 asks clients to mark tool calls cancelled preemptively (ACP v1 docs, Prompt Turn, Cancellation). That is a client's display choice, never written to the log.
- Completion can win the race: a turn that was asked to cancel may still end `end_turn` or `error`, and keeps `cancellation` as the record of the request.

An agent stopping on its own (a timeout, lost context) is not a
cancellation. It is `error` ("internal cancellation" in ACP's cancellation
page).

`cancellation` and the `cancelling` state are extensions. ACP v1 sees only
the request (`session/cancel`) and the outcome (`cancelled`), not the time
between them.

**Steering** delivers a prompt into a running turn: the model sees it at a
later step, and the turn goes on. A **queued prompt** waits for the turn to
end. Both are user messages with their own `delivery` and `deliveryState`
(§6.2).

Steering and queueing are extensions:

- ACP v1 forbids a prompt while a turn runs.
- The v2 draft allows prompts at any time (`v2:PromptRequest.idempotencyKey`, `v2:PromptResponse`) without saying whether they join the running work.

Natively they are Codex `turn/steer`, pi `steer` and `follow_up`, and
Claude Code `priority`.

### 5.4 Step

A **step** is one attempt at one model request, and what it produced.

| Field | Class | Type | Meaning |
|---|---|---|---|
| `stepId` | identity | string | Derived from the native response id where there is one, and the attempt number |
| `turnId` | identity | string? | The turn that makes the request. A pending step (below) may get it later, once (§3.2) |
| `responseId` | set-once | string? | The model API's response id (Claude Code `message.id`) |
| `attempt` | set-once | int? | 1 for the first try |
| `retryOf` | set-once | string? | The step this attempt retries |
| `model` | set-once | string? | |
| `status` | patchable | `pending \| running \| completed \| failed \| cancelled`, open | `pending`: the request is not made yet, only its inputs are known |
| `stopReason` | set-once | mw.StopReason? | In modelwire's words |
| `stopDetail` | set-once | string? | The native stop reason (`mw.Response.StopDetail`) |
| `error` | set-once | Error? | §14: why this attempt failed, with its `retry` where the agent retries it (`attempt`, `maxAttempts`, `delayMs`). With `status: failed` |
| `usage` | patchable | mw.Usage? | This attempt's usage |
| `cost` | patchable | mw.Cost? | This attempt's cost, as the agent reports it |
| `startedAt` / `endedAt`, `durationMs` | set-once | time?, int? | When the request was made and its response ended |
| `inputs` | patchable | [HistoryRef]? | What entered the model's context immediately before this request, in the order the model saw it (§16.2) |
| `output` | patchable | [OutputRef]? | The order of what the model produced (§5.5) |
| `seqOrderIsModelOrder` | set-once | bool? | The codec states that the step's outputs appear in the log in the order the model produced them (§5.5) |

A codec may create a step before its request is made: `status: pending`,
with the `inputs` known so far. A pending step makes the model's next input
explicit (§16.2). Its `turnId` may be absent while the turn that will make
the request is not known. A result that ends one turn, for instance, is
input to a request of a turn that has not started.

Each attempt is its own step. Its outputs are its own entities, with ids
derived from its own step (attempt-specific identity). When an attempt is
superseded by a retry, its outputs are retracted with reason
`superseded_attempt`, so the history keeps only what the model said in the
attempt that counted.

Extension: ACP does not expose model requests.

### 5.5 Output order

`output` lists, in the order the model produced them, the references to what
the step yielded: `[{ref: EntityRef, part?: int}]`.

- `ref` names a message, thought or tool call.
- `part` is an index into that message's content entries (§6.1). Without it, the whole message is meant.
- An expanded `resource_link` entry contributes its whole `expansion`, in order, at its place.

A **HistoryRef** is `{ref: EntityRef, part?: int}` with the same meaning. It
names one item of the history: a delivered user or session message, a tool
call's result, or (with `part`) one entry of a step's output.

An authoritative snapshot (§3.3) that changes a message's entries must come
with the step's `output` updated to match. A reader that finds an
OutputRef pointing past the message's entries marks the projection
incomplete.

Together with the Parts' own modelwire identity, `output` is what lets the
history projection (§16) rebuild the assistant message exactly, with text,
reasoning and tool calls interleaved as they were. That identity is
`mw.Part.ID`, `Group`, `Origin`, `Signature` and `Cache`, and a tool call's
`modelPart` (§7).

A step without `output` gives order only by `seq`. The projection is then
`partial` (§16.5) unless the step has `seqOrderIsModelOrder: true`.

## 6. Messages

A **message** is content one side said, of kind `user_message`,
`agent_message` or `agent_thought` (`v2:UserMessage`, `v2:AgentMessage`,
`v2:AgentThought`; in v1, the chunks of `v1:SessionUpdate`).

| Field | Class | Type | ACP |
|---|---|---|---|
| `messageId` | identity | string | `v1:ContentChunk.messageId` (optional in v1, required in v2) |
| `content` | clearable, chunked | [Content] (§6.1) | `v1:ContentChunk.content`; `v2:AgentMessage.content` (`null` or `[]` clears, as in v2) |
| `status` | patchable | `live \| final \| cancelled`, open | extension (§6.3) |
| `stepId` | identity | string? | extension (§5.4) |
| `delivery` | set-once | `prompt \| steer \| queued`? | extension, user messages (§6.2) |
| `deliveryState` | patchable | `pending \| delivered \| withdrawn`? | extension, user messages (§6.2) |
| `deliveredTurnId` | set-once | string? | extension: the turn the message was delivered into |
| `contextContent` | clearable | [Content]? | extension: what the model sees in place of `content`: where the agent replaced it in context and kept the original for the record (pi `context_edit` with a replacement), or transformed it between the conversation and the model from the start (§16.8) |
| `actionId` | set-once | string? | extension: the client action that sent it (§18) |
| `source` | set-once | `user \| command \| synthetic`, open? | extension, user messages (§6.2) |
| `command` | set-once | {name, input?}? | extension, with `source: command` |
| `causedBy` | set-once | EntityRef? | extension: what this message reports, for a synthetic message written because something happened (a watched process printed, a background task ended) |
| `model` | set-once | string? | extension: the model that wrote it, when it differs from the session's |
| `cancelledKept` | set-once | bool? | extension: for a `cancelled` message, whether the agent keeps its content in the model's context. Set by the codec from the agent's behaviour (§16.1) |
| `phase` | set-once | `commentary \| final_answer`, open? | extension: the model API's own marking (OpenAI `phase`, carried by Codex and pi) |

Messages between sessions are SessionMessages (§11.2), not user messages.

### 6.1 Content

Content is a list of **content entries**, `[Content]`, in order. A content
entry is one of two kinds:

| `kind` | Fields | What it is |
|---|---|---|
| `part` | `part: mw.Part`; `meta?: ContentMeta` | Model content: what a model API carries. `part` is modelwire's, unchanged |
| `resource_link` | `link: ResourceLink`; `delivery?`; `expansion?: [mw.Part]` | A reference to a resource, not model content (below) |

Every entry, every `ContentMeta` and every `ResourceLink` may carry `extra`
(§19). ACP's `_meta` on the block is `extra.acp._meta` on the entry. Unknown
neutral fields at any of these places are kept where they are.

`ContentMeta` is agentwire's metadata beside a Part, for what the agent
states and modelwire's `mw.Media` does not hold, since `mw.Media` is what
model APIs carry:

- `uri?`: where the content came from (ACP `ImageContent.uri`, `EmbeddedResource` `uri`, a local file path as a `file:` URI);
- `name?`, `title?`, `description?`;
- `size?: uint`: bytes;
- `width?`, `height?: uint`: pixels, for images and video;
- `annotations?`: `v1:Annotations`;
- `embedded?: text | blob`: the source form of an ACP embedded resource (`v1:TextResourceContents` or `v1:BlobResourceContents`). The Part holds the bytes either way: for `text`, the UTF-8 encoding of the text. So the block can be written back in its own form.

- `sha256?`: the SHA-256 of a media Part's bytes, in lowercase hex, with `size` their length.

`meta` never changes what the model receives. The history projection
(§16) uses only `part`.

**Media held by the host.** A host may keep media bytes outside the log,
by digest. A content entry whose Part is media with no `data`, `url` or
`file_id`, and whose `meta` gives `sha256` (and `size`), says so: the model
received the bytes whose SHA-256 that is, and the host holds them. The
Part enters the history without its bytes, carrying its `sha256` and
`size` in `extra.agentwire` (§16.1) for the host to fetch them by, and the
projection reports `external_content` with the entity's ref (§16.6). Media with neither bytes
nor a digest says nothing of where its bytes are.

Rules for content:

- A user or agent message holds text, media and file Parts, and references.
- A thought holds `reasoning` Parts.
- Tool calls and their results are ToolCalls (§7), not content.
- A Part's model-only data (`signature`, `reasoning.encrypted`, `origin`, `cache`, `id`, `group`) is kept.

**References.** `ResourceLink` is ACP's `v1:ResourceLink`: `uri`, `name`,
`title?`, `description?`, `mimeType?`, `size?`, `annotations?`. A reference names a resource
the agent may read. It is not something a model API carries, so it is never
an `mw.Part`. What the model got for it depends on the agent. The codec
states it in `delivery`:

- `none`: the agent sends the model nothing for the reference.
- `expanded`: the agent turned it into model content. `expansion`, where the agent reports it, holds the Parts the model received. Without `expansion`, the content is not known.
- absent: not known.

A codec sets `delivery` only from the agent's documented or observed
behaviour, which codecs.md states per codec, and otherwise leaves it absent.

**Inline position is order.** Text and media that the user interleaved are
consecutive entries: text, image, text. No entry holds an offset into
another. A codec whose native format places media by offset splits the text
at those offsets. It keeps the native offsets in `extra` only where an exact
round-trip to that format needs them.

ACP `v1:ContentBlock` and content entries:

| ACP block | Content entry | Notes |
|---|---|---|
| `text` (`v1:TextContent`) | `part`: `text` | |
| `image` (`v1:ImageContent`: `data`, `mimeType`, `uri?`) | `part`: `image` (`Media{Data, MIMEType}`); `meta.uri` | |
| `audio` (`v1:AudioContent`) | `part`: `audio` | |
| `resource_link` (`v1:ResourceLink`) | `resource_link` | |
| `resource` (`v1:EmbeddedResource`) with `v1:TextResourceContents` / `v1:BlobResourceContents` | `part`: `document`, or `file` by MIME type (`Media{Data, MIMEType}`); `meta.uri`; `meta.embedded` | |
| `annotations` (`v1:Annotations`) on any block | `meta.annotations`; on a `resource_link`, `link.annotations` | |
| text of an `agent_thought_chunk` | `part`: `reasoning` (`Reasoning{Text}`) | |

**Chunks.** A chunk update carries exactly one of:

- `content: Content`: a new entry, appended;
- `delta: mw.Delta`: a continuation of the last entry's Part. It is applied as modelwire applies a stream delta (`mw.Delta`): `Text` appends, `Signature` and `Encrypted` replace, and `Citation` is added to the Part's citations as given.

A codec writes a `delta` only with native evidence that the text continues
the same model part. Examples:

- the same content-block index of one Anthropic stream;
- the same item id and summary or content index in Codex;
- the same `contentIndex` in pi.

Otherwise it writes a new entry. Two entries are never merged because
their fields look alike. A `delta` whose last entry is not an open `part`
entry, or whose Part type cannot take it, is dropped and reported
`invalid`.

Citation offsets are kept as the Origin dialect gave them. modelwire's
`mw.Citation` says the dialect's raw form tells what they count. No offset
is adjusted. A cache marker (`mw.Part.Cache`) belongs to its Part, and a
delta never sets one, so continuing a Part cannot move a cache boundary.

### 6.2 User messages

`delivery`, set once when the message is sent:

- `prompt` starts a turn.
- `steer` is for a running turn.
- `queued` waits for the running turn to end.

`deliveryState`:

- `pending`: sent but not yet given to the model.
- `delivered`: given to the model. Where it entered the context is §16.2's business.
- `withdrawn`: removed before delivery.

A codec sets `delivered` only where the agent reports delivery. Examples:
Claude Code `queued_command` attachments, pi `message_start` for a queued
message, Codex `item/started` for a steered `userMessage`. Where the agent
reports nothing, `deliveryState` stays absent and the history projection is
`partial` at that point (§16).

`source`:

- `user`: typed by the user.
- `command`: the expansion of a slash command.
- `synthetic`: written by the agent or its host, never typed: a system reminder, a hook's added context, a skill's text, a background task's report.

A codec sets `source` only from what the agent's protocol marks, and
otherwise leaves it absent.

### 6.3 Live and final

A message is `live` while its content streams, `final` when complete, and
`cancelled` when cut off by cancellation (keeping its content). Content
arrives as chunks or as a whole `content`. An authoritative snapshot replaces the
accumulated chunks (§3.3).

`status` is an extension. ACP v1 ends a message only by a changed
`messageId` (ACP v1 docs, Message IDs), and v2 has no final marker.

## 7. Tool calls

A **tool call** is an action the agent takes on the model's request, or on
the user's (`initiator`). It is ACP's `v1:ToolCall` / `v1:ToolCallUpdate`,
extended.

| Field | Class | Type | ACP |
|---|---|---|---|
| `toolCallId` | identity | string | `v1:ToolCall.toolCallId` |
| `title` | patchable | string? | `v1:ToolCall.title` (required in v1. An encoder without one writes `name`) |
| `name` | set-once | string? | `v1:ToolCall.name` (correctable, §3.2) |
| `kind` | patchable | ToolKind? | `v1:ToolCall.kind` (§7.1) |
| `status` | patchable | ToolCallStatus? | `v1:ToolCall.status` (§7.2) |
| `input` | patchable while pending | JSON? | `v1:ToolCall.rawInput`: the arguments as the model sent them |
| `dispatchedInput` | set-once | JSON? | extension: the arguments the agent dispatched, as it reports them, where middleware or an approved edit (`answer.updatedInput`, §9.1) may have changed them. Absent: not reported |
| `modelPart` | set-once | mw.Part? | extension: the `tool_call` Part as the model API produced it (`ID`, `Origin`, `Signature`, `Group`, `ToolCall.Name`, `Namespace`, `Freeform`). Its `ToolCall.Arguments` is written as `null` and `Input` left out: the arguments are `input`, in one place |
| `content` | clearable, chunked | [ToolCallContent]? | `v1:ToolCall.content` (§7.4) |
| `locations` | clearable | [{path, line?: uint}]? | `v1:ToolCall.locations` (`v1:ToolCallLocation`) |
| `rawOutput` | patchable | JSON? | `v1:ToolCall.rawOutput` |
| `detail` | sub-field patches | Detail? | extension (§7.3) |
| `result` | patchable | mw.ToolResult? | extension (§7.5) |
| `contextResult` | clearable | mw.ToolResult? | extension (§7.5): what the model sees in place of `result`, where the agent replaced it in context and kept the original for the record (pi `context_edit` with a replacement) |
| `contextOmitted` | patchable | bool? | extension (§7.5): the agent dropped the result from its context (pi `context_edit` without a replacement) |
| `modelResultPart` | patchable | mw.Part? | extension: for a tool the model API runs itself, its `server_tool_result` Part as the API returned it (§7.5) |
| `resultDelivery` | patchable | `delivered \| not_delivered`? | extension (§16.2). Absent: not known |
| `server` | set-once | string? | extension: the MCP server of the tool |
| `stepId` | identity | string? | extension (§5.4) |
| `parentToolCallId` | identity | string? | extension (§11.4) |
| `initiator` | set-once | `model \| user`, open? | extension. `user`: the user ran it directly (pi `bash`, Codex `userShell`, Claude Code `!` commands). Absent: the model |
| `startedAt` / `endedAt`, `durationMs` | set-once | time?, int? | extension |

`input` is JSON. For a freeform tool (`mw.ToolCall.Freeform`), `input` is a
JSON string. While arguments stream, the call stays `pending` and `input`
is absent. A codec may keep the partial text in `extra`.

`input` is what the model emitted, and stays so: the model history is
rebuilt from it (§16.1). What the agent ran, where it reports it, is
`dispatchedInput`, which has no effect on the history. Three objects are
kept apart:

- the call the model emitted: `input`;
- what a request presents for approval: the request's `presentedInput`, bound by its `revision` and `inputDigest` (§9);
- the action dispatched: `dispatchedInput`.

A dispatch to another tool than the one the model named is not a changed
input. It is a tool call of its own. Policy and credentials are none of
these, and stay out of the neutral form.

### 7.1 Kind

`ToolKind` is `v1:ToolKind`: `read`, `edit`, `delete`, `move`, `search`,
`execute`, `think`, `fetch`, `switch_mode`, `other`. It is a display
category. What the action is, `detail.type` says. `v2:ToolKind` is open,
and a v1 encoder writes unknown kinds as `other`.

### 7.2 Status

`ToolCallStatus` borrows `v2:ToolCallStatus`: `pending`, `in_progress`,
`paused`, `completed`, `failed`, `cancelled`. It adds two values:

- `declined`: refused permission, so it never ran.
- `interrupted`: the call's outcome is not known and will not be reported. Whether it ran is not known.

ACP v1 has `pending`, `in_progress`, `completed` and `failed`
(`v1:ToolCallStatus`). A v1 encoder writes:

- `paused` as `in_progress`;
- `cancelled`, `declined` and `interrupted` as `failed`, with the neutral value in `_meta`.

`declined` exists because ACP does not separate refused from failed, which
clients show differently.

Final statuses are `completed`, `failed`, `cancelled`, `declined` and
`interrupted`. They come from the agent's own account of the call:

- `completed`, `failed`, `cancelled` and `declined` only from the agent's report of the call's outcome (§5.3). A decoder observing a protocol never infers them: not `cancelled` because a cancel was sent, not `failed` because the connection was lost or the process exited.
- `interrupted` states only that the outcome is unknown. Two writers write it:
  - A native writer: the agent, or a recovery writer acting on the agent's own durable records, for a call the records show begun (its intent recorded, perhaps dispatched) with no result recorded. A crash after recording the intent and before dispatch, and one after execution and before recording the result, are the same to the log: neither establishes that the tool failed, or that it did not run.
  - A decoder, for a call still open when the agent stopped (§5.2 `interrupted`) where the native record gives no outcome.

A writer that knows no result reached the model, because the turn ended
before one could, also writes `resultDelivery: not_delivered`, so the
history is complete without it (§16.1).

An `interrupted` call is never re-run automatically, by a reader, a
replaying client or a recovery writer: its effects may have happened. It is
not shown or reported as failed. Running the action again is a new
decision, and a new tool call.

### 7.3 Detail

`detail` describes the action, discriminated by `type`. `type` is set once.
A `detail` patch replaces individual fields of the detail object. A field it
leaves out is unchanged. A list field (`changes`, `matches`, `actions`) is
replaced whole.

It is an extension. ACP leaves the call's structure to untyped
`rawInput`/`rawOutput`, so a client cannot show a command's exit code or an
edit's diff across agents. A codec sets `detail` only for tools whose
schema it knows. Every other tool gets `type: tool`, the raw fallback.

| `type` | Usual kind | Fields |
|---|---|---|
| `command` | `execute` | `command: string`; `argv?: [string]`; `cwd?`; `background?: bool`; `terminalId?` (§8); `output?` (merged stdout and stderr, display); `stdout?`, `stderr?` (display); `exitCode?: int`; `signal?`; `timedOut?: bool`; `actions?: [CommandAction]` |
| `file_change` | `edit`, `delete`, `move` | `changes: [FileChange]` |
| `read` | `read` | `path`; `line?: uint` (1-based); `limit?: uint` |
| `search` | `search` | `query`; `scope: files \| content \| web`, open; `path?`; `glob?`; `matches?: [{path?, line?, text?, url?, title?}]` |
| `fetch` | `fetch` | `url`; `prompt?`; `status?: int`; `contentType?` |
| `todo` | `think` / `other` | `planId`: the plan (§10) the call wrote |
| `plan_exit` | `switch_mode` | `planId?`; `modeId?` |
| `question` | `other` | `requestId`: the question (§9.2) the call asked |
| `subagent` | `other` | `action: spawn \| send \| wait \| resume \| interrupt \| close \| list`, open; `sessionIds: [string]`; `agentType?`; `prompt?`; `background?: bool` |
| `watch` | `execute` / `other` | `terminalId?`; `until?: time`. A process whose output the agent waits on, which may wake it (§8.1) |
| `mcp` | `other` | `server`; `tool` |
| `tool` | any | none. `name`, `input`, `rawOutput` and `result` say everything known |

`CommandAction` is `{type: read | list_files | search | unknown, command,
path?, query?}` (`type` open): the agent's own parse of a command (Codex
`commandActions`). The neutral form parses no commands.

`FileChange`:

| Field | Type | Meaning |
|---|---|---|
| `operation` | `add \| delete \| modify \| move \| copy \| write`, open | `v2:DiffChange.operation`. `write`: the whole file written, existence before unknown (an ACP encoder writes `modify`) |
| `path` | string | After the change (for `delete`, the file deleted) |
| `oldPath` | string? | `move`, `copy` (`v2:DiffPathPairChange.oldPath`) |
| `oldText`, `newText` | string? | Whole content before and after (display). Absent: not known, or not applicable |
| `patch` | string? | Unified diff as the agent made it (display) |
| `edits` | [{oldText, newText, replaceAll?: bool}]? | String replacements as the model asked (Claude Code `Edit`, pi `edit`) |
| `fileType` | `text \| binary \| directory \| symlink`, open? | `v2:DiffChange.fileType` |

A codec fills only what the agent states and computes no diffs. ACP v1
shows file changes as `v1:Diff` (`path`, `oldText?`, `newText`) content.
The v2 draft's `v2:Diff` (`changes`, `patch`) holds `operation`, `path`,
`oldPath` and `fileType`.

### 7.4 Content

`content` is what the call shows the user (`v1:ToolCallContent`):

- `{type: content, content: Content}` (`v1:Content`, with the entry as in §6.1);
- `{type: diff, path, oldText?, newText}` (`v1:Diff`);
- `{type: terminal, terminalId}` (`v1:Terminal`);
- `{type: session, sessionId}` (`v1:SessionReference`).

`tool_call_content_chunk` appends one item (`v2:ToolCallContentChunk`). In
v1, content is replaced whole on every update.

`content` is presentation and `detail` is meaning. A native decoder fills
`content` only with what the agent displays. An ACP encoder derives
`content` from `detail` when `content` is empty.

### 7.5 Result

`result` is what the model received back, an `mw.ToolResult` (`CallID`,
`Content`, `IsError`). It can differ from `rawOutput` and from what the user
saw. What was read or fetched is here, not in `detail`. Extension: ACP does
not say what the model saw.

An agent may later replace a result in its context while keeping the
original for the record, or transform it before the model sees it at all
(§16.8). `contextResult` is then what the model sees from that point on, or
from the start, as `contextContent` is for a message (§6); `result` stays the
original, and `contextResult` keeps its `CallID`, `IsError` and other
fields unless the agent changed them. An agent that drops a result from its
context sets `contextOmitted: true`: the result contributes nothing from
then on. It was delivered all the same: `resultDelivery` stays `delivered`,
and a step that listed it among its inputs is not in conflict (§16.1).

Tools the model API runs itself (`mw.ServerToolCall` / `mw.ServerToolResult`)
are tool calls too:

- `modelPart` is their `server_tool_call` Part, whose `ServerToolCall.Input` is written as `null`: the input is `input`.
- `modelResultPart` is the `server_tool_result` Part.
- `result` stays absent.

The model saw both within the assistant's own message, not as a tool
message (§16.1).

For a freeform tool (`mw.ToolCall.Freeform`), `input` is the JSON string of
the free text. In the model's Part it belongs in `ToolCall.Input`, with
`Arguments` written as `null`.

## 8. Terminals

A **terminal** is a process whose output streams and may outlive the call
that started it.

| Field | Class | Type |
|---|---|---|
| `terminalId` | identity | string |
| `command`, `cwd` | set-once | string? |
| `output` | chunked, replaceable | string? (UTF-8; invalid bytes replaced by U+FFFD; display) |
| `exitStatus` | set-once | {exitCode?: int, signal?}? (present once exited) |
| `status` | patchable | `running \| exited \| cancelled \| interrupted`, open? |
| `toolCallId` | set-once | string? |

ACP: `v2:TerminalUpdate`, `v2:TerminalOutputChunk` (agent-owned terminals,
output as base64 bytes). In v1, terminals belong to the client:

- `terminal/create` (`v1:CreateTerminalRequest`);
- `terminal/output` (`v1:TerminalOutputResponse`).

A command that completes within its call needs no terminal.

`status` says how a terminal ended where `exitStatus` cannot: `cancelled`,
stopped at a request, as the agent reports it (§5.3); `interrupted`, its
end unknown and not to be reported, as a tool call's (§7.2), so it is never
restarted automatically. `exited` goes with `exitStatus`. A terminal with an
`exitStatus` or a final `status` takes no more output: later chunks are
late (§3.3).

### 8.1 Watches

A **watch** is a process the agent starts so that its output can wake the
agent later (Claude Code `Monitor`, background tasks that notify). There is
no watch entity. A watch is:

- a tool call with `detail.type: watch` (or `command`), linked to
- a terminal holding its output, and,
- each time it wakes the agent, a `user_message` with `source: synthetic` whose `causedBy` names the terminal or tool call, and a turn with the same `causedBy` where the wake-up starts one.

When a watch fires and whether it wakes the agent are the agent's and the
host's policy. The log records only what happened.

## 9. Requests: permissions and questions

A **request** is the agent asking the user something and waiting.
`request_update` records each request, its answer, and the answer's
progress. Extension: in ACP, `session/request_permission` and
`elicitation/create` are JSON-RPC exchanges that no stored record holds.

| Field | Class | Type | Meaning |
|---|---|---|---|
| `requestId` | identity | string | Persistent (§2.2), derived; the transport id is `native.correlation` |
| `type` | identity | `permission \| question` | |
| `revision` | patchable | int | 1 at creation. Raised whenever what the request asks changes, and only then (§9.3) |
| `status` | patchable | `pending \| submitted \| answered \| cancelled \| expired`, open | §9.3 |
| `toolCallId` | identity | string? | |
| `permission`, `question` | patchable (with `revision`) | Permission? / Question? | |
| `presentedInput` | patchable (with `revision`) | JSON? | The arguments the request presents for approval, as the agent reports them: the call's `input`, or arguments middleware rewrote before asking. Absent: not reported |
| `inputDigest` | patchable (with `revision`) | string? | SHA-256 of the canonical JSON (RFC 8785) of the input the request is about, as of this revision: `presentedInput` where set, else the tool call's `input`. A check that the input did not change, not a commitment to its exact value (§9.3) |
| `answer` | set-once | Answer? | Bound to a revision (§9.3) |
| `answeredBy` | set-once | `user \| policy \| hook`, open? | `policy`: a rule or mode decided without asking |
| `expiresAt` | patchable | time? | When the request lapses unanswered, as its writer states it. The request becomes `expired` when its writer says so: a reader has no clock |
| `incomplete` | patchable | bool? | A semantic field was omitted at the bounds (§20) |

### 9.1 Permission

ACP: `session/request_permission`, `v1:RequestPermissionRequest`
(`toolCall: v1:ToolCallUpdate`, `options: [v1:PermissionOption]`).
`toolCall` is applied to the ToolCall entity. The request names
`toolCallId`.

| Field | Type | ACP |
|---|---|---|
| `title` | string? | `v2:RequestPermissionRequest.title` |
| `description` | string? | `v2:RequestPermissionRequest.description` |
| `subject` | Subject? | `v2:RequestPermissionSubject` (§9.1.1) |
| `options` | [PermissionOption] | `v1:PermissionOption`: `optionId`, `name`, `kind: allow_once \| allow_always \| reject_once \| reject_always`; extension `effect` (below) |
| `rules` | [Rule]? | extension: what an `*_always` option would remember |
| `reason` | string? | extension (Claude Code `decision_reason`, Codex `reason`) |
| `paths` | [string]? | extension (Claude Code `blocked_path`, Codex `grantRoot`) |

#### 9.1.1 Subjects

- `{type: tool_call, toolCallId}`
- `{type: command, command, cwd, toolCallId?, terminalId?}`

v1 has the tool call only. The neutral form adds two subjects, both of
which Codex asks:

- `{type: network, host, protocol?}`
- `{type: permissions, permissions: JSON}`

and one for data leaving the machine, which a host asks before it sends
data on:

- `{type: data_release, destination?, categories?: [string], count?: uint}`: where the data goes (a host or a service), the kinds of data, in the host's words, and how many items.

**Effects.** An option's `kind` says whether the choice is remembered
(`*_once`, `*_always`) and, by its prefix, whether it allows. Its `effect`
says what it does where that is more than allow or reject:
`allow | reject | allow_modified` (closed). `allow_modified` allows the
action as the option changes it (send a transformed version, say), as its
`name` says; it pairs with an `allow_*` kind. Absent, the effect is the
kind's: `allow` for `allow_*`, `reject` for `reject_*`. An effect that
contradicts its kind leaves the option without a meaning an answer can rely
on. Wherever this document speaks of an allow or a reject option, it means
the option's effect.

`Rule` is `{optionId, scope?: session | project | user, kind, value:
JSON}` (`scope` open), in the agent's terms: Claude Code
`PermissionUpdate`, a Codex exec-policy amendment. ACP's `allow_always` says
only that something is remembered.

Answer:

| Field | Type | ACP |
|---|---|---|
| `outcome` | `selected \| cancelled` | `v1:RequestPermissionOutcome` |
| `optionId` | string? | `v1:SelectedPermissionOutcome.optionId` |
| `message` | string? | extension (Claude Code deny `message`) |
| `updatedInput` | JSON? | extension (Claude Code `updatedInput`): the arguments the answer has the call run with. An agent that runs it with them reports them as the call's `dispatchedInput` (§7) |
| `rules` | [Rule]? | extension: the rules remembered |
| `interrupt` | bool? | extension (Claude Code `interrupt`; Codex `cancel`) |

An answer's fields go with its choice: `updatedInput` with an `allow_*`
option; `rules` with an `*_always` option, each rule naming that option;
`message` and `interrupt` with a `reject_*` option. With `outcome:
cancelled` the answer holds none of them.

Native decisions:

| Native | Option kind |
|---|---|
| Codex `accept` | `allow_once` |
| Codex `acceptForSession` | `allow_always`, session rule |
| Codex `decline` | `reject_once` |
| Codex `cancel` | `reject_once` + `interrupt` |
| Claude Code `allow` | `allow_once`; `allow_always` with rules |
| Claude Code `deny` | `reject_once` |

### 9.2 Questions and forms

ACP: `elicitation/create` (`v1:CreateElicitationRequest`), form mode
(`v1:ElicitationFormMode.requestedSchema`) or URL mode
(`v1:ElicitationUrlMode.url`), optionally scoped to a tool call
(`v1:ElicitationSessionScope`).

| Field | Type | ACP |
|---|---|---|
| `message` | string | `v1:CreateElicitationRequest.message` |
| `mode` | `form \| url`, open | `mode` |
| `schema` | ElicitationSchema? | `v1:ElicitationFormMode.requestedSchema` |
| `url` | string? | `v1:ElicitationUrlMode.url` |
| `questions` | [Question]? | extension |

`ElicitationSchema` is ACP's: an object of primitive properties
(`v1:ElicitationPropertySchema`). A property is one of:

- `string` (single select through `enum` / `oneOf`);
- `number`, `integer`, `boolean`;
- `array` for multi-select (`v1:MultiSelectPropertySchema`).

`Question` is `{id, header?, question, options: [{label, description?}],
multiSelect?, allowOther?, secret?}`, for agents that ask lists of
multiple-choice questions:

- Claude Code `AskUserQuestion`;
- Codex `request_user_input`;
- pi `select`.

A codec fills both `questions` and an equivalent `schema`. `secret` marks an
answer not to be shown or stored in clear (Codex `isSecret`). ACP form mode
is for non-sensitive data, so an ACP encoder never sends a secret question
as a form.

The `label`s of one question's options are distinct, so an answer names one
option. A question takes free text when `allowOther` is true, and when it
has no options: it is then a free-text question.

The answer is `{action: accept | decline | cancel, content?: {name:
value}, notes?: {id: string}}`: `v1:CreateElicitationResponse`,
`v1:ElicitationAcceptAction`, and `notes` an extension.

- For `questions`, `content` is keyed by question `id`. A single-choice or free-text question takes a string, a `multiSelect` one a list of distinct strings (empty: none chosen). Each string is an option's `label`, or free text where the question takes it. A question the answer leaves out is unanswered.
- For a form (`schema` without `questions`), `content` is keyed by property name, each value of its property's type: a string, number, integer or boolean, or a list of strings for a multi-select.
- `notes` is free text the user adds beside a question's answer, keyed by question `id`: a choice and a remark on it, which `content` alone cannot hold. It goes only with `accept`, and only for questions the answer answers.

`content` and `notes` go only with `accept`. An encoder whose agent has no
place for a note rejects an answer that has one (§18).

### 9.3 Answer binding and progress

An answer is bound to what was asked: `answer.revision` and
`answer.inputDigest` name the revision and input it answers, and `optionId`
must be one of that revision's options. An answer that does not match the
request's current revision is not sent. The encoder rejects it, and the
client must answer again.

The revision is the binding. The agent raises it whenever what it asks
about changes, and applies an answer only to the revision pending on its
side, to the input it holds.

**Revisions.** What a request asks is its `permission` and its `question`,
each whole, its `presentedInput`, and its `inputDigest`. Its writer creates
it at revision 1, raises the revision whenever any of these changes, and
leaves it as it is while they do not: a change of `status`, an answer,
`answeredBy` or an acknowledgement leaves it unchanged. It never goes back.

A reader holds each update to this, comparing revisions as numbers, by
value. A lower revision, or a change to a value of what is asked that the
request holds without a higher revision, is a `conflict` (§17): the reader
keeps what it had and applies the rest of the update. A value not reported
before is filled, not changed. A value omitted at the bounds is compared by
its omission's digest: another value is a change, and so is any value where
only part of the omitted one was read and no digest kept, as it cannot be
shown to be what was asked. Where the request holds no revision, any
revision is a raise. A reader does not require a request to begin at
revision 1, as a log may begin after earlier revisions, nor does it flag a
raise without a change.

Before it sends an answer, an encoder checks it against the request it
answers: the request pending, the revision and input it names, options the
request offers (only a reject option or `cancel` for an incomplete
request), and for questions and forms the values §9.2 types. Package
`request` makes these checks (`CheckAnswer`), and says which member of the
answer breaks which rule. `inputDigest` is a check beside the revision,
to catch an input that changed under an unchanged revision. It is computed
on canonical JSON, which writes each number as its nearest double (§3.1):
inputs that differ only in numbers no double holds exactly (integers beyond
2^53, long decimals) have one digest. The digest is therefore no
authorization commitment to an exact input, and nothing in the neutral form
is one. An application that must bind an approval to exact values keeps
the values it approved and compares them itself; a tool whose input must
carry such numbers exactly carries them as strings.

Progress, where the protocol exposes it:

- `submitted`: the client sent the answer.
- `answered`: the agent acknowledged it: Codex `serverRequest/resolved`, or the agent's next report on the subject.

Where the protocol has no acknowledgement (ACP, Claude Code control
responses, pi), the request becomes `answered` at submission, with
`answer.acknowledged: false`.

**Replay never re-sends.** A request read from a log is state. An encoder
sends an answer only for a request pending on the live connection, matched
by a correlation id that connection issued. A logged answer is never sent
again, on reconnect or replay.

**Omitted subjects.** A request with an omitted semantic field (§20.2) is
`incomplete`. It can be answered only with a reject option or `cancel`. The
encoder refuses every option whose effect allows, `allow_modified`
included, for it.

## 10. Plans

A **plan** is the agent's list of steps or its plan as a document.

ACP:

- `v1:Plan` (`entries`) is one unnamed checklist.
- `v1:PlanUpdate` / `v1:PlanRemoved` are identified plans (`v1:PlanUpdateContent`: `items` / `markdown`).

| Field | Class | Type | ACP |
|---|---|---|---|
| `planId` | identity | string | `v1:PlanId` (`n:`). The unnamed plan of a session (`v1:Plan`) has the derived id `d:` (codec, `plan`, `null`) |
| `type` | set-once | `items \| markdown` | `v1:PlanUpdateContent.type` |
| `entries` | patchable, entry ops | [PlanEntry]? | `v1:PlanItems.entries` |
| `content`, `path` | patchable | string? | `v1:PlanMarkdown` |
| `explanation` | patchable | string? | extension (Codex `explanation`) |
| `toolCallId` | set-once | string? | extension |
| `complete` | patchable | bool | extension (§10.1) |

`PlanEntry` is `v1:PlanEntry` (`content`, `priority`, `status: pending |
in_progress | completed`), with extensions:

- `id?`: a stable entry id;
- `activeForm?`: the entry's wording while in progress (Claude Code);
- `priority` is optional. ACP requires it; an ACP encoder writes `medium` and marks it unstated.

`plan_update` replaces the whole plan and sets `complete: true`. That is
the normal case. `plan_removed` removes the plan. `plan` replaces the
unnamed plan.

### 10.1 Entry operations

For agents that change a plan one entry at a time (Claude Code `TaskCreate`
/ `TaskUpdate`):

- `plan_entry_update {planId, entry, after?}` upserts the entry with `entry.id`. The fields it carries replace the entry's fields.
- `plan_entry_removed {planId, entryId}` removes it.

Order:

- A new entry goes after the entry `after` names. `after: null` puts it first. No `after` puts it last.
- For an existing entry, `after` moves it. Without `after` it stays in place.
- An `after` naming an unknown entry puts it last and reports `conflict`.

An entry operation on an unknown plan creates an `items` plan with
`complete: false`. Its full contents were never stated, only the
operations. A later `plan_update` makes it complete.

Entry operations are an extension. ACP replaces plans whole. An ACP encoder
sends the materialized plan as `plan_update` after each operation only
while `complete` is true. An incomplete plan is not sent, and the loss is
reported.

## 11. Subagents

A **subagent** is a child session the agent creates and owns, with its own
`sessionId` and log. ACP: `v1:SubagentUpdate`, on the parent's log, with
`sessionId`, `title?`, `description?`, `capabilities?`, `state?`, `cwd?` and
`additionalDirectories?`. Nesting is to any depth, as in ACP.

### 11.1 Writers

Every entity has one writer.

- The child's log owns the child's Session and everything the child does: messages, tool calls, requests and state.
- `subagent_update` in the parent's log writes the parent's **subagent record**: what the parent says about the child. That is ACP's fields, plus `agentType?` (Claude Code `subagent_type`) and `toolCallId?` (the creating call).

The record's `state` is the parent's view. It may differ from the child's
own `state_update`, and both are kept. The record's fields are clearable, as
in ACP.

The delegating tool call has `detail.type: subagent` and `{type: session,
sessionId}` content (`v1:SessionReference`).

A child's usage is its own. A parent's `cost` includes its descendants', as
in ACP.

### 11.2 Session messages

What the parent sends the child and what comes back are **session
messages** (`v1:SessionMessage`, `v1:SessionMessageChunk`: `messageId`,
`senderSessionId?`, `recipientSessionId?`, `senderMessageId?`,
`recipientMessageId?`, `content?`), with content as `[Content]` (§6.1). The two views have separate
`messageId`s, as in ACP. The neutral form adds `correlationId`: the same
persistent id on both views, derived from the sender's session and outgoing
message id, so that the two logs can be joined. Without evidence that two
views are one message, it is absent, and ACP's rule against linking by
equal ids alone holds.

For model history (§16), the incoming view is input to the recipient,
placed where it arrived, as user-role content. The outgoing view enters the
sender's history only through the tool call that sent it.

### 11.3 Ordering and partial children

A child's first update is preceded by its announcement in the parent's log,
as ACP requires. A decoder that sees child activity before it knows the
parent buffers that activity, within a bound (§20.5). Past the bound, it
writes the child's log with `parentSessionId` absent and
`unresolvedParent: {native ref}`, and reports a loss. It never guesses a
parent.

A child log that holds only what the agent forwarded (Claude Code forwards
tool use and results, and text only when asked) has header `history:
partial` (§3.1). The child's id is the agent's own where there is one
(Claude Code `agent_id`, Codex thread id). Otherwise it is derived from the
parent session and the delegating tool call.

### 11.4 Nested tool calls

A tool call made inside another tool's run, in the same session, has
`parentToolCallId` (Codex code-execution runs, pi `codemode`). Extension:
ACP does not nest tool calls.

## 12. Compaction

A **compaction** replaces older model context with a summary. ACP:
`v1:CompactionUpdate` (`compactionId`, `status: in_progress | completed |
failed | cancelled`, `summary?`, `error?`), `v1:CompactionSummaryChunk`.

| Field | Class | Type | Meaning |
|---|---|---|---|
| `compactionId` | identity | string | |
| `status` | patchable | open enum | ACP |
| `summary` | clearable, chunked | [Content]? | ACP. Encrypted-only summaries (`mw.Reasoning.Encrypted`) are kept and not shown |
| `contextSummary` | clearable | [Content]? | extension: what the model sees in place of `summary`, where the host transformed it (§16.8); `summary` is then what the user is shown. The history uses it in place of `summary` |
| `error` | clearable | string? | ACP |
| `trigger` | set-once | `manual \| auto`, open? | extension |
| `instructions` | set-once | string? | extension (`/compact <text>`) |
| `tokensBefore`, `tokensAfter` | set-once | int? | extension |
| `durationMs` | set-once | int? | extension |
| `replaces` | set-once | {through: HistoryRef}? | extension: the last item of the history it replaces, inclusive. Every item before it in the history projection is in the replaced range |
| `retained` | set-once | [HistoryRef]? | extension: items of the replaced range that stay in context verbatim (pi entries from `firstKeptEntryId`, Claude Code `preserved_messages`). `[]`: known to be none. Absent: not known |
| `summaryRole` | set-once | `user \| system \| assistant`, open? | extension: the role of the model message that carries the summary in context (pi converts it to a user message; Claude Code writes it as a user message) |
| `replacement` | set-once | [mw.Message]? | extension: the messages that replace the range, where the agent states them (Codex `replacement_history`). With it, `summary` is for display |

At completion, the history is rebuilt as:

1. **The replaced range is dropped.** It is every item up to and including `replaces.through`.
2. **In its place comes either:**
   - `replacement`, where given; or
   - the `summary` as one model message of role `summaryRole`, followed by the `retained` items in their original order.
3. **The suffix is kept.** Every item after `replaces.through` stays where it was, whether it came before or after the compaction entry.

The history is not reconstructible from a compaction, and the projection is
`partial` from it on (§16.5), when the compaction:

- completed without `replaces`;
- has neither `replacement` nor a `summary`;
- uses a `summary` without `summaryRole`;
- uses a `summary` with `retained` absent;
- names in `replaces.through` or `retained` an item that is not in the history (an unknown entity, or one that contributes nothing).

A compaction that `failed` or was `cancelled` replaces nothing. An
encrypted summary or replacement makes the projection valid only for its
`Origin` dialect.

Like ACP, the log never discards what was replaced. Collapsing it is a
display choice.

## 13. Usage and context window

`usage_update` patches `Session.usage`:

| Field | Type | ACP |
|---|---|---|
| `used` | uint? | `v1:UsageUpdate.used` |
| `size` | uint? | `v1:UsageUpdate.size` |
| `cost` | mw.Cost? | `v1:UsageUpdate.cost` (cumulative, descendants included) |
| `total` | mw.Usage? | extension (`v1u:Usage` unstable) |
| `byModel` | {model: {usage, cost?, contextWindow?, maxOutputTokens?}}? | extension |
| `rateLimits` | [{id, usedPercent?, windowMinutes?, resetsAt?, status?: ok \| warning \| reached}]? | extension (`status` open) |

These are extensions to ACP's usage:

- Cost is `mw.Cost`, a decimal string as reported. An ACP encoder writes a JSON number.
- `used` and `size` are each optional. An ACP encoder writes `usage_update` only with both.

Per-attempt usage is on the Step and per-turn usage on the Turn. Token
counts are `mw.Usage`: input includes cached input, and output includes
reasoning.

## 14. Errors and notices

An **error** update reports a failure that does not by itself end the turn:
a retried model error, a tool's internal error, a hook failure. An error
that ends a turn is the turn's `error`, with the same shape:

| Field | Type |
|---|---|
| `message` | string |
| `code` | string? (the agent's own) |
| `model` | mw.Error? |
| `retry` | {attempt?, maxAttempts?, delayMs?}? |
| `ref` | EntityRef? |
| `data` | JSON? |

ACP: `v1:Error` is a JSON-RPC error, and `v1:ErrorStopReason.error` ends a
child's work. There is no error update. An ACP encoder writes a non-final
error as a `notice` with `severity: error`.

A **notice** is `v1:Notice` (`severity`, `title`, `description?`): user
information that is not history.

### 14.1 Hook runs

A **hook run** is a user-configured program the agent ran at a lifecycle
point.

| Field | Class | Type |
|---|---|---|
| `hookId` | identity | string |
| `event` | set-once | string: the agent's event name |
| `name` | set-once | string? |
| `status` | patchable | `running \| completed \| failed \| cancelled`, open |
| `output` | patchable | string? (display) |
| `exitCode` | set-once | int? |
| `toolCallId` | set-once | string? |

Its effects show where they take effect:

- added context is a synthetic `user_message`;
- a block is a Request with `answeredBy: hook`.

Extension: ACP has no hooks (Claude Code `hook_*`, Codex `hook/*`).

## 15. Raw native events

A native event a codec does not map is a `raw` update `{codec, type,
data}`, with `affectsHistory` where the codec knows. A codec maps what it
can and keeps leftovers of mapped events in `extra`. An ACP encoder drops
`raw` and reports it.

## 16. Model history

The **history projection** computes, for a session at a `seq`, the
conversation the agent's next model request would carry, as far as the log
reports it:

- `system: [mw.Part]`;
- `tools`;
- `messages: [mw.Message]`;
- `complete: bool`;
- `reasons: [Reason]`: why it is not complete (§16.6);
- `unreported?: [UnreportedContext]`: what the agent added to its model input that the log does not report (§16.7);
- `origin?`: set when only one dialect can use it (§12).

This is how a consumer that drives a model itself continues a conversation
another agent began. A consumer that only displays has no need of it.

`complete` means complete for the conversation the agent reports. It never
means the projection is the request the agent sent: an agent may send its
own instructions, tool definitions and context the log does not hold. A
consumer that reconstructs the request itself must check both: `complete`
is true, and `unreported` is present and empty. `unreported` absent means
nothing is known about it, which does not make the request reconstructible.
A consumer that continues the conversation under its own instructions needs
only `complete`.

### 16.1 Effects by entity

| Entity | Effect |
|---|---|
| Session `systemPrompt`, `tools` | `system`, `tools`, as of the projection's `seq` |
| Content entries of messages, summaries, session messages and the system prompt | A `part` entry contributes its `part`. A `resource_link` contributes nothing with `delivery: none`, and its `expansion` with `delivery: expanded`. It makes the projection incomplete with `delivery: expanded` and no `expansion`, or with `delivery` absent. ToolCall `content` is presentation and contributes nothing |
| `user_message` | One user `mw.Message` with its `contextContent` if set, else its `content`, at its position (§16.2), if `deliveryState` is `delivered` or `delivery` is `prompt`. None if `pending` or `withdrawn`. A `steer` or `queued` message without `deliveryState`: excluded, projection incomplete |
| Step (not superseded) | One assistant `mw.Message`, its Parts in `output` order: message and thought entries as OutputRefs name them (from a message's `contextContent` if set, else its `content`); each tool call as its `modelPart` with `input` restored: into `ToolCall.Arguments`, into `ToolCall.Input` for a freeform tool, into `ServerToolCall.Input` for a server tool, followed by its `modelResultPart` for a server tool. `output: []` is a step that produced nothing. A step without `output` but with `seqOrderIsModelOrder: true` takes as output its messages, thoughts and tool calls (by `stepId`) in `createdSeq` order |
| Tool call `result` | Its `contextResult` if set, else its `result`, contributes at its position (§16.2), if `resultDelivery` is `delivered` and `contextOmitted` is not `true`. An omitted result is excluded without conflict, also where a step lists it. Consecutive results form one tool `mw.Message`, in position order. None with `not_delivered`. With `resultDelivery` absent: excluded, projection incomplete |
| SessionMessage (incoming) | A user `mw.Message` with its content, at its position (§16.2) |
| Compaction (completed) | Rebuilds the history as §12 says |
| `retracted` | Excluded |
| `agent_message` / thought with `status: cancelled` | Included as it stands with `cancelledKept: true`; excluded with `false`; with it absent, excluded and the projection incomplete |
| Turn, plan, terminal, request, hook run, usage, state, notice, error, `loss`, checkpoint | No effect. A request's effect reaches the model through tool results and messages |
| InjectedContext | No message, whatever its content: it is not part of the reported conversation. Adds `injected_context` to `unreported` (§16.7) |
| `raw` and unknown update types | §16.4 |
| A `loss` update in the log, an entry the reader could not read | The projection is incomplete from there: reason `data_lost` (with the loss's first ref, if any), or `redacted` for a loss of kind `redacted` (§20.8) |
| An entity that contributes and is `incomplete` | Contributes what it has; reason `incomplete_entity` |

**Annotations.** What modelwire's Message and Part cannot say, the
projection puts under their `extra.agentwire`:

- on an assistant message, `model`: the model of the message that wrote it, else of its step. Signed reasoning and server-tool payloads in it are valid only on that model;
- on an assistant message, `stopped: true` where it holds a message cut short by a cancel and kept in context (§6.3), so the next request can say the reply was stopped;
- on a Part of media the host holds (§6.1), its `sha256` and `size`.

They are agentwire's notes on the history, not model input: a host reads
them and strips them before it sends the history to a model.

**Eligibility does not depend on position.** An item contributes only if
both of these hold:

- its position is known (§16.2);
- it is eligible by the table above.

A listing in a step's `inputs` gives a position, not eligibility:

- A listed message that is `pending` or `withdrawn`, or a listed result with `resultDelivery: not_delivered`, is excluded and reported as the loss `conflict` (with the step's ref).
- A listed item whose eligibility is unknown (no `deliveryState` on a steer or queued message, no `resultDelivery` on a result) is excluded with reason `unknown_delivery`.

**References are resolved whole.** A HistoryRef names `(sessionId, kind, id)`
and, with `part`, one content entry.

- A reference to another session (a `sessionId` other than the log's) cannot be resolved in this log. Neither can one to an entity the log does not have, or to an entry index the entity does not have. Each gives reason `missing_reference` and contributes nothing.
- Duplicates are decided on the whole reference: two parts of one message are two items.
- An input reference with `part` contributes only that entry.

The state also gives the session's `systemPrompt` (its content entries, as
for messages) and `tools`, which the projection returns as `system` and
`tools`.

The state as a whole may not be authoritative (§3.4, §3.6, §20.5). Then the
projection has reason `not_authoritative`, whatever else it holds.

### 16.2 Positions

The history is a sequence of model requests. Each item enters before some
step. Its position is known in exactly these ways:

1. **Explicit.** A step's `inputs` lists it. The items a step lists enter immediately before that step, in the listed order. The step may belong to a later turn than the item: a result that ends one turn is input to the next turn's first step.
2. **Prompt.** A turn's prompt enters immediately before the turn's first step, unless a step lists it. It comes before that step's explicit `inputs`.
3. **Codec default.** A rule codecs.md declares for a codec and marks *verified*, with its evidence. An example is "tool results enter, in call order, before the next step of the agent". A default not marked verified does not count.

Anything else has an unknown position. It is excluded, and the projection
is incomplete.

An item enters the history once. A second listing of the same item, in the
same step's `inputs` or in a later step's, is ignored and reported
`conflict`. The item keeps its first position. Sending order, `seq` order and the call's output order are
not positions.

**The tail** is what the next request will carry: the items that enter
after the last step that made its request. It is formed, in this order, from:

1. the `inputs` of each `pending` step, in log order of the steps, each in its listed order;
2. the prompt of each turn that has no step yet, in the order the turns were created.

A prompt that a pending step lists is counted once, where the step lists
it. When the tail holds pending-step inputs and prompts of a stepless turn
that no pending step belongs to (by `turnId`), their relative order is
unknown: reason `unknown_order`. A delivered item that is in no step's
`inputs` and no tail has an unknown position.

When a pending step makes its request, it becomes `running` (with its
`turnId`, if it had none) and its inputs stop being tail. Its `inputs` may
be extended or replaced then, under §3.2, if the agent added inputs before
sending.

### 16.3 Order within a step

Within the items that enter before one step, explicit `inputs` order holds.
Under a codec default, the default fixes the order. Where steering and tool
results enter before the same step in an order no rule gives, the
projection is incomplete. Results are never regrouped to come before or
after a steered message.

### 16.4 Unknown effects

- An update type the reader does not know, without `affectsHistory: false`, makes the projection incomplete from that point.
- An unknown field anywhere in a known update does likewise. That includes fields nested in known objects, and fields of chunk and session updates, which the fold keeps in the log but not in state. Fields under `extra` never affect history.
- A `raw` update affects history unless it says `affectsHistory: false`.
- An unknown required feature stops the projection (§3.6).

Nothing that may affect history is dropped silently.

### 16.5 Fidelity

The log header's `history` states what the whole log supports:

- `exact`: every step has `output`; every delivered item has a known position (§16.2); every reference's delivery is known; and every compaction is reconstructible.
- `partial`: the projection works but has the gaps its `reasons` name.
- `display_only`: the log was built from a source that cannot support replay (most imported transcripts that lack steps).

A projection is `complete` only if the header says `exact` and no
`reasons` arose.

### 16.6 Reasons

A reason is `{code, ref?: EntityRef}`. The codes form an open
enumeration:

| Code | Meaning |
|---|---|
| `log_not_exact` | The log header's `history` is not `exact` |
| `unknown_position` | An item's position is unknown (§16.2): a result, a delivered message, a session message |
| `unknown_delivery` | A `steer` or `queued` message without `deliveryState`, or a result without `resultDelivery` |
| `unknown_order` | Items entering before one step, or the tail, in an order no rule gives (§16.3) |
| `reference_delivery` | A `resource_link` with `delivery` absent, or `expanded` without `expansion` |
| `missing_output` | A step without `output` whose codec does not state that `seq` order is the model's |
| `output_ref_out_of_range` | An OutputRef names an entry the message does not have |
| `compaction_unreconstructible` | §12 |
| `cancelled_content` | A cancelled message whose codec does not say whether the agent keeps it |
| `incomplete_entity` | An entity that contributes is `incomplete` (§20.2) for a cause other than redaction |
| `external_content` | An entity contributes media whose bytes the host holds outside the log, by digest (§6.1): the history has the Part without them |
| `redacted` | A redacted copy left out a value that would have reached the history: an incomplete entity's redacted field, or an entry (§20.8) |
| `unknown_update` | An unknown update type or field that may affect history (§16.4) |
| `required_feature` | An unknown required feature (§3.6) |
| `not_authoritative` | State from a point on is not authoritative (§3.4, §20.5) |
| `data_lost` | A `loss` in the log, or an entry the reader could not read |
| `missing_reference` | A reference to another session, to an entity the log does not have, or to an entry index the entity does not have |

Each cause gives one reason, and a reason that names an entity carries its
`ref`. The order is:

1. reasons from the fold, in log order: `required_feature`, `unknown_update`, `data_lost`, `redacted` (for a `redacted` loss), `not_authoritative`;
2. `log_not_exact`;
3. then, in the order the projection meets them: the items before each step and its output, step by step; the tail; then items with no position (results, then messages, each by `createdSeq`); then compactions by `createdSeq`.

Repeated identical reasons (same code and ref) are given once.

### 16.7 Unreported context

Agents add to their model input more than the conversation they report:
their own system prompt, and context they attach to user turns or tool
results (environment, date, reminders). A log that does not hold it cannot
give the literal request, and a consumer that needs the literal request has
to know.

`UnreportedContext` is an open enumeration:

| Value | Meaning |
|---|---|
| `system_prompt` | The agent sends a system prompt the log does not give as Session `systemPrompt` |
| `tool_definitions` | The agent sends tool definitions the log does not give whole: Session `tools` lacks them, or holds names without descriptions and input schemas |
| `injected_context` | The agent adds context to user turns or tool results that the log does not report as messages or results |

**From the codec.** The header's `unreported` is the codec's statement for
the agent and version it decodes, from evidence its codec section gives
(codecs.md). `[]` states that the agent adds nothing unreported; absent
makes no statement.

**From the log.** An **injected context** is one piece of context the
agent added, which a source reports apart from the conversation (a
transcript line, for example):

| Field | Class | Type | Meaning |
|---|---|---|---|
| `contextId` | identity | string | |
| `nativeType` | set-once | string | The agent's own name for this kind of context |
| `content` | set-once | [Content]? | What the agent added, where the source holds it. Absent: not available |

Its `turnId` is its entry's. It has no position in the history and never
contributes to `messages`, even with `content`: it records that the context
exists and, where available, what it said.

Only context a codec specifically recognizes as the agent's own additions
becomes an injected context, by category, with evidence in its codec
section. Two limits hold:

- Content the conversation reports is never an injected context, however the source files it: a file the user mentioned, a message the user queued or steered, a hook's added context, a tool's output. It maps to the messages, results and references it is, so it counts toward `complete`.
- A source line of a category the codec does not recognize stays `raw` and affects history (§16.4): the projection is incomplete. Being unknown never moves it under `unreported`.

**In the projection.** `unreported` is the header's list together with
`injected_context` if the log holds, by the projection's `seq`, an injected
context that is not retracted. Each value appears once, in code-point
order. It is absent when the header has none and no injected context
contributes. `unreported` does not affect `complete` or `reasons`.

Extension: ACP has no counterpart; an ACP encoder drops injected contexts
and the header's statement, and reports it.

### 16.8 Transformed content

A host may transform content between the conversation and the model, in
either direction: masking values in what the user typed or a tool returned
before the model sees it, and restoring them in what the model emits before
the user sees it or a tool runs. The field the history reads always holds
what the model saw or emitted. The record keeps the other side beside it:

| Content | The model's side (read by the history) | The conversation's side |
|---|---|---|
| A user message | `contextContent` | `content`: what the user typed |
| An agent message or thought | `contextContent`: what the model emitted, and sees in its context | `content`: what the user was shown |
| A tool call's arguments | `input`: what the model emitted | `dispatchedInput`: what ran (§7) |
| A tool result | `contextResult` | `result`: what the tool returned |
| A compaction's summary | `contextSummary` | `summary`: what the user is shown |

The history then reproduces exactly what the model saw, and a reader that
wants the conversation as the user knew it reads the other side. How the
host transformed the content (a substitution table, the values it masked)
is the host's own record, not the log's. A log that must not hold the real
values either is a redacted copy (§20.8).

## 17. Loss records

A `loss` update records, in the log, data the writer knows is missing or
altered:

| Field | Type | Meaning |
|---|---|---|
| `kind` | open enum | `dropped`, `omitted`, `truncated`, `unreconciled`, `resource_exhausted`, `unreadable`, `conflict`, `invalid`, `late_chunk`, `seq_conflict`, `checkpoint_refused`, `summarized`, `redacted` (an entry a redacted copy left out, §20.8) |
| `refs` | [EntityRef]? | The entities it touches |
| `detail` | string? | |
| `count` | uint? | How many, when several are summarized |

`loss` records never change an entity's status. In particular, decoder
resource exhaustion is a loss of tracking, not a failed tool call or
cancelled message. Codecs return the same records beside their output
(codecs.md §1.2).

## 18. Actions

An **action** is what a client asks an agent to do. Actions are not log
updates. A codec encodes them into the agent's protocol, and their effects
come back as updates, correlated by `actionId`. Every action has `actionId`
(client-made, 1–255 bytes, unique per session) and `sessionId`.

| Action | Fields | Effect in the log |
|---|---|---|
| `prompt` | `content: [Content]`; `delivery: prompt \| steer \| queued`; `expectedTurnId?` (for `steer`) | A `user_message` with `actionId` |
| `withdraw` | `messageId` | `deliveryState: withdrawn`, if the agent confirms |
| `cancel` | `scope: turn \| queued \| tool_call`; `turnId?`; `toolCallId?` | Turn `cancellation` (§5.3) |
| `answer` | `requestId`; `revision`; `inputDigest?`; `answer` | Request `submitted` / `answered` (§9.3) |
| `configure` | `configId`; `value` | `config_option_update` |
| `compact` | `instructions?` | A `compaction_update` |
| `continue` | `turnId` | A new turn without a prompt whose `causedBy` is that turn. Only for a turn that ended stopped: `stopReason` `cancelled`, `interrupted`, `error`, `max_tokens`, `max_turn_requests` or `max_budget` |
| `fork` | `at: EntityRef` | A new session whose `forkedFrom` is `{sessionId, kind: fork, at}`: its history up to and including `at` is this session's |

An encoder rejects an action it cannot carry out faithfully. Examples:

- an answer to a stale revision;
- an `allow_*` answer to an incomplete request;
- a `prompt` whose content was omitted at the bounds;
- a `steer` to an agent that cannot steer, where the client did not allow falling back to `queued`;
- a `continue` of a turn still running, or of one that ended `end_turn` or `refusal`;
- a `continue` or `fork` to an agent that has no such request.

Rejected actions are not converted to near alternatives.

## 19. Leftovers and unknown fields

Every entity may carry:

- `native?: {codec, id?, correlation?, type?}`;
- `extra?: {codec: {field: JSON}}`: native fields the neutral form does not model, by codec. ACP's `_meta` on an ACP object is `extra.acp._meta`. A codec writes back only its own `extra`, and reports what it drops.

Unknown neutral fields are separate from `extra`. These are fields of a
newer minor version that a reader does not know. They are kept at their
original location in the object and written back unchanged. They are never
moved into `extra`.

## 20. Bounds

Every field that can grow has a bound. Inputs are validated where they
enter: a decoder checks native input before building neutral values, and an
encoder checks neutral values before writing. Defaults may be lowered by
the caller, or raised up to the hard limit. The **effective limit** is the
configured value, or the default where none is configured. Every rule below
acts at the effective limit, never only at the hard limit.

### 20.1 Display fields are truncated

Display fields:

- titles and descriptions of non-request entities;
- `detail.output`, `stdout`, `stderr`;
- terminal `output`;
- `oldText`, `newText`, `patch`;
- Turn `diff`;
- hook `output`;
- notice and error text;
- `rawOutput`;
- `raw` data;
- `extra` values.

Over the effective limit, text is cut at a UTF-8 boundary. Command and terminal
output keep the tail; all else keeps the head. JSON values become a JSON
string of their head. Each cut is recorded on the entity:
`truncated: [{field, originalBytes?, originalCount?}]`.

### 20.2 Semantic fields are never altered

Semantic fields are everything the history projection or an action depends
on:

- message, summary and session-message `content`, `meta` and references (`link`, `expansion`) included, a message's `contextContent` and a compaction's `contextSummary`;
- the fields that decide a message's place and eligibility: `delivery`, `deliveryState`, `stepId`, `status`;
- tool `input`, `dispatchedInput`, `modelPart`, `modelResultPart`, `result`, `contextResult`, `contextOmitted`, `resultDelivery`, `stepId`, `status`;
- a step's `turnId`, `status`, `inputs`, `output`, `seqOrderIsModelOrder`; a turn's `promptMessageId`;
- a session message's content and participants;
- `systemPrompt`, `tools`;
- a compaction's `status`, `summary`, `summaryRole`, `replaces`, `retained`, `replacement`;
- plan entries;
- a request's `subject`, `options`, `schema`, `questions`, `title`, `description`, `rules` and `presentedInput`;
- answers.

They are never cut. A semantic field that is rejected as invalid (§3.2)
makes its entity `incomplete`, and so does a semantic value over its
effective limit, which is omitted:

- The field is absent.
- Beside it, `omitted: [{field, reason?, bytes?, bytesAtLeast?, sha256?}]` records the omission. `reason` is `bounds` (here; also when absent) or `redacted` (§20.8).
  - With the whole value read: `bytes` (exact) and `sha256`.
  - With only part of it read before stopping: `bytesAtLeast` (what was read) and no hash.
- The entity is `incomplete: true`, and the projection is incomplete.

A later authoritative value of the field within the limit (a complete
snapshot, §3.3) sets the field and removes its `omitted` record. The
entity's `incomplete` is then recomputed from its remaining records. When
none remain, `omitted` is absent from the state and `incomplete` is `false`.

Consequences:

- A request with an omitted semantic field can never be answered `allow_*` through agentwire (§9.3).
- Encoding an executable action whose arguments were omitted fails (§18).

### 20.3 Ids and enums

Ids are formed as §2.3 says, never cut. An enum string over 255 bytes makes
that field invalid (§3.2).

### 20.4 Defaults and limits

| Bound | Default | Hard limit |
|---|---|---|
| Id, enum string, `name`, `optionId`, `category`, `currentValue` | 255 B | 255 B |
| `native.id` | 1279 B | 1279 B |
| Display title / description / label / hint | 4 KiB | 64 KiB |
| A text Part | 1 MiB | 16 MiB |
| `ContentMeta` and `ResourceLink` string fields (`uri`, `name`, `title`, `description`) | 8 KiB | 64 KiB |
| Accumulated content of one entity | 8 MiB | 64 MiB |
| Parts per message, summary or result | 1024 | 16 384 |
| Inline media per Part (decoded bytes) | 8 MiB | 64 MiB |
| One encoded update | 16 MiB | 128 MiB |
| `input`, `result`, `modelPart` | 4 MiB | 64 MiB |
| `rawOutput`, `data`, `raw` data, an `extra` value | 1 MiB | 16 MiB |
| Command / terminal output, `oldText`, `newText`, `patch`, `diff`, hook output | 1 MiB | 64 MiB |
| Entries in any list (changes, matches, locations, actions, plan entries, options, commands, tools, rules, questions, properties, rate limits) | 1024 | 16 384 |
| `content` items per tool call | 256 | 4096 |
| JSON nesting depth | 64 | 128 |
| Keys per JSON object | 1024 | 16 384 |
| Subagent nesting depth | 16 | 64 |
| One native event read by a decoder | 32 MiB | 256 MiB |

The encoded update bound must exceed the inline media bound by base64
growth (4/3) plus 1 MiB. Configuration that breaks this relation is
rejected.

### 20.5 Decoder state

| State | Default | Hard limit |
|---|---|---|
| Sessions one decoder tracks | 1024 | 65 536 |
| Live entities per session | 4096 | 65 536 |
| Pending requests per session | 256 | 4096 |
| Buffered updates of an unannounced child (§11.3) | 1024 updates / 8 MiB | 16 384 / 64 MiB |
| Reconciliation map entries per namespace | 1 000 000 | 16 000 000 |
| Loss records per session (beyond: the last record is one of kind `summarized`, whose `count` says how many records it stands for) | 10 000 | 100 000 |
| Buffered partial native input | one native event's bound | |

Beside the counts, a decoder has an **aggregate memory budget** for
everything it retains: entities, buffers, maps and loss records. The budget
is 256 MiB by default, with a hard limit of 4 GiB.

A decoder at any state bound or at its budget **evicts** the oldest live
entity:

- It writes a `loss` (`resource_exhausted`) naming the entity, and never changes the entity's status (§17).
- It keeps a tombstone of the evicted id, 100 000 by default (hard limit 1 000 000).
- Later chunks or patches for a tombstoned id are dropped, each reported `resource_exhausted`. They never create the entity anew, which would look complete while missing its beginning.
- When tombstones themselves overflow, the decoder stops decoding that session. It writes a final `loss`, and later state of that log is not authoritative.

### 20.6 Checkpoints

A **checkpoint** is the folded state as of a `seq`, `asOfSeq`, written so
that a reader can start there instead of at the beginning.

**Parts.** A checkpoint is written as one or more `checkpoint` updates:
`{checkpointId, asOfSeq, part, parts, stateDigest, ...}`.

- All parts share `checkpointId`, `asOfSeq`, `parts` and `stateDigest`.
- `part` runs from 1 to `parts`.
- Each part is within the encoded-update limit and holds whole entities.
- Each part's own entry comes after `asOfSeq`. A part at or before `asOfSeq` (a checkpoint claiming a future position) makes the checkpoint unusable.
- Parts are written at `seq`s after `asOfSeq`, the first part directly after it: no entry lies between `asOfSeq` and the first part. A reader folding from the start then holds the state as of `asOfSeq` when the first part arrives, and needs no snapshot of an earlier point. A first part that does not follow `asOfSeq` directly makes the checkpoint unusable.

**Entries between parts.** Entries between `asOfSeq` and the last part are
ordinary updates. Every entry with `seq` > `asOfSeq` applies after the
checkpoint's state, in `seq` order, whether it comes before, between or
after the parts. The parts themselves change nothing for a reader folding
from the start: such a reader only checks them (below).

**Content.** Part 1 holds every field below except `entities`. Every part may
hold entities, each entity in exactly one part. The **checkpoint state** is part
1's fields with the entities of all parts merged:

| Field | Holds |
|---|---|
| `session` | The Session's state |
| `entities` | Every entity by kind and id, in its state schema (with `createdSeq`, and with `omitted`, `truncated` and `incomplete` as they are) |
| `requires` | The log's required features, and those of updates up to `asOfSeq` |
| `authoritative` | `false` when state was already not authoritative at `asOfSeq` (§3.4, §3.6, §20.5) |
| `reasons` | The projection reasons (§16.6) arisen up to `asOfSeq` that do not depend on later entries: unknown updates (§16.4), unknown required features |
| `losses` | The loss records up to `asOfSeq` (bounded as §20.5; beyond, a summarizing record) |
| `tombstones` | The evicted ids (§20.5) |
| `pendingChildren` | Unannounced child activity buffered at `asOfSeq` (§11.3), or a `loss` for it |

`stateDigest` is the SHA-256 of the canonical JSON (RFC 8785) of the
checkpoint state.

**Restoring.** A reader that starts at a checkpoint:

1. collects every part with that `checkpointId`;
2. checks their count against `parts` and their union against `stateDigest`, and checks the state itself. The state is not usable unless:
   - its session's `sessionId` is the log's;
   - each entity is valid against its kind's state schema;
   - each entity's key in `entities` is its own id;
   - each `createdSeq` is at most `asOfSeq`;
3. checks that every part agrees on `asOfSeq`, `parts` and `stateDigest`, and that no part number repeats; otherwise the checkpoint is not used;
4. takes the checkpoint state as its state as of `asOfSeq`. Its losses are the reader's losses up to there; its reasons and their refs, its tombstones, `pendingChildren` and `authoritative` are the reader's own too;
5. applies every entry with `seq` > `asOfSeq` in order, honouring each entry's `requires`, checkpoint entries included.

The whole result, meaning state, projection, losses and authority, equals
the fold from the start. In particular:

- A non-authoritative state stays non-authoritative.
- An unknown required feature in `requires` stops the reader exactly as in the log (§3.6).
- Tombstoned ids stay dead.

**Which beginning.** A log whose header has no `truncatedBefore` holds every
entry from the beginning. A reader folds it from the start, and every
checkpoint in it is only checked. A log with `truncatedBefore` must be read
from a checkpoint whose `asOfSeq` is at least `truncatedBefore` − 1. The
reader takes the first such checkpoint that is usable, in log order, and
falls back to the next when one is not usable. A checkpoint is not usable
when a part is missing or disagrees, when the union does not match
`stateDigest`, or when it is over the reader's budget. Each unusable
checkpoint is reported `unreadable`. With no usable checkpoint, the reader
has no authoritative state.

**Checking.** A reader folding from the start that meets all parts of a
checkpoint compares its own state as of `asOfSeq` (as of that `seq`, not as
of the parts) with the whole checkpoint state: session, entities,
`requires`, `authoritative`, `reasons`, `losses`, `tombstones` and
`pendingChildren`. A mismatch is `seq_conflict`.

**Writing.**

- A writer emits a checkpoint only within its memory budget.
- It never re-reads values it omitted.
- An entity whose state alone exceeds the encoded-update limit cannot be held whole by a part. The writer then writes no checkpoint for that `asOfSeq`, and writes a `loss` (`checkpoint_refused`) naming the entity. Readers then fold from an earlier checkpoint or the start.

Package `fold` writes checkpoints so (`Folder.Checkpoint`): the parts'
updates, each leaving room in the encoded-update limit for the entry that
carries it, or a refusal naming the entity no part can hold.

### 20.7 Reducer bounds

A reducer folds incrementally: it takes the header, then one entry at a
time, and keeps no copy of the log. The header and each entry are checked
before they are decoded or stored. An entry that fails is rejected whole
and makes the projection incomplete (`data_lost`); a header that fails
stops the fold. The checks, and what a failure is reported as:

- its encoded size, against the encoded-update bound: `resource_exhausted`;
- its JSON nesting depth and the keys per object, against their bounds: `resource_exhausted`;
- that it is I-JSON, exactly one value, with nothing after it (§3.1): `unreadable`.

An update rejected whole for another reason, such as an invalid id, makes
the projection incomplete too (`data_lost`).

**One budget.** Everything a reducer retains counts against one memory
budget:

- entities and the session;
- reasons and loss records;
- the duplicate window and tombstones;
- checkpoint assemblies and snapshots;
- entries held while restoring.

The budget measures **serialized bytes**: the size of each retained value
in canonical JSON (RFC 8785, §3.1), so that every implementation counts
the same. Each window digest counts a fixed 64 bytes. Everything else counts
its canonical size:

- entities, the session, reasons, loss records, tombstones, required features, `pendingChildren`;
- each entry held while restoring, as its canonical form, so that formatting does not count;
- each checkpoint assembly: its parts' `state` values, its snapshot, and its metadata as the object `{"checkpointId", "asOfSeq", "parts", "stateDigest"}` with the assembly's values. It does not measure allocations, which
depend on the implementation. Data that is settled is released: a checkpoint that was
restored, checked or found unusable, and each entry replayed after a
restoration, as it is replayed. The budget is kept after every entry,
replayed ones included. At the budget, the reducer evicts the oldest live
entity (§20.5). With nothing left to evict, it stops: `resource_exhausted`, and
state is no longer authoritative.

**Every bound applies to every path.** Values over a bound are handled as
§20.1 and §20.2 say, whether they arrive in an ordinary update, a session
update, a whole replacement or a restored checkpoint:

- Display fields are cut, terminal output keeping its tail.
- Semantic values over their bound are omitted, and the entity becomes `incomplete`.
- Live entities, tombstones and loss records follow §20.5. Eviction leaves tombstones, and past the loss-record bound one summarizing record counts the rest.
- Evicting an entity that can contribute to the history (a message, tool call, step, turn, compaction or session message) is lost history data: reason `data_lost` with its ref. The reason is kept like any other, checkpoints included.
- Semantic values are checked through their whole shape. Every list anywhere inside them, under any property name, is held to the list bound. The Parts their schema places (content entries' `part` and `expansion`, a result's content, a model part, replacement messages' parts, a system prompt's content) are held to the text, reasoning-text and inline-media bounds. Arbitrary JSON inside them (tool arguments, inputs, schemas) is not read as Parts, whatever its property names. A value whose canonical size is within `SemanticJSON` is still omitted when something inside it is over its own bound.

Reasons (§16.6) are bounded like loss records, in the fold and in a
projection alike, and reasons restored from a checkpoint go through the
same bound. Past the bound, a reason is
kept without its `ref`, once per code.

The bounds and what a reducer does with each:

| Bound | Reducer |
|---|---|
| `EncodedUpdate` | the size of the header and each entry; a checkpoint part over it is rejected, and the checkpoint is not usable |
| `JSONDepth`, `ObjectKeys` | the header and each entry, before decoding |
| `TextPart` | each text Part's text and each reasoning Part's text |
| `InlineMedia` | each Part's inline media, decoded |
| `AccumulatedContent` | each content list (`content`, `contextContent`, `summary`, `contextSummary`), as its canonical size |
| `SemanticJSON` | other semantic values (`input`, `dispatchedInput`, `result`, `modelPart`, `modelResultPart`, `replacement`, `systemPrompt`, `tools`, a request's fields, answers), as their canonical size |
| `ListEntries` | every list: semantic lists are omitted over it; display lists (config options, commands, locations, matches, changes) are cut to their first entries |
| `ToolContentItems` | a tool call's display `content`, cut to its first items |
| `DisplayJSON` | `rawOutput`, `raw` data and `extra` values |
| `Output` | terminal output, a command's `output`, `stdout`, `stderr` |
| `LiveEntities`, `Tombstones`, `LossRecords`, `DuplicateWindow`, `MemoryBudget` | §20.5 and above |
| `NativeEvent`, `SubagentDepth` | not the reducer's: native events and subagent nesting are decoders' (§20.5) |

The duplicate window (§3.4) holds the digests of the last 4096 applied
entries by default (65 536 at most).

### 20.8 Redaction

A **redacted copy** of a log leaves values out for disclosure, to a party
that must not see them. It is a different log from the original, and it
says what it left out:

- **A field left out** is absent, with an omission record `{field, reason: redacted}` (§20.2) and no `bytes`, `bytesAtLeast` or `sha256`: a size or a digest would let a reader confirm a guess. A semantic field left out makes its entity `incomplete`; a display field left out does not.
- **An entry left out whole** is a `loss` update of kind `redacted` in its place, with the same `seq`, naming the entities the entry touched (§17).
- **The history** is incomplete wherever something left out would have reached it. The reason is `redacted`, with the entity's ref (§16.6), in place of `incomplete_entity`, `data_lost`, or a `missing_reference` for a result left out or to an entity whose entries were left out. A redacted display field leaves the history complete.

Package `redact` makes redacted copies: of folded state (`State`), and of a
log entry by entry (`Redactor`), which agree. A field left out takes with
it any record of its size or digest (an omission at the bounds, a cut). A
chunk whose value is chosen becomes its entity's update holding the
record; a session-level update whose field is chosen, a
`session_info_update` holding it; an update about no single entity that
holds a chosen value, a `redacted` loss. Checkpoints are dropped, and a log
that begins at one is redacted from its folded state instead.

A redacted copy is not the original. Digests, checkpoints' state digests
(§20.6) and duplicate detection (§3.4) see other entries, so the redactor
drops the original's checkpoints or writes its own. What was redacted, and
how the original can be recovered, is the redactor's own record, never the
copy's.

## 21. Versioning and compatibility

### 21.1 Versions

The neutral form has a major version, `1`, in the log header. A reader
refuses an unknown major version.

Within a major version, changes are additive only:

- new optional fields;
- new values of open enums;
- new update types;
- new required features (§3.6).

A field's meaning never changes, and no field is removed or made required.
A change that cannot be additive is a new major version, with a pure
conversion from the old one.

Each codec states the native versions it was written against (codecs.md).

An extension that ACP later covers moves to ACP's name in the next major
version, and until then the ACP codec maps both ways.

### 21.2 modelwire's serialized form

The embedded modelwire types are part of agentwire's wire format. Each
agentwire version pins the modelwire version whose JSON serialization of
those types it uses. Draft 2 pins modelwire v0.3.0, the first release with the single-message and single-event APIs the codecs use (codecs.md §6). Its serialized types are the same as at `4975836`.
The pin is enforced by the conformance vectors (§22): a modelwire upgrade
that changes how any embedded type serializes fails them, and becomes
agentwire's own change, additive or major under §21.1. It is never silent.
modelwire request R4 (codecs.md §6) asks for a published schema of these
types.

### 21.3 ACP round trip

The ACP round-trip guarantee holds only for the profile codecs.md §2.3
states.

## 22. Contract, types and transport

**The contract is JSON Schema** (draft 2020-12), generated from this
document's definitions. The modelwire types it embeds come from the pinned
schema (§21.2). Prose here is normative for semantics. The schema is
normative for shape.

**Types for Go and TypeScript** come from a constrained generator, tested
against the schema:

- distinct state and patch types per entity;
- presence where declared: a tri-state type for clearable fields, and presence-aware types for patch fields;
- runtime validation in TypeScript;
- unknown neutral fields preserved (§19).

Go uses modelwire's existing `neutral` types directly and does not
duplicate them.

**Reducer semantics** (§3) are specified here in prose and checked by
shared synthetic **conformance vectors**: logs with their expected state,
history projection and loss records. The Go and TypeScript reducers must
pass the same vectors. The vectors are synthetic, never real transcripts.

**Transport.** JSON is the canonical form: this document, the schemas,
storage, digests and ids (RFC 8785, §2.3, §3.4) and the vectors are JSON,
UTF-8, one entry per line for logs. Protobuf is the official wire encoding
beside it (§23): a lossless encoding of the same values, which a reader
converts back to JSON before the reducer reads it. The vectors hold through
that conversion.

## 23. Protobuf wire encoding

The protobuf encoding carries the neutral form's JSON values, any value,
member for member: a value encoded and decoded again is the same value,
with every number's text kept. It adds no meaning and loses none, so
everything this document says of the JSON form holds of what a message
decodes to. `schema/agentwire.proto` describes it; it is generated from
`schema/agentwire.fields` by `tools/protogen`, and package `wireproto`
converts between the two forms.

### 23.1 Messages

- **`Object`** is a JSON object. Every member name the schemas declare
  under `properties` (`agentwire.schema.json` and the pinned modelwire
  schema, §21.2) has a field number of its own, the same wherever in a value
  the name appears: a member so named is that field, holding a `Value`. Any
  other member, such as an unknown field (§19) or a key of `extra`, is a
  `Member` in `other_members` (field 1), with its name.
- **`Value`** sets exactly one of: `string`; `integer` (`sint64`), for a
  number whose JSON text is the decimal form of an `int64`, with no
  fraction, exponent, leading zero or `-0`; `number`, any other number as
  its exact JSON text; `boolean`; `null`; `object`; `array`.
- **`Array`** holds its values in order.

A log is a stream of `Object` messages, the header and then the entries,
each preceded by its length as a varint.

### 23.2 Writing

Encoding is deterministic, as protobuf's deterministic marshalling of the
.proto writes it: fields in field-number order, so `other_members` first,
by name in UTF-8 byte order, then the numbered members; an empty member
name left out, as proto3 leaves out an empty string. Equal values encode to
equal bytes.

### 23.3 Reading

A reader accepts what protobuf accepts of the .proto: fields in any order,
a numbered name written in `other_members`, an empty name written or left
out, an integer written as `number` text, varints longer than they need to
be. It refuses as unreadable what JSON cannot hold or the .proto does not
describe:

- two members of one name: a field repeated, or a name given both by
  number and in `other_members` (protobuf would merge them; I-JSON
  forbids them);
- a `Value` with no kind or more than one; a `boolean` other than 0 or 1;
  a `null` other than 0;
- a field number its numbering does not name, a field the .proto does not
  give its message, a member without a value;
- a string or name that is not UTF-8; `number` text that is not a JSON
  number;
- a wire type the .proto does not use, a length past the end of its
  message.

The bounds are the JSON form's (§20). Nesting and members per object are
counted as in JSON. The encoded-update bound applies to an entry's JSON
form, which the reducer reads. A reader bounds one message at twice that
bound plus 16 bytes per level of the nesting bound: an object's message is
at most twice its JSON and 16 bytes per level, the tags and lengths a level
adds beyond two of JSON's brackets. A longer message is refused before it
is read, whether it comes framed in a stream or alone.

Digests, derived ids and duplicate detection (§2.3, §3.4) are computed on
the JSON canonical form, never on protobuf bytes.

### 23.4 Numbering and compatibility

Field numbers are pinned in `schema/agentwire.fields`:

- A number, once given to a name, never changes and is never given to
  another name.
- A name the schemas gain is appended with the next number, past
  protobuf's reserved range 19000–19999.
- A name the schemas drop stays in the file, marked removed, and its number
  is `reserved` in the .proto. Readers still name it, so messages written
  before the removal decode whole.
- Numbers 2–15, which take one byte on the wire, went to the names most
  frequent in the captured fixtures' logs when the file was begun.

`tools/protogen` updates the file and the .proto from the schemas, and fails,
writing nothing, if the file renumbers anything against any version of it
in the repository's history. Tests fail when the committed file or .proto is
behind the schemas, or differs from any earlier version.

Within a major version (§21.1), the encoding changes as the schemas do,
additively: new names, new numbers. A reader whose numbering predates a
name refuses a message that holds that name by number, as it cannot name
the member. A writer that must reach such readers writes the members they
cannot name in `other_members`, by name, which every reader reads. As
numbers are given in increasing order and never change, a reader's
numbering is every number up to the highest it holds: a reader states that
number, and a writer encoding for it writes by name every member numbered
above it (`wireproto.LastField`, `wireproto.EncodeFor`). The
package, `agentwire.v1`, is the neutral form's major version; a new major
version may number afresh, under a new package.
