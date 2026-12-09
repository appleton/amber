# Remote helpers

Each desktop window runs its conversations through one helper. Its local sidecar communicates over stdio. A remote window uses an enrolled Linux or macOS daemon over HTTPS and a ticket-authenticated WebSocket. Each remote window has its own authenticated connection. The viewing Mac retains its shortcuts, menus, clipboard, notifications and window geometry. Remote windows require macOS 14 or newer for profile-specific WebKit storage.

The helper is the only ACP client. It launches providers, owns approvals and queues, and appends events to a per-conversation SQLite log. On reconnect, the viewer negotiates protocol v2 and resumes after its last applied sequence in the same store. A changed store requires a fresh binding. Handoffs and subagents use the originating daemon’s agents and workspaces. [Conversation storage and recovery](../thick-helper/README.md)

Projects, worktrees, Git operations, file reads and writes, watchers and terminals use the bound server. A reconnecting window can reattach to a live PTY and read retained output. Restarting the daemon ends its PTYs. The Mac can import explicitly selected clipboard or dropped files and export a document through its native save panel. A paired desktop has the authority of the service account, including access to its shell and files. [Installation and operation](SERVER.md) · [Transport contract](CONTRACT.md)

## Projects across hosts

The local desktop lists projects from This Mac and enrolled remote helpers. Each checkout has a workspace ID and belongs to a project ID. Copies created by Amber keep their project ID, which lets the sidebar group their workspaces together. To group independently registered clones, use the project’s clone-link control and choose the checkout on the other host. The viewing Mac remembers the link. The desktop remembers the last listing from each enrolled host so its workspaces remain visible while it is offline. Opening a remote chat opens its owning host’s window.

When starting a project conversation, select the source workspace and destination host. Choosing the source host opens a chat in that checkout. Choosing a different host previews the source branch and commit and creates a worktree at that commit, including unpublished commits. If HEAD moves, refresh the preview before transferring. Uncommitted changes stay on the source. Both helpers must support workspace transfers. The same operation can bring work back to This Mac.

The destination reuses its repository for the project when available. The desktop relays a Git bundle in chunks over the existing authenticated connections. A matching commit skips the data transfer and a shared base commit can reduce its size. Each transfer supports a bundle up to 256 MiB. Git LFS objects and submodule repositories need separate setup. The destination applies its own configured project setup script. The new workspace evolves independently, and previous chats remain on their owning helper.

## Outside this milestone

- A split showing live tabs from different hosts would need host-qualified tab identity and routing for late responses.
- Cross-server handoff or subagents would need a transfer model for workspace data, credentials, provenance and recovery when either machine disconnects.
- Linux local model execution and speech transcription are unavailable. Agent executables run on the server.
- Release compatibility across protocol versions, remote editor path mappings, routing browser-based MCP sign-in and targeting headless CLI window actions remain future work.
