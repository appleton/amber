# Amber identity audit

Generated with `python3 scripts/audit-amber-identity.py --write-report`.
The scan checks case-insensitive camber matches in effective tracked contents,
symlink targets and paths, including binary contents. Deleted paths are excluded.

- Matching paths: 0.
- Binary files with matches: 0.
- Retained text matches: 496 across 112 files.
- Unaccounted matches: 0.

These are read aliases, external identities, legacy upgrade contracts, or
historical records. New names use Amber. See [identity and compatibility](amber-rebrand.md)
for the three external decisions and the storage/transport behavior.

| Category | Occurrences |
| --- | ---: |
| Audit contract | 12 |
| Compatibility and historical documentation | 26 |
| Compatibility regression fixtures | 59 |
| Environment input aliases | 85 |
| Existing GitHub destinations and release gates | 3 |
| External bundle and OAuth registrations | 11 |
| Historical measurements | 182 |
| Legacy daemon profiles and service retirement | 14 |
| Live writer and control discovery aliases | 6 |
| Persisted browser state and markup | 5 |
| Persisted profiles and credentials | 4 |
| Phone recovery cookies, headers and fragments | 9 |
| Published legacy artifacts and source revisions | 8 |
| RPC and reserved metadata aliases | 25 |
| Running QA and phone state aliases | 30 |
| Saved transcript markers | 6 |
| Workspace skill and ignore aliases | 11 |

## File accounting

| File | Occurrences | Categories |
| --- | ---: | --- |
| `.github/workflows/helper-publish.yml` | 2 | Environment input aliases, Existing GitHub destinations and release gates |
| `.github/workflows/release-desktop.yml` | 3 | Environment input aliases, Existing GitHub destinations and release gates, Published legacy artifacts and source revisions |
| `.github/workflows/release-helper-runtime.yml` | 3 | Environment input aliases, Existing GitHub destinations and release gates, Published legacy artifacts and source revisions |
| `.gitignore` | 1 | Workspace skill and ignore aliases |
| `RELEASING.md` | 2 | Compatibility and historical documentation |
| `cmd/amber-helper/daemon.go` | 2 | Persisted profiles and credentials |
| `docs/amber-cli-plan.md` | 1 | Compatibility and historical documentation |
| `docs/amber-rebrand.md` | 16 | Compatibility and historical documentation |
| `docs/amber-rename-audit.md` | 1 | Audit contract |
| `docs/coding-with-agents.md` | 1 | Compatibility and historical documentation |
| `docs/performance-audit-2026-09-07.md` | 31 | Historical measurements |
| `docs/performance-audit/b4-measurements.json` | 42 | Historical measurements |
| `docs/performance-audit/implementation.md` | 58 | Historical measurements |
| `docs/performance-audit/l5-measurements.json` | 1 | Historical measurements |
| `docs/performance-audit/l6-measurements.json` | 42 | Historical measurements |
| `docs/performance-audit/measurements.json` | 4 | Historical measurements |
| `docs/performance-audit/review-follow-up-2026-09-15.md` | 1 | Historical measurements |
| `docs/performance-audit/review-follow-up-2026-09-16.md` | 3 | Historical measurements |
| `docs/remote-helper/SERVER.md` | 5 | Compatibility and historical documentation |
| `pkg/amber-cli/client.go` | 2 | Live writer and control discovery aliases |
| `pkg/amber-cli/install.go` | 1 | Workspace skill and ignore aliases |
| `pkg/amber-helper/internal/handler/acpnav/owned_turns.go` | 3 | RPC and reserved metadata aliases |
| `pkg/amber-helper/internal/handler/acpnav/store.go` | 1 | RPC and reserved metadata aliases |
| `pkg/amber-helper/internal/handler/config.go` | 1 | External bundle and OAuth registrations |
| `pkg/amber-helper/internal/handler/control_tools_test.go` | 1 | Compatibility regression fixtures |
| `pkg/amber-helper/internal/handler/github/status_test.go` | 2 | Compatibility regression fixtures |
| `pkg/amber-helper/internal/handler/handler.go` | 2 | RPC and reserved metadata aliases |
| `pkg/amber-helper/internal/handler/list_skills.go` | 2 | Workspace skill and ignore aliases |
| `pkg/amber-helper/internal/handler/list_skills_test.go` | 3 | Compatibility regression fixtures |
| `pkg/amber-helper/internal/handler/mcp_oauth.go` | 1 | External bundle and OAuth registrations |
| `pkg/amber-helper/internal/handler/ownedwriter/identity_test.go` | 5 | Compatibility regression fixtures |
| `pkg/amber-helper/internal/handler/ownedwriter/legacy.go` | 1 | Live writer and control discovery aliases |
| `pkg/amber-helper/internal/handler/ownedwriter/writer.go` | 2 | Live writer and control discovery aliases, RPC and reserved metadata aliases |
| `pkg/amber-helper/internal/handler/ownedwriter/writer_test.go` | 2 | Compatibility regression fixtures |
| `pkg/amber-helper/internal/handler/remoteaccess/amberqa.go` | 1 | Running QA and phone state aliases |
| `pkg/amber-helper/internal/handler/remoteaccess/identity_test.go` | 2 | Compatibility regression fixtures |
| `pkg/amber-helper/internal/handler/remoteaccess/owned_server.go` | 1 | RPC and reserved metadata aliases |
| `pkg/amber-helper/internal/handler/remoteaccess/server.go` | 6 | Phone recovery cookies, headers and fragments, RPC and reserved metadata aliases, Running QA and phone state aliases |
| `pkg/amber-helper/internal/handler/remoteaccess/session_cookie_test.go` | 2 | Compatibility regression fixtures |
| `pkg/amber-helper/internal/mcp/callback_broker.go` | 1 | External bundle and OAuth registrations |
| `pkg/amber-helper/internal/mcp/callback_broker_test.go` | 1 | Compatibility regression fixtures |
| `pkg/amber-helper/internal/workspacegit/registry.go` | 1 | Phone recovery cookies, headers and fragments |
| `pkg/amber-helper/methods/mcp_oauth.go` | 1 | External bundle and OAuth registrations |
| `pkg/amber-helper/methods/mcp_servers.go` | 1 | External bundle and OAuth registrations |
| `pkg/amber-helper/native/claude_history.go` | 1 | Saved transcript markers |
| `pkg/common/identity/identity.go` | 7 | Environment input aliases, RPC and reserved metadata aliases |
| `pkg/common/identity/identity_test.go` | 9 | Compatibility regression fixtures |
| `pkg/common/secrets/file_backend.go` | 1 | Persisted profiles and credentials |
| `pkg/common/secrets/file_identity_test.go` | 1 | Compatibility regression fixtures |
| `pkg/workspace/ignore/ignore.go` | 1 | Workspace skill and ignore aliases |
| `scripts/audit-amber-identity.py` | 11 | Audit contract |
| `scripts/build-macos-helper-runtime.sh` | 2 | Environment input aliases |
| `scripts/download-helper-runtime.sh` | 2 | Environment input aliases |
| `scripts/resolve-helper-release.sh` | 4 | Environment input aliases |
| `scripts/test-helper-linux.sh` | 18 | Environment input aliases |
| `scripts/verify-helper-runtime.sh` | 3 | Published legacy artifacts and source revisions |
| `ui/apps/desktop-assistant/README.md` | 1 | Compatibility and historical documentation |
| `ui/apps/desktop-assistant/scripts/build-cli.mjs` | 1 | Environment input aliases |
| `ui/apps/desktop-assistant/scripts/copy-helper.mjs` | 7 | Environment input aliases, Published legacy artifacts and source revisions |
| `ui/apps/desktop-assistant/scripts/remote-helper-manifest.mjs` | 1 | Published legacy artifacts and source revisions |
| `ui/apps/desktop-assistant/scripts/set-macos-build-sdk.mjs` | 1 | Environment input aliases |
| `ui/apps/desktop-assistant/src-tauri/Info.plist` | 2 | External bundle and OAuth registrations |
| `ui/apps/desktop-assistant/src-tauri/src/control.rs` | 2 | Live writer and control discovery aliases |
| `ui/apps/desktop-assistant/src-tauri/src/helper.rs` | 1 | External bundle and OAuth registrations |
| `ui/apps/desktop-assistant/src-tauri/src/identity.rs` | 6 | Environment input aliases, RPC and reserved metadata aliases |
| `ui/apps/desktop-assistant/src-tauri/src/navigation.rs` | 4 | Compatibility regression fixtures |
| `ui/apps/desktop-assistant/src-tauri/src/remote/bridge.rs` | 2 | RPC and reserved metadata aliases |
| `ui/apps/desktop-assistant/src-tauri/src/remote/client.rs` | 2 | Phone recovery cookies, headers and fragments |
| `ui/apps/desktop-assistant/src-tauri/src/remote/profiles.rs` | 1 | Persisted profiles and credentials |
| `ui/apps/desktop-assistant/src-tauri/src/remote/ssh_setup/inspect.rs` | 2 | Legacy daemon profiles and service retirement |
| `ui/apps/desktop-assistant/src-tauri/src/remote/ssh_setup/inspect.sh` | 4 | Legacy daemon profiles and service retirement |
| `ui/apps/desktop-assistant/src-tauri/src/remote/ssh_setup/manifest.rs` | 5 | Compatibility regression fixtures, Published legacy artifacts and source revisions |
| `ui/apps/desktop-assistant/src-tauri/src/remote/ssh_setup/retire-legacy-daemon.sh` | 7 | Legacy daemon profiles and service retirement |
| `ui/apps/desktop-assistant/src-tauri/src/remote/ssh_setup/steps.rs` | 1 | Legacy daemon profiles and service retirement |
| `ui/apps/desktop-assistant/src-tauri/tauri.conf.json` | 1 | External bundle and OAuth registrations |
| `ui/apps/desktop-assistant/src/amberqaBridge.ts` | 7 | Environment input aliases, Running QA and phone state aliases |
| `ui/apps/desktop-assistant/src/main.ts` | 6 | Environment input aliases, Running QA and phone state aliases |
| `ui/apps/desktop-assistant/src/rpc/host.ts` | 1 | External bundle and OAuth registrations |
| `ui/apps/desktop-assistant/vite.config.ts` | 1 | Environment input aliases |
| `ui/apps/mobile-remote/scripts/dev-helper.mjs` | 6 | Environment input aliases |
| `ui/apps/mobile-remote/src/main.ts` | 3 | Running QA and phone state aliases, Workspace skill and ignore aliases |
| `ui/apps/mobile-remote/vite.config.ts` | 3 | Environment input aliases |
| `ui/config/vite/src/index.ts` | 1 | Environment input aliases |
| `ui/packages/amberqa/amberqa.sh` | 3 | Environment input aliases, Running QA and phone state aliases |
| `ui/packages/amberqa/install.sh` | 7 | Running QA and phone state aliases, Workspace skill and ignore aliases |
| `ui/packages/amberqa/scripts/owned-parity/cases/headless.mjs` | 1 | Running QA and phone state aliases |
| `ui/packages/amberqa/scripts/owned-parity/releaseSmoke.mjs` | 1 | Environment input aliases |
| `ui/packages/amberqa/src/cli.ts` | 7 | Environment input aliases, Running QA and phone state aliases |
| `ui/packages/amberqa/src/commands/diagnostics.ts` | 2 | Environment input aliases |
| `ui/packages/amberqa/src/compat.test.ts` | 1 | Compatibility regression fixtures |
| `ui/packages/amberqa/src/compat.ts` | 5 | Running QA and phone state aliases |
| `ui/packages/amberqa/src/install.test.ts` | 9 | Compatibility regression fixtures |
| `ui/packages/amberqa/src/manage/state.ts` | 1 | Running QA and phone state aliases |
| `ui/packages/amberqa/src/manage/wrapper.ts` | 1 | Environment input aliases |
| `ui/packages/amberqa/src/server.ts` | 7 | Environment input aliases |
| `ui/packages/amberqa/src/targets/desktop.ts` | 3 | Environment input aliases |
| `ui/packages/amberqa/src/worktree/commands.ts` | 8 | Environment input aliases, Running QA and phone state aliases |
| `ui/packages/amberqa/src/worktree/slot.test.ts` | 1 | Compatibility regression fixtures |
| `ui/packages/amberqa/src/worktree/slot.ts` | 6 | Environment input aliases, Running QA and phone state aliases, Workspace skill and ignore aliases |
| `ui/packages/components/src/lib/components/markdown/RenderedMarkdown.svelte` | 1 | Persisted browser state and markup |
| `ui/packages/features/src/acp/components/mcp/ConnectorCatalog.test.ts` | 1 | Compatibility regression fixtures |
| `ui/packages/features/src/acp/components/mcp/connectorCatalog.ts` | 1 | External bundle and OAuth registrations |
| `ui/packages/features/src/acp/features/session/handoffContext.ts` | 3 | Saved transcript markers |
| `ui/packages/features/src/acp/features/session/hostContext.test.ts` | 1 | Compatibility regression fixtures |
| `ui/packages/features/src/acp/features/session/hostContext.ts` | 2 | Saved transcript markers |
| `ui/packages/features/src/acp/owned/viewportPreview.ts` | 2 | Persisted browser state and markup |
| `ui/packages/lib/src/identity/index.test.ts` | 5 | Compatibility regression fixtures |
| `ui/packages/lib/src/identity/index.ts` | 4 | RPC and reserved metadata aliases |
| `ui/packages/lib/src/storage/index.test.ts` | 2 | Compatibility regression fixtures |
| `ui/packages/lib/src/storage/index.ts` | 2 | Persisted browser state and markup |
| `ui/packages/remote-client/src/deviceSession.ts` | 2 | Phone recovery cookies, headers and fragments |
| `ui/scripts/release-helper/src/runtime-assets.test.ts` | 3 | Compatibility regression fixtures |
