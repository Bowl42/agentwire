# pi fixtures

Each directory is one session captured from a real pi in RPC mode, driven
by the synthetic model in `tools/pislice` (no account, no credentials, a
throwaway home in a container without network), then reduced by
`tools/pislice/sanitize.py`:

- `rpc.jsonl`: the RPC session as the client saw it, one `{dir, line}` per
  record, `dir` `in` for what the client wrote and `out` for what pi wrote;
- `session.jsonl`: the session file pi wrote;
- `capture.json`: the structure of each request the synthetic model
  received, without payload text: whether its system prompt and tools are
  the session's system message, and each message block's role, type and
  the session entry it came from (or the context edit it carries).

In both JSONL files pi's own texts (its system prompt's content and
sections, its tool descriptions and parameter schemas) are replaced by
placeholders that give their length. The conversation, ids issued by the
synthetic model (`msg_pi_*`, `toolu_pi_*`), the extension's replacement and
paths (`/work`, `/tmp/home`) are synthetic. Session and entry ids are the
ones pi issued.

| Directory | pi | Scenario |
|---|---|---|
| `turn-tool-context-edit` | 1.6.1 | One prompt: thinking, text and a bash call in one response; the call's result; a synthetic extension's `context_edit` replacing that result in pi's context; a final text answer; then `get_entries` |
