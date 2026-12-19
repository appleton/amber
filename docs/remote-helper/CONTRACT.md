# Remote helper desktop contract

The desktop uses one window for conversations across local and enrolled remote
helpers. Bind each enrolled connection and its credentials to one HTTPS origin.
The default origin is `https://<machine>.<tailnet>.ts.net:8737`. Tests use
`https://127.0.0.1:<port>` and explicitly trust the server profile's private
CA. Verify the certificate chain and hostname on every connection. A native
transport may omit Origin. Browser Origin must match the server. Keep the cookie
jar private to the profile and send credentials only to the enrolled origin.

1. On the server run `amber-helper daemon code`. Within five minutes POST
   `/api/enroll` with JSON `{"code":"…","deviceName":"Andy's Mac"}`.
   HTTP 200 returns `{"deviceId":"…","deviceToken":"…"}`. Save the token in
   the viewing Mac's credential store. Each code works once. New issuance
   replaces the previous code. Restart invalidates outstanding codes.
2. POST `/api/session` with `{"deviceToken":"…"}`. HTTP 200 returns
   `{"deviceId":"…"}` and a Secure HttpOnly SameSite=Strict
   `camber_remote_session` cookie (12 hours). GET `/api/me` with this cookie
   for deviceId, hostName and homeDirectory.
3. GET `/api/ws-ticket` with the cookie. Require HTTP 200 and
   `{"ticket":"…","conversationCapability":{"protocolVersion":2,"mode":"owned","storeId":"<uuid>"}}`.
   Upgrade to `wss://<same-authority>/api/ws?ticket=<urlencoded-ticket>&conversationProtocol=2`.
   Tickets last 30 seconds and are single use. Redact credential bodies,
   cookies and ticket URLs from telemetry.
4. Send one JSON-RPC 2.0 message per WS frame, using the ordinary generated
   helper method names and params directly. Notifications carry method and
   params. The helper assigns endpoint identity. Lifecycle, primary and
   operator control are private. The v2 schemas in
   `pkg/camber-helper/methods/{conversation,conversation_v2,owned_agent}.go`
   apply, including commandId receipts and interaction request sequence checks.
   Files, PTYs, projects, handoffs and child conversations belong to this server.
   A paired desktop is trusted as the daemon's OS user.
5. On reconnect fetch a fresh ticket, renewing the session on 401. A 401
   from session creation requires enrolment. For the same store subscribe
   using subscribeV2 with a fresh subscriptionId and the exclusive last
   applied afterSeq. Install the bounded page, then activateSubscription.
   Apply didAppend in sequence, drop duplicates and resubscribe at a gap.
   On store replacement discard cursors and pending commands. Start from zero.

Enrolment returns HTTP 400 for malformed input, 401 for an invalid, used or
expired code, 403 for rejected Origin, 429 after ten wrong guesses against the current code (issue a new code to resume enrolment), and 500 on persistence failure. Session and ticket routes
require valid credentials (401). Ticket fetch during store unavailability
returns 503. An incompatible upgrade returns 426. RPC errors retain code,
message and structured data.reason where supplied. Unknown or forbidden
methods return -32601 and malformed params return -32602. Device revocation
through `amber-helper daemon revoke DEVICE_ID` invalidates the credential,
sessions and outstanding tickets and closes live sockets.

GET or HEAD `/api/file?path=<percent-encoded-absolute-server-path>` uses the
same session cookie. A relative path is 400, a missing file or directory is
404, and a file over 20 MiB is 413. Treat file bytes as untrusted content.

For the full method set use the existing v2 conversation namespace, including
overview, open, subscribeV2, activateSubscription, unsubscribe, setPresence,
sendBlocks, updateQueue, cancelTurn, retry, configure, stageHandoff, goalAction,
rename, manage, markRead, respond, mcpSettings, mcpChange, readPayload, and
beginUpload/writeUpload/finishUpload. Agent and debug submethods and ordinary
paired helper RPCs share the socket. Agent login progress arrives as
`camber/jsonrpc/notify` with an `authenticate/update` message on the requesting
connection. Live conversation delivery uses `camber/conversation/didAppend`.
A WS frame must contain UTF-8 JSON text. Return an unsupported-method error
for an unrecognized server request. For domain failures inspect
`error.code === -32040` and `error.data.reason`. Daemon requests that need a
native desktop callback or helper-initiated browser sign-in return
`UNSUPPORTED`. CLI dispatch and enrolment administration have separate
same-user Unix socket ingress.

## Workspace and PTY requests

Authenticated paired v2 sockets expose `camber/workspaceFiles/{list,exists,read,create,write,move,trash,upload,watch,unwatch}`. Each call names an absolute server root. Entry paths and move destinations are relative to that root. Use `.` to list its immediate children. Write takes UTF-8 `content` and updates an existing writable UTF-8 file in place, preserving its ownership and access controls. The helper locks the file during the edit and attempts to restore the previous bytes on a write error. It stages recovery data in the private profile before editing. After a restart it completes an interrupted overwrite when the target’s identity and bytes still match. If it cannot confirm the identity, it retains the recovery data under workspace-edits for manual recovery. In-place writes require a regular, singly linked target and refuse a final symlink. Listing and reading follow relative and absolute symlinks whose targets resolve inside the selected root. Upload supplies standard base64 file bytes and creates a new entry. Trash returns a server-side recovery path. Text, images and uploads are bounded at 20 MiB per file. Watch and unwatch take a root and affect only that socket. The server sends `camber/workspaceFiles/didChange` with absolute paths in a changes array, with type 1 for creation, 2 for change and 3 for deletion. Disconnect releases watches. Re-establish them and refresh the listing on reconnect.

A remote terminal’s create request accepts a cwd and optional worktreePath. Attach takes terminal IDs and exclusive byte cursors. It returns retained data, an absolute end offset and a truncation flag. Disconnect releases subscriptions and leaves the PTY running until it exits, is deleted, or the daemon stops.

For daemon Claude and Codex sign-in, an `authenticationRequired` snapshot can advertise the terminal method `camber-claude-account` or `camber-codex-device`. The desktop calls the owning helper’s `camber/remoteTerminal/createLogin` with `agentServer`, `cwd` and optional worktree and terminal dimensions, and receives the ordinary `{tab}` result. The daemon resolves the CLI and credential environment from the initialized agent. Display `didWrite` output, open its HTTP(S) link on the viewer, and send pasted input with `write`. A fresh `agent/refreshConfig` verifies completion. Display `error.message` for login guidance when `error.data.serverLogin` is true. Login PTYs are private to their creating socket and close on disconnect.

## Project transfers

The desktop automatically polls each enrolled helper on startup, on window
focus, and at regular intervals. The Hosts view uses the catalog’s online state.
A failed poll marks the host offline and preserves its last successful listing.
`camber/acpNav/list` returns a stable `workspaceId` for each checkout and a
`projectId` shared by that project's checkouts. Treat each absolute path as
belonging to the helper that supplied it. Helpers predating these identifiers
can still supply a navigation listing.

The inline project and host pickers set the target for the first prompt.
If the destination already has the selected checkout, route the conversation
directly to its owning helper. When transferring a project, always export the
committed HEAD of its main checkout. Use the main checkout’s workspace ID even
when the source conversation was started in a linked worktree.

The desktop allocates one UUID per transfer and keeps it across retries. Both helpers must support the following `camber/acpNav/` methods.

1. Call `prepareGitSource` on the source with `requestId`, `workspaceId` and optionally the previewed `expectedCommit`. The response identifies the project, display name and exact commit to fetch.
2. Call `prepareGitDestination` with the same `requestId`, destination `projectId`, `projectName` and `commit`. Use the linked destination project ID when the user has linked independent clones.
3. Each preparation returns a short-lived, single-use `streamToken` and a `localPort`. The native desktop connects to `/api/workspace-git` with the token in the `X-Amber-Stream` header. For the local helper it uses IPv4 loopback and the returned port. For an enrolled helper it uses the profile’s TLS origin and a fresh authenticated WebSocket ticket, including when the connection runs through an SSH tunnel.
4. Relay binary messages in both directions with backpressure. An empty binary message ends the sender’s Git data. Each helper sends its own final text message containing either `result` or `error`. The desktop consumes these locally and returns the destination worktree path after both helpers succeed.
5. On interruption, prepare new streams using the original request ID. A completed import returns its existing worktree. Git negotiates against the objects available at the destination.

For Tailscale profiles created over SSH, Amber tries the saved SSH target for the
Git WebSocket only. The remote command uses `nc` or Python 3 to reach the
helper on its own Tailscale address. The desktop still verifies the paired TLS
origin before sending the ticket or stream token. If SSH or TLS setup fails or
takes longer than five seconds, Amber uses the normal Tailscale route. Once
the WebSocket upgrade starts, the ticket may already be spent, so switching
routes requires a fresh transfer attempt. Chat and preparation RPCs keep
using the configured connection throughout.

Older desktop clients can still use the bundle RPCs with helpers that support them.
