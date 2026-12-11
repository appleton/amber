# Remote helpers

Amber brings local and remote conversations into one desktop window. The local helper communicates over stdio. The desktop connects automatically to enrolled Linux and macOS helpers over HTTPS and ticket-authenticated WebSockets. Use Hosts to set up, edit, or forget an enrollment and check whether its helper is online. Amber retries on window focus and at regular intervals. When a connection needs access to its saved credential, macOS prompts automatically. If you dismiss the prompt, choose **Retry connection** in Hosts to try again.

On macOS, debug builds save remote-host device credentials in `dev-host-credentials/` under the app configuration directory. Each credential is a plaintext file readable and writable only by your account (0600), inside a private directory (0700). Existing pairings are copied from Keychain on first use, which may prompt once per host. Release builds use Keychain.

The helper is the only ACP client. It launches providers, owns approvals and queues, and appends events to a per-conversation SQLite log. On reconnect, the viewer negotiates protocol v2 and resumes after its last applied sequence in the same store. A changed store requires a fresh binding. Handoffs and subagents use the originating daemon’s agents and workspaces. [Conversation storage and recovery](../thick-helper/README.md)

Projects, worktrees, Git operations, file reads and writes, watchers and terminals use their owning helper. A reconnecting client can reattach to a live PTY and read retained output. Restarting the daemon ends its PTYs. The Mac can import explicitly selected clipboard or dropped files and export a document through its native save panel. A paired desktop has the authority of the service account, including access to its shell and files. [Installation and operation](SERVER.md) · [Transport contract](CONTRACT.md)

## Projects across hosts

The local desktop lists projects from This Mac and enrolled remote helpers. Each checkout has a workspace ID and belongs to a project ID. Copies created by Amber keep their project ID, which lets the sidebar group their workspaces together. To group independently registered clones, use the project’s clone-link control and choose the checkout on the other host. The viewing Mac remembers the link. The desktop remembers the last listing from each enrolled host so its workspaces remain visible while it is offline. Open a remote chat from the sidebar to continue it in the same window.

In a new conversation, use the inline project and host pickers to choose where the first prompt runs. Choose an existing checkout on the destination to work there directly. When transferring a project across hosts, Amber creates a worktree from the committed HEAD of the source project’s main checkout, including any unpublished commits. Uncommitted changes and changes in other worktrees stay on the source. Both helpers must support workspace transfers. The same operation can bring work back to This Mac.

The destination fetches the selected commit from the source helper. The desktop relays Git’s binary protocol over the enrolled connection, so the helpers can be on different networks. The first fetch into an empty repository copies the history reachable from the selected commit. Later fetches negotiate against the destination’s existing Git objects. The destination creates a worktree and applies its own configured project setup script. Git LFS objects and submodule repositories need separate setup. Each workspace evolves independently, and existing chats stay on their owning helper.

## Outside this milestone

- A split showing live tabs from different hosts would need host-qualified tab identity and routing for late responses.
- Cross-server handoff or subagents would need a transfer model for workspace data, credentials, provenance and recovery when either machine disconnects.
- Linux local model execution and speech transcription are unavailable. Agent executables run on the server.
- Release compatibility across protocol versions, remote editor path mappings, routing browser-based MCP sign-in and targeting headless CLI window actions remain future work.
