# Working on agentwire

agentwire is generic: it knows nothing of the applications that use it.
Never name them, or anything private to them, in code, comments, tests,
fixtures or commit messages.

- English throughout.
- Conventional Commits: `type(scope): description`, focused on why.
- Every buffer and queue is bounded; inputs are validated at boundaries.
- Fixtures are synthetic: never real transcripts, paths, keys or tokens.
- Never drive a real agent with a real account in tests; use a fake model.
- Tests cover the failure a change prevents, not its source text.
