# agentwire

> All earlier versions are obsolete. Please use v0.6.0 or later.

A neutral form for conversations with coding agents, and codecs between it
and each agent's own protocol: Claude Code, Codex, the Agent Client
Protocol (ACP) and pi. Message content is modelwire's neutral content;
agentwire adds what an agent does around it: turns, tool calls and what
they mean (running a command, editing a file, searching), permission
requests and questions, plans, subagents, compaction, usage.

Status: early. The neutral form, the codecs and the Go API may still
change.

## Principles

1. **ACP is the base.** The neutral form follows ACP's data model and
   names, extended where ACP has no place for something, so that ACP maps
   in and out with nothing lost that ACP can hold.
2. **An agent's own protocol is the truth.** Each codec follows what its
   agent sends, as observed and as documented; nothing is inferred.
3. **Data, not hosting.** agentwire says what a conversation is. Running
   agent processes, permission policy, credentials, storage and sync are
   the applications'.
4. **Model content is modelwire's.** Content in a model API's shape is
   decoded with modelwire, not parsed again here.

## Specification

- [spec/neutral.md](spec/neutral.md): the neutral form.
- [spec/codecs.md](spec/codecs.md): the mapping of each agent protocol onto it.

## Plan

Work proceeds in this order. Each step builds only on what the steps before
it settled.

1. **Semantics.** Identity, the log and its fold, the model-history
   projection, bounds, requests and actions, as `spec/neutral.md` states
   them.
2. **Executable contract.** The JSON Schema, synthetic conformance vectors
   (logs with their expected state, projection and loss records), and the
   reducer in Go and TypeScript, both passing the same vectors.
3. **Thin ACP codec, and one hard Claude Code slice**, live and transcript:
   - streamed reasoning, text and tool calls;
   - final replacement;
   - a permission answer;
   - replay reconciliation.

   This step verifies the id correspondences `spec/codecs.md` marks
   unconfirmed, against a real Claude Code driven by a fake model in a
   container.
4. **modelwire single-message and single-event decoding** (`spec/codecs.md`
   §6, R2 and R3).
5. **The remaining codecs:** Codex, then pi.
6. **Migration:** a consuming application decodes in shadow beside its
   current path until the two agree, then switches.

JSON is the canonical form; protobuf is the official wire encoding beside it
(`spec/neutral.md` §23, `schema/agentwire.proto`, package `wireproto`), a
lossless encoding of the same values that the vectors hold through.
`tools/wirebench` measures the two on realistic logs.

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md); report vulnerabilities as
[SECURITY.md](SECURITY.md) says.

## License

MIT; see [LICENSE](LICENSE).
