# Remote helpers

A Camber desktop window uses one helper for its entire lifetime. Its local sidecar communicates over stdio. A remote window uses an enrolled Linux or macOS daemon over HTTPS and a ticket-authenticated WebSocket. Each remote window has its own authenticated connection. The viewing Mac retains its shortcuts, menus, clipboard, notifications and window geometry. Remote windows require macOS 14 or newer for profile-specific WebKit storage.

The helper is the only ACP client. It launches providers, owns approvals and queues, and appends events to a per-conversation SQLite log. On reconnect, the viewer negotiates protocol v2 and resumes after its last applied sequence in the same store. A changed store requires a fresh binding. Handoffs and subagents use the originating daemon’s agents and workspaces. [Conversation storage and recovery](../thick-helper/README.md)

Projects, worktrees, Git operations, file reads and writes, watchers and terminals use the bound server. A reconnecting window can reattach to a live PTY and read retained output. Restarting the daemon ends its PTYs. The Mac can import explicitly selected clipboard or dropped files and export a document through its native save panel. A paired desktop has the authority of the service account, including access to its shell and files. [Installation and operation](SERVER.md) · [Transport contract](CONTRACT.md)

## Outside this milestone

- A multi-server sidebar or mixed-server split would need server-qualified navigation, persisted tab identity and routing for late responses, including when paths and conversation IDs coincide.
- Cross-server handoff or subagents would need a transfer model for workspace data, credentials, provenance and recovery when either machine disconnects.
- Linux local model execution and speech transcription are unavailable. Agent executables run on the server.
- Release compatibility across protocol versions, remote editor path mappings, routing browser-based MCP sign-in and targeting headless CLI window actions remain future work.
