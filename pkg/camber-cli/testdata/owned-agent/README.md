# Owned conversation fixture

This executable speaks newline-delimited ACP JSON-RPC over stdin/stdout and
never starts another process or contacts a network service. Give each test a
private directory and an absolute counter path.

```sh
GOCACHE=/tmp/camber-gocache go build -tags=fts5 -o /tmp/owned-agent ./pkg/camber-cli/testdata/owned-agent
/tmp/owned-agent --counter /path/to/private/calls.jsonl
```

The default is stateless across process restarts. Each fresh process starts
at `session-1`. Pass `--early-new` to make it emit a recognizable delta
before the new-session reply, including when a restarted process reuses that
ID. Pass `--history-dir DIR` to retain the session ID allocation and replay
the synthetic user message and exact assistant updates on `session/load`.
History files contain only fixture-generated content.

The standard prompt streams “Fixture first.” and “Fixture final.”. Use
`fixture approval` for a permission request between the two deltas or
`fixture long approval` for the same turn with another 130 text deltas
before the request. The permission tool ID is always `fixture-tool`.
An active prompt supports ACP cancel and the steering extension.

For timing-sensitive cases, pass an existing private directory as
`--gate-dir DIR`. Create the relevant `NAME.hold` file before sending the
request, wait for `NAME.reached`, then remove the hold file to release the
barrier. Remove the reached marker before reusing a gate.

| Name | Where the fixture waits |
| --- | --- |
| `new-reply` | Before replying to `session/new`, after the early update if enabled |
| `load-replay` | After the first historical update and before the rest of replay |
| `prompt-received` | After recording the inbound prompt and before any output |
| `steer-outcome` | Before replying to a steer of the currently active prompt |
| `terminal-reply` | After the last delta and before the end-turn reply |

The counter appends and syncs one JSON line per inbound ACP method before
handling it. It records method and optional session ID, so callers can count
external delivery after killing the helper. Prompt content and permission
responses stay out of the counter.

## Scripted parity cases

Pass `--scenario FILE` with a fresh private counter and the case JSON from
`ui/packages/camberqa/scripts/owned-parity/cases/`. The fixture reads the
`expectedACP` array, which specifies every inbound request or notification
in order. Include `initialize` on every expected process start. The counter
also serves as the cursor for the next process, so preserve it across an exit
or a quota probe.

- `method` is required. `params` matches selected object keys and exact arrays.
  `$prefix` matches the ordered front of an array with extra fields allowed
  on each block. `$containsOnce` checks for one occurrence of a string.
- `actions` run in order before the `reply` or `error` is sent. An action emits
  a session `update`, emits an arbitrary ACP `frame`, waits on a named
  `gate`, or requests an abnormal process `exit`. A frame with an `answer`
  becomes a request and checks the correlated result against the declared
  fields. The scanner stays open while the action waits for the reply.
- `reply` is the result object and defaults to an empty object. Scripted
  `session/new` requires a synthetic `sessionId`. An expected authentication
  or provider failure uses `error` with the ACP code and message.
- `rememberPrompt` saves only the declared synthetic blocks for history.
  `replay` reuses the existing `session/load` path with `--history-dir`.
- `$sessionId` in outbound actions resolves to the current session.
  `$workspace` in request expectations resolves from
  `CAMBER_FIXTURE_WORKSPACE`. The fixture never copies received prompt blocks
  or agent-request answers into the audit files.

The normal counter format stays the same. Script mode adds a sibling
`<counter>.scenario` file with a one-based step, the method, and an error if
the expectation failed. It records the step after the actions finish.
The caller must check the full counter and completion log after the run
to detect an unused fixture or a missing asynchronous response.
