# Legacy nav adoption fixtures

These recipes describe the pre-owned nav database after the normal acpnav
migrations have run through `20260716120000_conversation_legs`. They contain no
owned tables and can be seeded into an isolated database before testing
adoption. Apply `seed.sql` once. All IDs and timestamps are fixed so callers can
assert stable bindings and ordering across import and restart.

The rows cover the Phase 3 entry states:

| Conversation ID | Entry state | Expected identity/content |
| --- | --- | --- |
| `legacy-sessionless` | Persisted draft, no agent session | title `Untitled draft`, metadata `{"source":"fixture","ordinal":1}` |
| `legacy-native` | Writable native session | `fixture-agent/native-17`, title `Native history`, metadata ordinal 2 |
| `legacy-archived` | Archived native session | `fixture-agent/archive-9`, archived remains 1, title `Archived history` |
| `legacy-multileg` | Active session with committed frozen prefix | `fixture-agent/target-3`, two schema-1 legs in ordinal order, then active leg |

For `legacy-multileg`, the frozen boundary snapshot is:

1. `user_message`: `first leg prompt`
2. `agent_message`: `first leg answer`
3. handoff boundary `fixture-agent/source-1` → `fixture-agent/middle-2`
4. `user_message`: `middle leg prompt`
5. `agent_message`: `middle leg answer`
6. handoff boundary `fixture-agent/middle-2` → `fixture-agent/target-3`
7. The current `target-3` session is not part of these frozen rows and is
   loaded from ACP history by the adopter.

Each leg's turn indices are local to that leg. The expected global turn ranges
after materialization are `[0,1]` and `[3,4]`; handoff boundaries occupy event
indices 2 and 5. `plan_json` is empty for both legs. This mirrors the schema-1
materializer contract and gives importer tests a deterministic boundary oracle.

The SQL intentionally uses only legacy tables and is independent of Phase 3A
and 3B implementation code. It is a seed recipe, not a migration: use a fresh
database with the listed migrations applied, then execute this file.
