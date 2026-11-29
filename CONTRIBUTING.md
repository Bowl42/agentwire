# Contributing

Thanks for helping. A few rules keep agentwire what it is.

## Principles

- **Generic.** agentwire knows nothing of the applications that use it.
  Changes add general mechanisms; policy that belongs to one application
  stays in that application.
- **Specified.** `spec/` is the contract. A change to the neutral form or a
  codec's mapping changes the spec, the schemas in `schema/` and the
  conformance vectors in the same pull request.
- **Bounded.** Every buffer and queue has a limit, and input is checked at
  the boundary before it is used.
- **Synthetic fixtures.** Fixtures are never real transcripts, paths, keys
  or tokens. Codec fixtures come from a real agent driven by a fake model
  (`tools/*slice`), with the agent's own text left out. Tests never drive a
  real agent with a real account.
- Tests cover the failure a change prevents, not its source text.
- English throughout: code, comments, docs and commit messages. Commit
  messages follow Conventional Commits (`type(scope): description`),
  focused on why.

## Working on it

You need Go (see `go.mod`); regenerating the schemas or vectors also needs
Python 3.

```sh
go vet ./...
go test ./...
(cd tools/mwschema && go test ./...)
(cd tools/wirebench && go test ./...)
```

How each generated file is kept is in [schema/README.md](schema/README.md).
A fix comes with a test that fails without it.

## Pull requests

Keep a pull request to one change, describe what it changes and why, and
make sure the checks pass. Security problems are reported privately: see
[SECURITY.md](SECURITY.md).
