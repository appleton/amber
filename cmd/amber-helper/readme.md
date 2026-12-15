# `amber-helper` — the binary

This directory holds the `main` for the helper daemon. The interesting code,
JSON-RPC handlers, ACP proxy, and developer docs live one floor up at
[`pkg/camber-helper/`](../../pkg/camber-helper/README.md).

The desktop app launches the helper as a long-lived subprocess for each
workspace, communicating over stdio with JSON-RPC framed by the LSP base
protocol. Methods are namespaced `camber/…` so they can't collide with
LSP itself. The helper owns ACP provider connections and the conversation
log. See [Helper-owned conversations](../../docs/thick-helper/README.md).

```sh
# Build the binary
scripts/build-helper.sh bin/amber-helper

# See available CLI subcommands
bin/amber-helper --help
```

Assistant client code lives under [`../../ui/apps/`](../../ui/apps/).


## Daemon account and revocation

A paired device can run a shell and select absolute file paths with the daemon account's permissions. Each workspaceFiles operation checks entries against its selected root. Provider processes inherit the profile environment and run with the same account's access to files, including the profile's secret-store key. Providers may keep their own copies of prompts and host context.

Revoking a device disconnects its sockets and invalidates its credential. The operator command lists the remaining enrolled devices and running shared terminals. Previously started turns, durable shells, files written by the account and independently enrolled devices can survive revocation.

The workspace edit journal preserves conflicting recovery copies in the private profile. Startup removes unresolved copies older than 30 days.
