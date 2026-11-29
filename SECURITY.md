# Security

agentwire decodes what coding agents and their logs say: streams from
agent processes, transcripts on disk, and messages between clients and
agents. That input is not always trusted, so flaws matter; please report
them privately.

## Reporting a vulnerability

Use GitHub's private vulnerability reporting: the **Security** tab of this
repository, then **Report a vulnerability**. Please do not open a public
issue for a suspected vulnerability.

Include what you can of:

- the affected package (a codec, the fold, `validate`, `wireproto`, …) and
  version or commit;
- what an attacker needs (to write an agent's output or a log, to send a
  client message) and what they gain;
- steps or a test that shows it.

You will get an acknowledgement, and we will work with you on a fix and on
when to disclose it.

## Scope

In scope: the Go packages. For example: a crash, a hang or unbounded
memory on any input; a decoded conversation that says something its
input did not (a permission granted that was not, a tool call attributed
to the wrong turn); content a redacted copy should leave out but keeps.

agentwire holds data only. Running agents, permission policy, credentials
and storage belong to the applications that use it, and so do flaws in
them.
