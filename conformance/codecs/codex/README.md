# Codex fixtures

The `*.json` files here are synthetic rollout vectors (`TestRolloutSplits`).

Each directory is one thread captured from a real Codex driven by the
synthetic model in `tools/codexslice` (no account, no credentials, a
throwaway home in a container without network), then reduced by
`tools/codexslice/sanitize.py`:

- `appserver.jsonl`: the app-server session as the client saw it, one
  `{dir, line}` per message, `dir` `in` for what the client wrote and `out`
  for what Codex wrote;
- `rollout.jsonl`: the thread's rollout file, with Codex's own texts (base
  instructions, the developer and environment items it adds, the skills
  body of its world state) replaced by placeholders that give their length;
- `capture.json`: the structure of each request the synthetic model
  received, without payload text: the tools' count, and each input item's
  type, role and the rollout line it equals (or that it is the
  instructions, whose text is consistent with the rollout's base
  instructions with text removed).

The conversation, ids issued by the synthetic model (`resp_slice_*`,
`rs_slice_*`, `msg_slice_*`, `fc_slice_*`, `call_slice_*`), the client's
message ids and paths (`/work`, `/tmp/home`) are synthetic. Thread, turn
and item uuids are the ones Codex issued.

| Directory | Codex | Scenario |
|---|---|---|
| `turn-approval-steer` | 0.172.0 | One turn: encrypted reasoning with a summary, text and a shell call in one response; a command approval the client accepts, with a steer sent while it waits; the call's output and the steered message; a final text answer |
