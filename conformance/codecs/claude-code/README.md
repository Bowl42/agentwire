# Claude Code fixtures

Each directory is one session captured from a real Claude Code driven by
the synthetic model in `tools/claudeslice` (no account, no credentials, a
throwaway home in a container without network), then reduced by
`tools/claudeslice/sanitize.py`:

- `stream.jsonl`: the stream-json session as the host saw it, one
  `{dir, line}` per line, `dir` `in` for what the host wrote to stdin and
  `out` for what Claude Code wrote to stdout;
- `transcript.jsonl`: the session transcript Claude Code wrote, without
  its request bodies and prompt snapshots, and with attachment lines cut
  to their identity and type;
- `capture.json`: the structure of each request the synthetic model
  received, without payload text: the system prompt's and tools' counts,
  and each message block's role, type and the transcript line it came from
  (an attachment, a user line, an assistant fragment), including context
  appended to a tool result. It keeps what Claude Code added to the
  model's input checkable without committing Claude Code's own prompt.

The conversation, ids issued by the synthetic model (`msg_slice_*`,
`toolu_slice_*`), paths (`/work`, `/tmp/home`) and the session are all
synthetic. Session, line and event uuids are the ones Claude Code issued.

| Directory | Claude Code | Scenario |
|---|---|---|
| `turn-tool-permission` | 2.1.332 | One turn: thinking, two text blocks and a Bash call in one response; a `can_use_tool` permission request the host allows; the tool result; a final text answer |
