# Owned parity cases

Run the matrix from the repository root with the pinned Node and Go toolchain.

```sh
node ui/packages/camberqa/scripts/owned-parity/cases/headless.mjs both
node --test ui/packages/camberqa/scripts/owned-parity/cases/suite.test.mjs
CAMBER_PARITY_HELPER_TEST=both GOCACHE=/tmp/camber-gocache go test -tags=fts5 ./pkg/camber-cli/testdata/owned-agent -run '^TestFixtureHelperScenarios$' -count=1 -v
```

Use `off` or `owned` to select one mode. Optional case IDs narrow the run.
`CAMBER_HELPER_BIN` and `CAMBER_OWNED_AGENT_BIN` select prebuilt executables.
The default builds the current worktree with `fts5` and
`GOCACHE=/tmp/camber-gocache`. Owned startup needs local Unix-socket access.

The runner starts one normal stdio helper per case and mode with private
state. The off path uses the absent startup flag and legacy ACP RPCs.
The owned path checks v2 negotiation, issues commands through a primary
endpoint, and reads the event log through v2 subscription pages. Case inputs
cover helper behavior including the native CLI skills dispatcher. The cases
do not launch the app or certify renderer, desktop or phone parity.

Each case has an ordered `input` for the driver and an exact `expectedACP`
sequence starting with provider initialization. The fixture reads that same
file via `--scenario`. It checks the request method and declared fields before
performing updates, agent-to-helper requests, notifications, or replay. The
driver checks helper-delivered data and approval state and fails if either the
request counter or fixture completion log differs from the full sequence.
An agent request only counts as complete once the fixture validates its
correlated response. Restart and quota probe processes use the same counter.

For driver steps, `only` limits a step to `off` or `owned`, and mode fields on
`call` steps select the corresponding typed RPC. An `observe` step checks ordered
frames against explicit `frames` or notifications emitted by the listed
one-based `expectedACP` steps. Paths, session IDs and command IDs use the
substitutions documented in the case driver. `$includes` checks for matching
entries in variable-length helper response lists.

See the fixture README for the agent-side DSL. Keep all values synthetic.
The runner prints a private evidence directory containing a result for every
selected case and mode, helper logs, request and completion counters, and
the verified observations from successful cases.
