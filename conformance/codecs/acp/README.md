# ACP fixtures

The `*.json` files here are synthetic round-trip vectors (`TestACPRoundTrip`).

Each directory is one connection captured from a real ACP agent driven by
the synthetic Gemini model in `tools/acpslice` (no account, no credentials,
a throwaway home in a container without network), then reduced by
`tools/acpslice/sanitize.py`:

- `acp.jsonl`: every message of the connection, one `{from, message}` per
  line, `from` `client` for what the client wrote and `agent` for what the
  agent wrote;
- `capture.json`: the structure of each request the synthetic model
  received, without payload text: tools, system-instruction parts, each
  content's role and part kinds, and whether the user's text is the prompt
  as sent over ACP or the prompt wrapped in more.

The conversation, the client's message ids and paths (`/work`) are
synthetic. Session and tool-call ids are the ones the agent issued.

| Directory | Agent | Scenario |
|---|---|---|
| `slice-turn` | Antigravity CLI (`agy acp`) 1.5.18 | One prompt: a thought, text, a plan tool call, a shell command the client allows through `session/request_permission`, a question the client answers through `elicitation/create`, a final text; then `session/load` and its replay |
