# Conformance vectors

Synthetic logs with the state, history projection and loss records a
reducer must produce from them (spec/neutral.md §22). The Go and TypeScript
reducers must pass the same vectors. Every vector is made up: no real
transcripts, paths, ids or keys.

## Format

`vectors/<name>.json`:

| Field | Meaning |
|---|---|
| `description` | What the vector checks |
| `spec` | The sections of spec/neutral.md it checks |
| `log` | The log: the header first (`#/$defs/Header`), then entries (`#/$defs/Entry`), in the order written |
| `expect.state` | The folded state (`#/$defs/State_`) after the whole log |
| `expect.projection` | The history projection (`#/$defs/Projection`) after the whole log |
| `expect.losses` | The loss records the fold reports, in order: `{kind, refs?}` |
| `expect.authoritative` | Whether the final state is authoritative (§3.4, §3.6). Absent means `true` |
| `expect.schemaInvalidEntries` | Entries (1-based, after the header) that break the schema on purpose, to test how a reducer treats invalid input. The schema test checks that the schema rejects them |

## Comparison

- **State:**
  - `session` is compared in full.
  - Each entity kind listed under `entities` is compared in full: every entity of that kind, each in its state schema, with `createdSeq`, the fields the log set, and no defaults or envelope fields. An empty map asserts there are none.
  - Kinds not listed are not compared.
- **Values:** JSON values compare exactly. Numbers compare by exact decimal value, never through floating point, so counts beyond 2^53 stay exact. Absent and present-but-empty are different values.
- **Projection:** only the fields `expect.projection` lists are compared; a field listed as `null` must be absent. An expectation with `messages` is a full projection and must match the schema; one without is partial. `reasons` compares in order.
- **Losses:** compared in order, by `kind`, and by `refs` where the expectation gives them.

## Codec vectors

`codecs/<codec>/<name>.json`, written by
`tools/conformance/gen_codecs.py conformance/codecs`:

- **`acp/`**: ACP messages from an agent (`in`). ACP in followed by ACP out must give them back (`out`, or `in` where absent), equal as JSON values with numbers exact. `expectLog` states what the neutral log must show in between: derived ids, retained native ids, the number of content entries. The cases are long ids, ids ACP did not send, annotations, embedded text versus blob with identical bytes, nested `_meta`, and chunk boundaries.
- **`codex/`**: a rollout (`rollout`) and sets of line indexes to split its reading at (`splits`). Every split must give the same log as reading it whole, including a split right after a tool output followed by an item of unknown type (codecs.md §4.7).

`go test ./conformance/` runs them through the registered codecs (`RegisterACP`, `RegisterRollout`). Like the reducer vectors before the reducer, they fail until those codecs exist.

## Running

`go test ./conformance/` does two things:

- It checks every vector against the schemas in `schema/`. That passes.
- It runs every vector through the registered reducer. That fails until a reducer is registered (`conformance.Register`).

This is deliberate: the vectors come before the reducers.

The vectors are written by `tools/conformance/gen.py conformance/vectors`.
Change them there.
