# @camber/remote-client

Browser-side client for camber-helper's remote access WebSocket
(`pkg/camber-helper/internal/handler/remoteaccess`). The mobile remote app
(`ui/apps/mobile-remote`) is a thin composition of this package plus pairing
and theming UI; nothing in here renders anything.

## Transport

| Module             | Role                                                                                                         |
| ------------------ | ------------------------------------------------------------------------------------------------------------ |
| `wsRpc.ts`         | JSON-RPC over a reconnecting WebSocket with single-use ticket authentication.                                |
| `ownedStream.ts`   | Validates the negotiated store and routes deliveries to the current connection's conversation subscriptions. |
| `deviceSession.ts` | Exchanges the persisted device token for a new session cookie after expiry.                                  |
| `remoteHost.ts`    | Connects shared webview requests, helper notifications and terminal reattachment to the paired socket.       |

The device token lives in browser local storage. The helper owns navigation and conversation history. The phone obtains a ticket from `/api/ws-ticket` and presents the conversation protocol version when opening `/api/ws`. An authenticated client with an incompatible conversation protocol receives HTTP 426. Reconnect resumes conversation subscriptions from their cursors and reattaches terminals.

## Stripping the feature

Remove `ui/apps/mobile-remote`, this package, and the helper's `remoteaccess`
/ `remoteterminal` sub-packages (plus their wiring in
`internal/handler/remote_access.go`, `remote_terminal.go`,
`session_events.go`). Shared UI keeps working: the mobile components in
`@camber/assistant` (`Mobile*`) and `@camber/features`
(`MobileSideBar`, sheets) are dedicated files with no tendrils into desktop
code paths.
