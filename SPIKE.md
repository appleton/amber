# Thick helper spike

Historical design and v1 contract. The desktop and paired phone now use the helper-owned v2 architecture in [the integration plan](docs/thick-helper/PLAN.md).

The proof is two independent clients watching and driving one conversation while either client can disconnect. The unit of ownership and replay is the navigation conversation ID. ACP session IDs are private routing keys. Run the experiment in a dedicated headless helper with its own navigation DB. Both clients connect to **that same process**. The desktop flag selects a small alternative Svelte view at startup.

## Findings from this checkout

- In `ui/packages/features/src/acp/ConnectionPool.ts`, `ACPConnectionPool` manages ACP connections. `features/SessionRepository.svelte.ts` constructs concrete `ACPSession` instances. Under `features/session/`, `SessionLoader.ts`, `SessionPrompting.ts`, `SessionQueue.ts` and `SessionTranscript.ts` deal with agent replay, prompting, queues and local transcript mutations. In particular, `ACPSessionTranscript.addUserMessage` inserts the sender's echo. Reusing that send path would double-render. `TurnMaterializer.apply/startTurn/completeOpenToolCalls/cancelOpenToolCalls` can run without the pool.
- Under `pkg/camber-helper/internal/handler/` (abbreviated **H/** below), `control/service.go` has `lockConversation`, `send`, `launch`, `steer`, `stop`. Launch writes control state, adds project instructions, calls the proxy on a detached goroutine, waits for the end cursor and records the result. `control/config.go:restoreSessionReserved` loads a cold session and reapplies guarded config. Preserve the prompt/restore permission checks. Existing start dedup hashes text only, steer explicitly rejects requestId, and control state and cursor do not form a durable transcript.
- `acpproxy/process.go` constructs the actual SDK ClientSideConnection over stdio. `compaction.go:compactionNotificationReader.Read` sees complete frames before SDK normalization. `client.go:SessionUpdate` already receives typed params, observes caller-token leaks, and enqueues delivery. `routeSessionEvent` separates load replay from live delivery. `handler.go:publishUserMessage` manufactures user chunks including relayed prompt blocks. `client.go:enqueueTurnEndedForTurn` orders the boundary after queued notifications. Neither SDK re-marshalling nor copying the entire publish sink gives the original agent stream.
- `session_events.go:sessionEventSink.PublishSessionUpdate` feeds `remoteaccess.SessionLog.Publish`; cursor, epoch, bounded resume and spill-backed history in `remoteaccess/sessionlog*.go` support live attach. They have a different lifetime and key from the new log. `remoteaccess/hub.go:Hub.NotifyClient` can target a connection, but ordinary notifications broadcast. `CamberHandler.HandleRemote` even wraps the request's Notify in fan-out.
- `approvals/store.go:RequestPermission/RequestElicitation/Respond/CancelSession/ResolveElicitation` implement first valid answer wins, including cancellation and replacement. The existing notifier sends snapshots after unlocking. Diffing those snapshots can lose transitions. `methods/acp_approvals.go` already defines card and answer data.
- `acpnav/store.go:Open` enables WAL, foreign keys and embedded up/down migrations. `initialize.go:ensureACPNavStore` opens this store and seeds agent configuration. Navigation permits sessionless conversations and saved handoff legs. `cmd/camber-helper/root_command.go` runs stdio or TCP LSP. Neither is an initialized standalone WS service. `remoteaccess/server.go:serveConn` already provides framed JSON-RPC, connection identities, ping and disconnect. `denylist.go:MethodAllowed` blocks remote control dispatch, but ordinarily allows most helper RPCs.

## Frozen JSON-RPC 2.0 contract, version 1

One JSON object per WebSocket text message. Exactly one helper process holds the state-dir lock and drives agents for that store. All six requests take a params object and return the result below. Method prefix is exactly `camber/conversation/`. Notification has no JSON-RPC id. Transport request id correlates a reply only.

| Suffix | Params → result | Effect |
| --- | --- | --- |
| list | Empty → ListResult | Owned, nonarchived conversations sorted by id ascending, including idle and empty ones |
| subscribe | Subscribe → Subscription | Start one stream on this connection and return its first backlog page |
| unsubscribe | Unsubscribe → Empty | Stop this connection's subscription, success also if already gone |
| send | Send → Ack | Text prompt with explicit dispatch |
| cancel | Cancel → Ack | Request cancellation of exactly the named running turn |
| respond | Respond → Ack | Answer precisely one outstanding permission or elicitation |
| didAppend | Delivery | Server → subscriber only, one durable event |

Go declarations for `pkg/camber-helper/methods/conversation.go`. Prefix the exported type names below with `Conversation` throughout that file to avoid collisions. The JSON field name is **exactly the TS field name on the corresponding line**. Give every field an explicit json tag, with omitempty only for pointers marked optional in TS. Embedded structs flatten. Arrays always encode as arrays. Existing ACPApproval and ACPApprovalsRespondParams retain their existing tags.

```go
type Empty struct{}
type Summary struct { ConversationID, Title, AgentServer string }
type ListResult struct { Conversations []Summary }
type Subscribe struct { ConversationID, SubscriptionID string; AfterSeq int64 }
type Subscription struct { SubscriptionID string; HeadSeq int64; Events []Event }
type Unsubscribe struct { SubscriptionID string }
type Delivery struct { SubscriptionID string; Event Event }
type Command struct { ConversationID, CommandID string }
type Send struct { Command; Dispatch, Text string; TurnID *string }
type Cancel struct { Command; TurnID string }
type Respond struct { Command; RequestSeq int64; Answer ACPApprovalsRespondParams }
type Ack struct { CommandID string; Seq int64 }
type Event struct { ConversationID string; Seq int64; At, Kind string; Data json.RawMessage }
// Concrete structs marshalled into Data, selected by Kind below
type AgentNotification struct { JSONRPC, Method string; Params json.RawMessage }
type UserMessage struct { TurnID, CommandID, Text, Dispatch string }
type TurnStarted struct { TurnID string }
type TurnEnded struct { TurnID, Status string; Detail *string }
type ApprovalRequested struct { Approval ACPApproval }
type ApprovalResolved struct { RequestSeq int64; Reason string }
type QueueChanged struct { CommandID, Text, Action string }
```

```ts
type Empty = Record<string, never>
type Summary = {conversationId:string, title:string, agentServer:string}
type ListResult = {conversations:Summary[]}
type Subscribe = {conversationId:string, subscriptionId:string, afterSeq:number}
type Subscription = {subscriptionId:string, headSeq:number, events:Event[]}
type Unsubscribe = {subscriptionId:string}
type Delivery = {subscriptionId:string, event:Event}
type Command = {conversationId:string, commandId:string}
type Send = Command & {dispatch:"start"|"queue"|"steer", text:string, turnId?:string}
type Cancel = Command & {turnId:string}
type Respond = Command & {requestSeq:number, answer:ACPApprovalsRespondParams}
type Ack = {commandId:string, seq:number}
type AgentNotification = {jsonrpc:"2.0", method:string, params:Record<string,unknown>}
type UserMessage = {turnId:string, commandId:string, text:string, dispatch:Send["dispatch"]}
type TurnStarted = {turnId:string}
type TurnEnded = {turnId:string, status:"completed"|"cancelled"|"failed"|"interrupted", detail?:string}
type ApprovalRequested = {approval:ACPApproval}
type ApprovalResolved = {requestSeq:number, reason:"answered"|"abandoned"|"replaced"}
type QueueChanged = {commandId:string, text:string, action:"added"|"started"|"dropped"}
type Payloads = {acp:AgentNotification,userMessage:UserMessage,turnStarted:TurnStarted,
  turnEnded:TurnEnded,approvalRequested:ApprovalRequested,approvalResolved:ApprovalResolved,
  queueChanged:QueueChanged,cancelRequested:TurnStarted}
type Event = { [K in keyof Payloads]: {conversationId:string, seq:number, at:string,
  kind:K, data:Payloads[K]} }[keyof Payloads]
```

The TS union is the narrowing contract at the decoder. Orval can represent RawMessage as unknown. Validate the discriminator and payload there. For acp, store the original JSON notification object (method, complete params including sessionId, update, _meta and unknown fields). JSON whitespace and key order are immaterial. Preserve session-scoped transcript extensions including Claude SDK messages and compaction by original method. Never put helper bridge wrappers, synthetic prompt relays, injected project/host context as a user command, or legacy sequence stamps in this slot. Unknown ACP update variants survive replay.

**Identity and sequencing.** Conversation IDs are nonempty, opaque and never recycled in this DB. Command and subscription IDs are client-generated UUIDs. A turn ID is the existing control form `conversationId/commandId` of the initiating message. `at` is helper UTC RFC3339Nano. Seqs are contiguous per conversation starting at 1, stable across restarts, integer JSON numbers in [1, 2^53−1]. Fail a write on exhaustion. afterSeq is exclusive and may be 0. Cursor belongs to a particular helper DB, conversation and materialized view. Fresh UI starts at 0.

**Replay barrier.** Under a consistent read snapshot get H=max(seq) or 0; reject afterSeq>H. Return oldest min(128,H−afterSeq) events in order and headSeq=H. On successful WS reply, one connection-owned worker reads SQLite strictly after the last returned seq, in pages of 128, draining the remaining backlog through H and then newer commits via didAppend. Use a per-stream poll (50 ms when empty) for the spike. No database transaction across a network write. SQLite is both backlog and live queue, so an append during handover needs no special buffer. Wire order is reply, remainder of backlog, live. C's connection adapter releases the worker only after Reply succeeds. On read/write failure close socket. Backpressure blocks only that connection, with bounded write deadline. Unsubscribe/disconnect cancels worker and excludes further sends after unsubscribe reply. Use a new subscriptionId for each attempt. Duplicate active ID is a conflict. Ignore retired IDs. Client advances only after reducing an event; discard seq ≤ cursor, reconnect from cursor on a gap. A cold view must replay from zero even when the last cursor is known.

For example, a stored row can be delivered as:

```json
{"jsonrpc":"2.0","method":"camber/conversation/didAppend","params":{"subscriptionId":"ea310fcb-8d55-4e08-826a-a7e5b5af9546","event":{"conversationId":"demo","seq":3,"at":"2026-11-29T12:00:00Z","kind":"acp","data":{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"agent-42","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"Hello"}}}}}}}
```

**Command processing.** Scope dedup to (conversationId,commandId), shared across methods, clients and restarts. Hash method plus canonical typed params (Go JSON sorted map keys, normalized optional fields, exact text). Reject blank text, malformed IDs, unknown dispatch, invalid seq and extraneous fields before admission. Authorize each request. Serialize valid commands and turn completion per conversation. Lookup receipt before checking mutable preconditions. Matching duplicate returns the saved Ack or stable error; conflicting reuse always fails. Cache definitive post-validation business rejections too. A concurrent duplicate waits for the first decision. A timeout or lost reply is retried with the identical ID. A new user action gets a new ID.

- start requires idle; queue starts immediately when idle, else logs added and waits FIFO. For admission to an idle turn append turnStarted then userMessage in the same transaction as the receipt (Ack.seq = userMessage.seq). Queued receipt points at added forever. When promoted, append queueChanged(started), turnStarted, userMessage atomically, using the original ID and text. Only that worker calls Prompt. A failed launch after admission produces turnEnded(failed). Drain the next item after the final turn boundary, including after cancellation. No user bubble on enqueue.
- steer requires turnId and the same active turn at dispatch. Set ACP _meta.steering.idleBehavior to "promptRequired" alongside expected-turn metadata. For start/queue omit turnId. Use the proxy's expected-turn guard; request idleBehavior=promptRequired for agents supporting it. Only injected succeeds, with one userMessage for the current turn and its seq as Ack. Refusal/failed/promptRequired is a terminal rejection. Never synthesize a second prompt. Agents capable only of detached startedNewTurn are unsupported for steering; gate by tested agent capability/configuration before sending. An unexpected detached outcome quarantines the session until operator restart and logs interrupted.
- cancel requires the expected active turn; success acknowledges cancelRequested (data {turnId}), with turnEnded emitted only upon actual settlement. respond requires requestSeq of the pending approvalRequested plus its full answer key (agentServer,sessionId,kind,id). Validate it against this conversation and this exact generation. Reuse store answer validation and first-winner semantics. Ack.seq = approvalResolved.seq. Ending a turn resolves remaining cards before its terminal event. An elicitation completion from the agent counts as answered. Do not persist answer contents in the stream.
- Prompt dispatch, steer and cancel target an external ACP process. SQLite cannot decide whether it received a call across a crash. Before any such call commit an accepted start or a pending command reservation. Never reissue an uncertain side effect on retry. For steer/cancel finalize pending → Ack plus its event (or terminal error) in one transaction. Run these calls on helper lifetime even if the socket closes. Completion and impact on the targeted turn must be ordered ahead of recording turnEnded. Do not hold a lock required by an ACP callback across a blocking ACP call.
- On exclusive helper startup, before accepting traffic, convert pending receipts to DELIVERY_UNKNOWN, resolve orphaned approvals as abandoned, close open turns as interrupted, drop remaining queued entries FIFO with queueChanged(dropped). Do this transactionally per conversation, including resetting stale control running state. Accepted receipts keep their original Ack. Restore the agent only for a subsequent new command. If persistence fails mid-run, fail closed, stop the owned agent and terminate the service so recovery marks uncertainty; never continue streaming across a missing write.

**Errors.** JSON-RPC -32601 unknown/unavailable method, -32602 invalid params/answer. Domain errors use -32040 with data {reason:string} and a human message. Reasons are NOT_FOUND (unowned, archived or missing), BUSY, STALE_TURN, ALREADY_RESOLVED, CURSOR_AHEAD, ID_CONFLICT, FORBIDDEN, UNSUPPORTED, AGENT_REJECTED, DELIVERY_UNKNOWN. Missing turn for steer/cancel is invalid params; mismatching turn is STALE_TURN. Disk/readiness failures are -32603. Preserve code and data through remoteaccess.connHandler.process, which currently falls back to invalid request for unrecognized Go error types. HTTP auth failure occurs before RPC.

**Registration.** A adds constants, typed params/results and doc/enum tags in methods, plus setupConversation(h) called by H/handler.go:New. Register the six request methods with registerExtensionMethod (use registerExtensionMethodNoDeadline for send/cancel/respond); publishClientSideTypes for didAppend as for ACPApprovalsDidChangeMethod. Handler closures resolve the initialized owned service at call time. Return unavailable in ordinary desktop-helper mode. For domain failures return the helper’s internal jsonrpc2.WireError with SetError(map[string]any{"reason": ...}), following acpproxy.activeSessionLoadError. C copies code, message and raw data into sourcegraph/jsonrpc2.Error at the WS boundary. Do runtime validation even when Huma validation is off. Do not tunnel through camber/control/dispatch. From root, A runs `pnpm -F @camber/helperapi codegen:up` on a free HELPER_OPENAPI_ADDR (default 127.0.0.1:18080). Its update.sh runs the local helper OpenAPI server then LOCAL_SCHEMA=... `pnpm -F @camber/helperapi codegen`. Commit-worthy output is under ui/packages/helperapi/src/gen. orval.config.ts strips client-side operations from callable wrappers. Share Event via the subscribe result schema. Verify schema exports at @camber/helperapi/schemas. No hand edits to generated output.

## Storage

A adds acpnav/migrations/20261129000000_conversation_stream.up.sql with the following SQL. Companion .down.sql drops conversation_receipts, conversation_events, owned_conversations in that order. Include both in acpnav/BUILD.bazel embedsrcs.

```sql
CREATE TABLE owned_conversations (
  conversation_id TEXT PRIMARY KEY NOT NULL REFERENCES conversations(id) ON DELETE CASCADE
);
CREATE TABLE conversation_events (
  conversation_id TEXT NOT NULL REFERENCES owned_conversations(conversation_id) ON DELETE CASCADE,
  seq INTEGER NOT NULL CHECK(seq BETWEEN 1 AND 9007199254740991),
  at TEXT NOT NULL, kind TEXT NOT NULL, data_json BLOB NOT NULL,
  PRIMARY KEY(conversation_id,seq)
) WITHOUT ROWID;
CREATE TABLE conversation_receipts (
  conversation_id TEXT NOT NULL REFERENCES owned_conversations(conversation_id) ON DELETE CASCADE,
  command_id TEXT NOT NULL, digest TEXT NOT NULL,
  state TEXT NOT NULL CHECK(state IN ('pending','ok','error')),
  result_json BLOB, -- exact Ack or {code,message,data}; NULL while pending
  PRIMARY KEY(conversation_id,command_id)
) WITHOUT ROWID;
```

Allocate max(seq)+1 after acquiring the SQLite write lock, in the same transaction as all related rows. Rollback consumes no seq. Serialize writers or retry the whole transaction on SQLITE_BUSY. No TTL, trimming or epoch reset. Archive retains rows, hard deletion cascades. Use owner-only permissions on the directory and SQLite/WAL files. Rebuild active turn, queue and pending approval generation by folding lifecycle rows in seq order. Disk grows with agent output.

## Parallel implementation packages

Paths below are exclusive, including adjacent tests and explicitly assigned BUILD files. H is the handler directory above. Start against the signatures here using package-local fakes. A lands method declarations first; owners integrate adapters in their own files. D alone owns pkg/camber-cli/BUILD.bazel including test dependencies. A owns H/BUILD.bazel even for C’s files. Each owner updates their own BUILD targets explicitly. No repo-wide Gazelle, formatting or lockfile edits by multiple owners.

### A · Wire, ledger and RPC integration · hard

- Own existing H/{handler.go,initialize.go,BUILD.bazel}, H/acpnav/BUILD.bazel, pkg/camber-helper/methods/BUILD.bazel and ui/packages/helperapi/src/gen/**. New methods/conversation.go, H/conversation{,_test}.go, H/acpnav/conversation_stream{,_test}.go and the two SQL files. Own registration, generated bindings and wiring control, approvals, store and connection hooks. B/C supply constructors and callback implementations to A.
- Expose on acpnav.Server: OwnedList(ctx) ([]methods.ConversationSummary,error), OwnedHeadPage(ctx,id string,after int64,limit int) (head int64,events []methods.ConversationEvent,err error), OwnedWrite(ctx,id string,fn func(*acpnav.OwnedTx) error) error. Within tx expose Append(kind string,data any) (seq int64,err error), Receipt(commandID string) (digest,state string,result json.RawMessage,err error) (empty state on miss), PutReceipt(commandID,digest,state string,result json.RawMessage) error. Provide EnrollOwned(ctx,id string,init func(*OwnedTx) error) error, inserting membership and invoking init in one transaction, OwnedTx.SetControlRecord(key string,record any) error for atomic control/<key> metadata writes, and OwnedTx.FailPending() error for uncertain reservations. Recovery can page the ledger with OwnedHeadPage; omit archived IDs from public list but scan every owned ID internally. Verify membership on reads/writes. Copy bytes before releasing SQLite resources.
- Route three mutations to B's control.Service.OwnedSend(ctx,*methods.ConversationSend), OwnedCancel(ctx,*methods.ConversationCancel), OwnedRespond(ctx,*methods.ConversationRespond), each returning (methods.ConversationAck,error). List and subscribe read only SQLite. Pass the first page and a closure to C's reply barrier. No worker in the global broadcast hub.
- Test independently with `bazelisk test //pkg/camber-helper/internal/handler/acpnav:all` and stub command methods at the interface boundary in tests. Accept when migration of populated DB, concurrent appends, rollback, duplicate reservations, restart, archive/delete and page boundaries pass. After B/C land run `bazelisk test //pkg/camber-helper/...` and regenerate/types-check bindings.

### B · Single ACP driver, capture and recovery · hard

- Own H/control/{service.go,config.go,BUILD.bazel}, H/acpproxy/{process.go,compaction.go,client.go,handler.go,events.go,BUILD.bazel}, H/approvals/{store.go,BUILD.bazel}. New owned*.go and owned*_test.go in these three dirs. Implement the methods handed to A, Service.RecoverOwned(ctx) error and Service.SeedOwned(ctx,id,agent,cwd string) error. Wire via setters configured by A; use a helper-lifetime glsp context with a local notification sink and unsupported Call. No captured webview connection.
- Seed is local operator provisioning: get or create the nav conversation with the supplied stable id and configured agent/workspace. For a new conversation reuse the initialize/NewSession/config/persist portion of control.create, bind and enroll before first prompt; handle early new-session updates by staging until sessionId is returned. Retrying seed verifies matching identity. For an existing unowned single-leg, idle, bound conversation in this dedicated DB, load history once: stage raw load frames, drain notifications, atomically enroll and append in order on successful load. Use EnrollOwned’s init callback for this batch. Refuse active, ambiguous (server,sessionId), handoff, or failed/unsupported load; expose no partial history. Subsequent cold restore discards replay, continues seq and preserves the existing timeline. No agent calls in list/subscribe.
- Refactor guarded preparation, launch, steering and cancellation out of existing control methods so both entry points use the same functions. Keep legacy CLI behavior covered. Owned control passes empty caller identity through existing escalation checks. Use the conversation lock for admission and queue transitions, a separate ordered writer for agent frames, and reserve expected turn across racing steer/cancel/end. The detached prompt owns the actual settlement and waits for the existing event-drain boundary before releasing the next turn. Recovery must handle failure before ACP prompt launch as well as after it.
- In the existing frame reader, classify original notifications synchronously before compaction rewrite. Copy raw frames for owned sessions into the ordered durable writer before releasing frames to the SDK; classify load/import at source, include unknown update variants. Keep existing token-revocation checks before making captured output visible. Keep synthetic relays out of this hook. Never attribute sessionless extensions by last focused conversation. For steer, stage any resulting agent frames until admission outcome so accepted userMessage precedes its response; preserve original frame order and flush on failure as well.
- At the approval store's actual insertion/removal points serialize durable transitions for owned keys (including supersede, ctx cancellation, CancelSession and URL complete) before unblocking waiter. Use request seq as generation ticket. Respond validates, commits answered event and successful receipt atomically before signaling the waiter. Avoid acquiring Service.lockConversation from inside store locks. Exercise cancellation and supersession against concurrent answers with a deadlock timeout.
- Isolate with existing fake Agent in control/service_test.go and temp SQLite. Run `bazelisk test //pkg/camber-helper/internal/handler/control:all //pkg/camber-helper/internal/handler/acpproxy:all //pkg/camber-helper/internal/handler/approvals:all`. Require single Prompt under concurrent retries, FIFO under cancel, stale steer rejected, unknown nested ACP field retained, import exactly once, final delta before end, two competing answers, duplicate answer ID, and crash recovery without external re-execution.

### C · Headless lifecycle and targeted WebSocket transport · hard

- Own cmd/camber-helper/{main.go,BUILD.bazel}, pkg/camber-helper/server/{server.go,BUILD.bazel}, H/remote_access.go and H/remoteaccess/{server.go,BUILD.bazel}. New cmd/camber-helper/serve.go, H/{serve.go,serve_test.go}, H/remoteaccess/owned*.go and tests. A owns H/BUILD.bazel; send it source/dependency names. Provide server.Serve(ctx,options) error facade because cmd cannot import helper/internal. Supply A with standalone-only setup options before handler.New runs setupRemoteAccess so persisted autoStart cannot open a second listener. A factors New() through NewWithOptions(options) with legacy defaults; C defines ServeOptions in H/serve.go and implements the standalone builder, leaving H/handler.go to A.
- `serve --state-dir DIR --port N [--web-origin ORIGIN] [--seed ID --agent NAME --workspace ABS]`. Require a private dedicated state dir, exclusive OS file lock through shutdown, private nav DB there (CAMBER_ACP_NAV_DB_PATH), separate remote state there. Refuse desktop's default nav DB. Load configured agent definitions through normal initialization. Run initialize with valid initialization options and no watched-files capability; use initialized/shutdown cleanup, cancel/reap agents on SIGINT/SIGTERM. Recover, optionally seed using B, then listen on 127.0.0.1 only. No stdin dependency. Default port 17874.
- Require CAMBER_SERVE_TOKEN (at least 32 random bytes encoded as hex). Standalone routes only: POST /api/ws-ticket with Authorization: Bearer TOKEN → {ticket:string}, no-store, short-lived single-use existing auth ticket; WS /api/ws?ticket=... redeems it, no cookie fallback. Constant-time token check. Accept native no-Origin or the one configured exact web origin; same check on upgrade and ticket POST/OPTIONS. CORS allow POST, Authorization only for that origin. No token in URL/build/logs. Read the secret into service memory and unset it before starting child processes. B filters CAMBER_SERVE_TOKEN from final agent subprocess environments in buildProcessEnv. Never mount ordinary pairing/control/terminal routes. Preserve normal mobile auth.
- Reuse serveConn/connHandler framing. In this mode accept only the six request names above, suppress legacy hub broadcasts and all server requests. Preserve structured helper errors. Add per-origin stream registry in remoteaccess with Stage(origin,requestID,subscriptionID string, worker func(context.Context,func(method string,params any) error) error) error and Stop(origin,subscriptionID string); use the namespaced GLSP request ID string for the post-reply hook, discard registration when the origin is no longer connected. Activate exactly its worker after successful conn.Reply; on failed reply discard and disconnect. Worker calls raw conn.Notify, checks cancellation, closes socket on delivery error, never wraps Notify. Disconnect cancels pending and active streams even if subscribe races teardown. A uses Stage/Stop only. Polling work runs on connection lifetime, outside h.handleCore's deferred cancel.
- Run `bazelisk build //cmd/camber-helper` and `bazelisk test //pkg/camber-helper/internal/handler/remoteaccess:all` with fake dispatch/real sockets. Accept on loopback-only bind, failed unauthorized/cross-origin/reused ticket, readiness before first successful RPC, exact error passthrough, no cross-connection delivery, blocked writer timeout, subscribe-before-reply race, cleanup on socket and process close.

### D · Go reference client and executable integration proof · medium

- Own pkg/camber-cli/{command.go,BUILD.bazel}; new attach.go, attach_test.go, attach_integration_test.go and testdata/owned-agent/** in that package. Register attach in NewCommandWithClient without desktop discovery. Use existing Go websocket/jsonrpc2 dependencies. One read loop demultiplexes replies and notifications. Ticket exchange before each connection; token never printed. Default CAMBER_SERVE_URL=http://127.0.0.1:17874. Reconnect a following client from last printed seq. Fresh process takes explicit --after.
- CLI grammar: attach list (JSON array of summaries), attach watch ID --after N (JSONL Event until interrupted), attach send ID --dispatch start|queue|steer --text TEXT [--turn-id ID] [--command-id UUID], attach cancel ID --turn-id ID and attach respond ID --request-seq N --answer-json JSON (both support --command-id). Generate ID once per invocation, preserve on transport retry, print Ack on stdout. Errors to stderr, nonzero exit. Never mix prompts/progress into JSONL.
- `go test ./pkg/camber-cli -run TestAttach` against httptest+WS stub independent of B/C; `go build -o /tmp/camber ./cmd/camber` follows docs/camber-cli.md. Own TestAttachEndToEnd (integration build tag): start real helper child on private state/config, register deterministic fixture agent via isolated assistant configuration, drive actual attach entry points. Fixture streams two deltas, blocks on a permission/form and supports load/cancel/steer. Compare two watchers' seq/data, long backlog >128, disconnect mid-turn, repeat command, restart helper and resume at old head. Assert one actual agent prompt via fixture counter. No desktop, cloud agent or network credentials in this test.

### E · Flagged webview session and renderer · medium

- Own ui/apps/desktop-assistant/{package.json,src/startup.ts}, new src/owned/{start.ts,OwnedPanel.svelte,transport.ts,transport.test.ts} there; ui/packages/features/package.json and new ui/packages/features/src/acp/owned/{index.ts,OwnedSession.svelte.ts,OwnedSession.test.ts}; root pnpm-lock.yaml only if a workspace dependency is added. Provide a narrow features export ./acp/owned. Use @camber/remote-client WsRpc with fresh ticket URL per reconnect; use helperapi generated wire types via type-only imports. No global helperapi runtime swap.
- In startup.ts select dynamic import of owned/start instead of main when VITE_CAMBER_SERVER_OWNED=1. Implement same start/reveal callbacks; mount list/connection form immediately. Accept loopback URL and token typed into memory. Render list, select by conversationId, subscribe and switch/close safely. Standard desktop dev origin is http://localhost:5177. Dedicated panel may reuse leaf event/card components; avoid importing app initialization that constructs the pool. Render message/thought text, tools and plan from materializer state. Provide start, cancel, permission options and elicitation form action/content. Show pending state until confirmed in stream. Hide unsupported controls.
- Feed acp params.update to TurnMaterializer.apply (adapt supported transcript extensions at this boundary); userMessage → resetContinuation + apply a user_message_chunk using commandId as messageId, text content and existing steer meta; turnStarted → startTurn(at); turnEnded → completeOpenToolCalls(at) or cancelOpenToolCalls(at) for interrupted/cancelled/failed, settle compactions. Import replayed ACP user chunks normally. Track queue and cards separately by commandId/requestSeq. Publish reactive snapshots after applying a page or notification. No optimistic transcript append. Same reducer for history/live, ignore unknown variants but advance cursor. Save cursor with in-memory reducer only. On new conversation/reset discard both. Reuse original command ID on uncertain reply; present explicit uncertainty for DELIVERY_UNKNOWN.
- Run `pnpm -F @camber/features test:unit`, `pnpm -F @camber/desktop-assistant test:unit` and `pnpm -F @camber/desktop-assistant check:types`. Use a fake feed with duplicate, gap, switch during replay, approvals/resolutions and disconnect between Ack and event. Make a pool access throw in the flagged-path test. Accept when both clients see the same transcript and pending card, one click on either clears both, and flag-off startup tests pass. Verify app with camberqa before/after screenshots per docs/coding-with-agents.md.

## Integration and demonstration

1. A publishes method definitions and store signatures. B builds driver with fake Agent, C exercises transport with fake dispatch, D exercises attach against a fake socket, E reduces typed fixtures. A wires B and C, regenerates, then E checks generated shapes. D runs the process test; E runs the visible two-client test last. Each owner formats only their files during parallel work.
2. From repo root run the following **after implementation**. For the manual run set AGENT to an installed, authenticated configured ACP agent supporting session/load. Use the fixture test for deterministic approval/steer coverage. The state directory is dedicated to this run; retain it for restart.

```sh
go build -tags=fts5 -o /tmp/camber-helper ./cmd/camber-helper
go build -o /tmp/camber ./cmd/camber
CAMBER_HELPER_BIN=/tmp/camber-helper go test -tags=integration ./pkg/camber-cli -run '^TestAttachEndToEnd$' -count=1
export CAMBER_SERVE_TOKEN="$(openssl rand -hex 32)"
: "${AGENT:?Set AGENT to a configured agent name}"
state="$(mktemp -d)"
serve() { /tmp/camber-helper serve --state-dir "$state" --port 17874 --web-origin http://localhost:5177 --seed demo --agent "$AGENT" --workspace "$PWD"; }
serve & helper=$!
# Wait for readiness via authenticated list.
until /tmp/camber attach list; do kill -0 "$helper" || exit 1; sleep 1; done
/tmp/camber attach watch demo --after 0 > "$state/view.jsonl" & watcher=$!
id="$(uuidgen)"
/tmp/camber attach send demo --dispatch start --text 'Reply with hello' --command-id "$id"
/tmp/camber attach send demo --dispatch start --text 'Reply with hello' --command-id "$id"
# Same Ack twice. Wait for turnEnded, then stop the viewer.
until jq -es 'any(.[]; .kind=="turnEnded")' "$state/view.jsonl" >/dev/null; do sleep 1; done
kill "$watcher"; wait "$watcher" || true
seq="$(tail -1 "$state/view.jsonl" | jq -r .seq)"
kill -TERM "$helper"; wait "$helper"
serve & helper=$!
until /tmp/camber attach list; do kill -0 "$helper" || exit 1; sleep 1; done
/tmp/camber attach watch demo --after "$seq" &
VITE_CAMBER_SERVER_OWNED=1 pnpm -F @camber/desktop-assistant dev
```

Enter the loopback URL and the same token in the flagged view, open demo and verify the first exchange appears once. Send from the webview. The resumed CLI prints its first event at seq+1. Close the view during generation, reopen, then exercise cancel and answer an approval from the opposite client. Save before/after screenshots with camberqa. Stop both watchers, desktop dev and helper after inspection.

## Risks and open questions for the rollout decision

- ACP offers no transactional external delivery or general idempotency key. An interrupted turn can have changed the workspace. The durable receipt prevents accidental replay; deciding whether to continue is a user action. A helper crash also terminates live approval waiters.
- Legacy transcripts are agent-owned. Import requires a quiescent source, exclusive use of the agent session and a successful session/load; a copied DB alone cannot establish ownership on another running helper. Only import with the previous owner stopped. Historical boundary times absent from replay stay unknown. Handoff legs, sessionless legacy drafts and multi-writer takeover need separate designs.
- Some agents echo user chunks or stream nonstandard/sessionless notifications. Verify actual adapters for duplicate IDs, detached steering and compaction. Suppress an identified exact self-echo at reduction time only when correlated by ID; retain raw frames. Do not guess identity from equal text. Unsupported agents should report capability limits explicitly.
- SQLite fsync cost per delta, polling cost per subscriber, transcript size (including opaque tool output), disk exhaustion and retention/privacy need measurement before shipping. Measure catch-up time and bytes for a long transcript. Durable storage expands exposure of agent-supplied data. Keep DB and token private, preserve existing credential-leak revocation, avoid logging payloads.
- Loopback plus bearer authenticates one local operator. An off-host deployment needs transport security and authorization before binding externally. The desktop shell may still launch its ordinary helper; the flagged view uses only the standalone socket for conversations. This spike excludes SSH, multi-server UI, mobile, mode/config editing, queue polish, Rust terminal/file relocation and Linux packaging.

## SPIKE CUTS (coordinator's ruling, overrides anything above)

This is a time-boxed spike to prove the shape, not a shippable feature. Where the design above is stricter than this list, this list wins.

1. **No import of existing conversations.** `--seed` creates a new conversation only. Skip the session/load import path entirely.
2. **Recovery is minimal.** On startup: close open turns as `interrupted`, drop queued entries, resolve open approvals as `abandoned`, mark pending receipts `DELIVERY_UNKNOWN`. No quarantine, no fail-closed process termination; on a persistence error log it and return the error.
3. **Steer is optional.** Implement it only if the existing control steer path can be reused in roughly 100 lines. Otherwise return `UNSUPPORTED`. No frame staging around steer.
4. **Approvals:** permission requests must work end to end. Elicitation forms are best effort. URL-mode elicitation is out.
5. **Tests:** one happy path plus the two or three edge cases that matter most for your package (for A: concurrent appends and paging; B: single Prompt under duplicate send, events in order; C: auth and no cross-connection delivery; D: reconnect from seq; E: duplicate and gap handling). Not the full acceptance matrix.
6. **E:** a plain panel is fine. Skip camberqa screenshots.
7. **Working together in one worktree:** edit only files your package owns. Do not commit, stash, reset or run repo-wide formatters. If the build breaks in a file you do not own, another agent is mid-edit: wait a minute and retry, and if it persists say so in your final reply and do not fix it yourself. Prefer `go build` / `go test -tags=fts5 ./pkg/...` on your own packages while iterating; Bazel serialises across agents and will be slow.
8. **Stop when the core path works.** End with a short report: what works, what you cut, exact commands you ran and their results, and anything another package owner needs from you.
