# Amber identity audit

Generated with `python3 scripts/audit-amber-identity.py --write-report`.
The scan checks case-insensitive Camber and Poolside matches in tracked contents,
symlink targets and paths, including binary contents. Deleted paths are excluded.

- Matching paths: 0.
- Binary files with matches: 0.
- Retained text matches: 1515 across 247 files.
- Camber occurrences: 525; Poolside occurrences: 990.
- Unaccounted matches: 0.

These are compatibility aliases, external identities, actual Poolside provider
or protocol names, and historical records. Host names use Amber.
See [identity and compatibility](amber-rebrand.md)
for the three external decisions and the storage/transport behavior.

| Category | Occurrences |
| --- | ---: |
| Audit contract | 55 |
| Compatibility and historical documentation | 41 |
| Compatibility regression fixtures | 85 |
| Environment input aliases | 85 |
| Existing GitHub destinations and release gates | 3 |
| External bundle and OAuth registrations | 11 |
| Historical measurements | 186 |
| Legacy daemon profiles and service retirement | 14 |
| Live writer and control discovery aliases | 6 |
| Persisted browser state and markup | 8 |
| Persisted profiles and credentials | 6 |
| Persisted storage and file-opener aliases | 10 |
| Phone recovery cookies, headers and fragments | 9 |
| Poolside protocol extensions | 32 |
| Poolside provider identity and behavior | 44 |
| Provider and compatibility fixtures | 823 |
| Published legacy artifacts and source revisions | 8 |
| RPC and reserved metadata aliases | 25 |
| Running QA and phone state aliases | 30 |
| Saved transcript markers | 9 |
| Third-party dependencies and original attribution | 12 |
| Workspace skill and ignore aliases | 13 |

## File accounting

| File | Occurrences | Categories |
| --- | ---: | --- |
| `.amber/skills/amberqa/SKILL.md` | 1 | Poolside provider identity and behavior |
| `.github/workflows/helper-publish.yml` | 2 | Environment input aliases, Existing GitHub destinations and release gates |
| `.github/workflows/release-desktop.yml` | 3 | Environment input aliases, Existing GitHub destinations and release gates, Published legacy artifacts and source revisions |
| `.github/workflows/release-helper-runtime.yml` | 3 | Environment input aliases, Existing GitHub destinations and release gates, Published legacy artifacts and source revisions |
| `.gitignore` | 2 | Persisted storage and file-opener aliases, Workspace skill and ignore aliases |
| `AGENTS.md` | 1 | Poolside protocol extensions |
| `LICENSE` | 1 | Third-party dependencies and original attribution |
| `NOTICE.md` | 1 | Third-party dependencies and original attribution |
| `README.md` | 1 | Third-party dependencies and original attribution |
| `RELEASING.md` | 2 | Compatibility and historical documentation |
| `THIRD-PARTY-DEPENDENCIES.md` | 2 | Third-party dependencies and original attribution |
| `cmd/amber-helper/daemon.go` | 2 | Persisted profiles and credentials |
| `docs/acp-agent-configuration.md` | 1 | Compatibility and historical documentation |
| `docs/amber-cli-plan.md` | 1 | Compatibility and historical documentation |
| `docs/amber-rebrand.md` | 27 | Compatibility and historical documentation |
| `docs/amber-rename-audit.md` | 28 | Audit contract |
| `docs/coding-with-agents.md` | 1 | Compatibility and historical documentation |
| `docs/performance-audit-2026-09-07.md` | 31 | Historical measurements |
| `docs/performance-audit/b4-measurements.json` | 46 | Historical measurements |
| `docs/performance-audit/implementation.md` | 58 | Historical measurements |
| `docs/performance-audit/l5-measurements.json` | 1 | Historical measurements |
| `docs/performance-audit/l6-measurements.json` | 42 | Historical measurements |
| `docs/performance-audit/measurements.json` | 4 | Historical measurements |
| `docs/performance-audit/review-follow-up-2026-09-15.md` | 1 | Historical measurements |
| `docs/performance-audit/review-follow-up-2026-09-16.md` | 3 | Historical measurements |
| `docs/remote-helper/SERVER.md` | 4 | Compatibility and historical documentation |
| `docs/thick-helper/README.md` | 1 | Compatibility and historical documentation |
| `go.mod` | 3 | Third-party dependencies and original attribution |
| `go.sum` | 4 | Third-party dependencies and original attribution |
| `pkg/acp/README.md` | 2 | Poolside protocol extensions |
| `pkg/acp/extensions.go` | 9 | Poolside protocol extensions |
| `pkg/amber-cli/client.go` | 2 | Live writer and control discovery aliases |
| `pkg/amber-cli/install.go` | 1 | Workspace skill and ignore aliases |
| `pkg/amber-cli/testdata/owned-agent/main.go` | 3 | Poolside protocol extensions |
| `pkg/amber-helper/README.md` | 3 | Compatibility and historical documentation |
| `pkg/amber-helper/internal/gopls/gotoolsinternal/diff/diff_test.go` | 4 | Provider and compatibility fixtures |
| `pkg/amber-helper/internal/gopls/gotoolsinternal/diff/lcs/old_test.go` | 4 | Provider and compatibility fixtures |
| `pkg/amber-helper/internal/handler/acpnav/assistant_config.go` | 8 | Poolside provider identity and behavior |
| `pkg/amber-helper/internal/handler/acpnav/assistant_config_test.go` | 36 | Provider and compatibility fixtures |
| `pkg/amber-helper/internal/handler/acpnav/bind_conversation_session_test.go` | 8 | Provider and compatibility fixtures |
| `pkg/amber-helper/internal/handler/acpnav/conversation_handoff_test.go` | 12 | Provider and compatibility fixtures |
| `pkg/amber-helper/internal/handler/acpnav/owned_turns.go` | 3 | RPC and reserved metadata aliases |
| `pkg/amber-helper/internal/handler/acpnav/owned_turns_identity_test.go` | 19 | Compatibility regression fixtures |
| `pkg/amber-helper/internal/handler/acpnav/server_test.go` | 10 | Provider and compatibility fixtures |
| `pkg/amber-helper/internal/handler/acpnav/storage_paths_test.go` | 1 | Provider and compatibility fixtures |
| `pkg/amber-helper/internal/handler/acpnav/store.go` | 3 | Poolside provider identity and behavior, RPC and reserved metadata aliases |
| `pkg/amber-helper/internal/handler/acpnav/store_test.go` | 39 | Provider and compatibility fixtures |
| `pkg/amber-helper/internal/handler/acpproxy/agent_registry_test.go` | 10 | Provider and compatibility fixtures |
| `pkg/amber-helper/internal/handler/acpproxy/client_test.go` | 9 | Provider and compatibility fixtures |
| `pkg/amber-helper/internal/handler/acpproxy/compaction_test.go` | 3 | Provider and compatibility fixtures |
| `pkg/amber-helper/internal/handler/acpproxy/handler.go` | 1 | Poolside provider identity and behavior |
| `pkg/amber-helper/internal/handler/acpproxy/handler_test.go` | 2 | Provider and compatibility fixtures |
| `pkg/amber-helper/internal/handler/acpproxy/owned_debug_sanitize.go` | 7 | Poolside protocol extensions |
| `pkg/amber-helper/internal/handler/acpproxy/owned_debug_sanitize_test.go` | 1 | Provider and compatibility fixtures |
| `pkg/amber-helper/internal/handler/acpproxy/process.go` | 6 | Poolside provider identity and behavior |
| `pkg/amber-helper/internal/handler/acpproxy/process_test.go` | 1 | Provider and compatibility fixtures |
| `pkg/amber-helper/internal/handler/acpproxy/session_management.go` | 1 | Poolside protocol extensions |
| `pkg/amber-helper/internal/handler/acpregistry/registry_binary_test.go` | 3 | Provider and compatibility fixtures |
| `pkg/amber-helper/internal/handler/appcontrol/agent_servers_test.go` | 3 | Provider and compatibility fixtures |
| `pkg/amber-helper/internal/handler/approvals/store_test.go` | 16 | Provider and compatibility fixtures |
| `pkg/amber-helper/internal/handler/config.go` | 1 | External bundle and OAuth registrations |
| `pkg/amber-helper/internal/handler/control/tools_test.go` | 2 | Provider and compatibility fixtures |
| `pkg/amber-helper/internal/handler/control_tools_test.go` | 1 | Compatibility regression fixtures |
| `pkg/amber-helper/internal/handler/github/status_test.go` | 2 | Compatibility regression fixtures |
| `pkg/amber-helper/internal/handler/handler.go` | 2 | RPC and reserved metadata aliases |
| `pkg/amber-helper/internal/handler/initialize_test.go` | 8 | Provider and compatibility fixtures |
| `pkg/amber-helper/internal/handler/list_skills.go` | 4 | Workspace skill and ignore aliases |
| `pkg/amber-helper/internal/handler/list_skills_test.go` | 6 | Compatibility regression fixtures, Provider and compatibility fixtures |
| `pkg/amber-helper/internal/handler/mcp_oauth.go` | 1 | External bundle and OAuth registrations |
| `pkg/amber-helper/internal/handler/owned_actions_test.go` | 1 | Provider and compatibility fixtures |
| `pkg/amber-helper/internal/handler/ownedwriter/identity_test.go` | 5 | Compatibility regression fixtures |
| `pkg/amber-helper/internal/handler/ownedwriter/legacy.go` | 1 | Live writer and control discovery aliases |
| `pkg/amber-helper/internal/handler/ownedwriter/writer.go` | 2 | Live writer and control discovery aliases, RPC and reserved metadata aliases |
| `pkg/amber-helper/internal/handler/ownedwriter/writer_namespace_test.go` | 2 | Compatibility regression fixtures |
| `pkg/amber-helper/internal/handler/ownedwriter/writer_test.go` | 2 | Compatibility regression fixtures |
| `pkg/amber-helper/internal/handler/remoteaccess/amberqa.go` | 1 | Running QA and phone state aliases |
| `pkg/amber-helper/internal/handler/remoteaccess/identity_test.go` | 2 | Compatibility regression fixtures |
| `pkg/amber-helper/internal/handler/remoteaccess/owned_server.go` | 1 | RPC and reserved metadata aliases |
| `pkg/amber-helper/internal/handler/remoteaccess/server.go` | 6 | Phone recovery cookies, headers and fragments, RPC and reserved metadata aliases, Running QA and phone state aliases |
| `pkg/amber-helper/internal/handler/remoteaccess/session_cookie_test.go` | 2 | Compatibility regression fixtures |
| `pkg/amber-helper/internal/handler/remoteaccess/sessionlog_test.go` | 15 | Provider and compatibility fixtures |
| `pkg/amber-helper/internal/mcp/callback_broker.go` | 1 | External bundle and OAuth registrations |
| `pkg/amber-helper/internal/mcp/callback_broker_test.go` | 1 | Compatibility regression fixtures |
| `pkg/amber-helper/internal/mcp/mcp.go` | 1 | Persisted profiles and credentials |
| `pkg/amber-helper/internal/mcp/oauth_flow_test.go` | 1 | Provider and compatibility fixtures |
| `pkg/amber-helper/internal/mcp/store_test.go` | 1 | Provider and compatibility fixtures |
| `pkg/amber-helper/internal/workspacegit/registry.go` | 1 | Phone recovery cookies, headers and fragments |
| `pkg/amber-helper/methods/conversation_v2_test.go` | 1 | Provider and compatibility fixtures |
| `pkg/amber-helper/methods/mcp_oauth.go` | 1 | External bundle and OAuth registrations |
| `pkg/amber-helper/methods/mcp_servers.go` | 1 | External bundle and OAuth registrations |
| `pkg/amber-helper/native/claude_history.go` | 2 | Saved transcript markers |
| `pkg/amber-helper/native/codex.go` | 2 | Poolside protocol extensions |
| `pkg/amber-helper/native/codex_test.go` | 1 | Provider and compatibility fixtures |
| `pkg/common/identity/identity.go` | 7 | Environment input aliases, RPC and reserved metadata aliases |
| `pkg/common/identity/identity_test.go` | 10 | Compatibility regression fixtures |
| `pkg/common/secrets/amber_secret_store.go` | 1 | Persisted profiles and credentials |
| `pkg/common/secrets/amber_secret_store_test.go` | 4 | Provider and compatibility fixtures |
| `pkg/common/secrets/file_backend.go` | 1 | Persisted profiles and credentials |
| `pkg/common/secrets/file_identity_test.go` | 1 | Compatibility regression fixtures |
| `pkg/common/userconfig/migrate.go` | 3 | Persisted storage and file-opener aliases |
| `pkg/common/userconfig/migrate_test.go` | 22 | Provider and compatibility fixtures |
| `pkg/common/userconfig/path.go` | 1 | Persisted storage and file-opener aliases |
| `pkg/workspace/ignore/ignore.go` | 1 | Workspace skill and ignore aliases |
| `scripts/audit-amber-identity.py` | 27 | Audit contract |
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
| `ui/apps/desktop-assistant/src-tauri/src/config_directory.rs` | 16 | Persisted storage and file-opener aliases, Provider and compatibility fixtures |
| `ui/apps/desktop-assistant/src-tauri/src/control.rs` | 2 | Live writer and control discovery aliases |
| `ui/apps/desktop-assistant/src-tauri/src/desktop_openers.rs` | 7 | Persisted storage and file-opener aliases, Provider and compatibility fixtures |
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
| `ui/apps/desktop-assistant/src-tauri/src/settings.rs` | 4 | Provider and compatibility fixtures |
| `ui/apps/desktop-assistant/src-tauri/tauri.conf.json` | 1 | External bundle and OAuth registrations |
| `ui/apps/desktop-assistant/src/amberqaBridge.ts` | 7 | Environment input aliases, Running QA and phone state aliases |
| `ui/apps/desktop-assistant/src/main.ts` | 6 | Environment input aliases, Running QA and phone state aliases |
| `ui/apps/desktop-assistant/src/rpc/compositeHost.test.ts` | 2 | Provider and compatibility fixtures |
| `ui/apps/desktop-assistant/src/rpc/compositeHost.ts` | 1 | Persisted storage and file-opener aliases |
| `ui/apps/desktop-assistant/src/rpc/host.test.ts` | 1 | Provider and compatibility fixtures |
| `ui/apps/desktop-assistant/src/rpc/host.ts` | 1 | External bundle and OAuth registrations |
| `ui/apps/desktop-assistant/vite.config.ts` | 1 | Environment input aliases |
| `ui/apps/mobile-remote/scripts/dev-helper.mjs` | 6 | Environment input aliases |
| `ui/apps/mobile-remote/src/main.ts` | 3 | Running QA and phone state aliases, Workspace skill and ignore aliases |
| `ui/apps/mobile-remote/src/settings.test.ts` | 2 | Compatibility regression fixtures |
| `ui/apps/mobile-remote/vite.config.ts` | 3 | Environment input aliases |
| `ui/config/vite/src/index.ts` | 1 | Environment input aliases |
| `ui/packages/amberqa/amberqa.sh` | 3 | Environment input aliases, Running QA and phone state aliases |
| `ui/packages/amberqa/install.sh` | 7 | Running QA and phone state aliases, Workspace skill and ignore aliases |
| `ui/packages/amberqa/scripts/owned-parity/cases/21-22-interactions.json` | 1 | Provider and compatibility fixtures |
| `ui/packages/amberqa/scripts/owned-parity/cases/29-33-rendering.json` | 2 | Provider and compatibility fixtures |
| `ui/packages/amberqa/scripts/owned-parity/cases/43-mcp.json` | 3 | Provider and compatibility fixtures |
| `ui/packages/amberqa/scripts/owned-parity/cases/44-45-suggestions-notices.json` | 1 | Provider and compatibility fixtures |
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
| `ui/packages/assistant/src/acp/AgentUpdateBanner.test.svelte` | 1 | Provider and compatibility fixtures |
| `ui/packages/assistant/src/acp/AgentUpdateBanner.test.ts` | 5 | Provider and compatibility fixtures |
| `ui/packages/assistant/src/acp/DesktopPanel.stories.svelte` | 5 | Provider and compatibility fixtures |
| `ui/packages/assistant/src/acp/DesktopPanel.test.ts` | 41 | Provider and compatibility fixtures |
| `ui/packages/assistant/src/acp/MobileShell.svelte` | 2 | Poolside provider identity and behavior |
| `ui/packages/assistant/src/acp/runtime/ChatOnlyRuntime.svelte.ts` | 3 | Poolside provider identity and behavior |
| `ui/packages/assistant/src/acp/runtime/ChatOnlyRuntime.test.ts` | 2 | Provider and compatibility fixtures |
| `ui/packages/assistant/src/acp/runtime/DesktopRuntime.svelte.test.ts` | 2 | Provider and compatibility fixtures |
| `ui/packages/assistant/src/acp/runtime/shared/PendingSessionBootstrap.test.ts` | 6 | Provider and compatibility fixtures |
| `ui/packages/assistant/src/acp/runtime/shared/registerAttentionBadgeEffect.test.svelte` | 1 | Provider and compatibility fixtures |
| `ui/packages/assistant/src/acp/runtime/shared/registerAttentionBadgeEffect.test.ts` | 2 | Provider and compatibility fixtures |
| `ui/packages/components/src/lib/components/file-diff/PatchDiff.stories.svelte` | 1 | Provider and compatibility fixtures |
| `ui/packages/components/src/lib/components/markdown/Markdown.css` | 2 | Persisted browser state and markup |
| `ui/packages/components/src/lib/components/markdown/RenderedMarkdown.svelte` | 2 | Persisted browser state and markup |
| `ui/packages/features/src/acp/agentRegistry.test.ts` | 6 | Provider and compatibility fixtures |
| `ui/packages/features/src/acp/agentRequirements.ts` | 2 | Poolside provider identity and behavior |
| `ui/packages/features/src/acp/agentServers.ts` | 1 | Poolside provider identity and behavior |
| `ui/packages/features/src/acp/agentVersions.test.ts` | 1 | Provider and compatibility fixtures |
| `ui/packages/features/src/acp/components/AuthRequiredPanel.stories.svelte` | 6 | Provider and compatibility fixtures |
| `ui/packages/features/src/acp/components/DesktopSideBar.stories.svelte` | 5 | Provider and compatibility fixtures |
| `ui/packages/features/src/acp/components/DesktopSideBar.test.ts` | 3 | Provider and compatibility fixtures |
| `ui/packages/features/src/acp/components/HandoffConfirmationProvider.test.ts` | 2 | Provider and compatibility fixtures |
| `ui/packages/features/src/acp/components/IDESideBar.stories.svelte` | 5 | Provider and compatibility fixtures |
| `ui/packages/features/src/acp/components/MobileConversationActions.svelte` | 1 | Poolside provider identity and behavior |
| `ui/packages/features/src/acp/components/MobileConversationActions.test.ts` | 2 | Provider and compatibility fixtures |
| `ui/packages/features/src/acp/components/MobileSideBar.test.ts` | 1 | Provider and compatibility fixtures |
| `ui/packages/features/src/acp/components/SessionEventsRenderer.stories.svelte` | 1 | Provider and compatibility fixtures |
| `ui/packages/features/src/acp/components/SessionEventsRenderer.test.ts` | 2 | Provider and compatibility fixtures |
| `ui/packages/features/src/acp/components/UserMCPServersSection.svelte` | 9 | Poolside provider identity and behavior |
| `ui/packages/features/src/acp/components/chat/ChatPane.test.ts` | 28 | Provider and compatibility fixtures |
| `ui/packages/features/src/acp/components/chat/ConversationHeader.test.ts` | 2 | Provider and compatibility fixtures |
| `ui/packages/features/src/acp/components/chat/EmptyStateProjectSelector.test.ts` | 3 | Provider and compatibility fixtures |
| `ui/packages/features/src/acp/components/chat/PromptSubmission.test.ts` | 4 | Provider and compatibility fixtures |
| `ui/packages/features/src/acp/components/chat/desktopChatTabStatus.test.ts` | 3 | Provider and compatibility fixtures |
| `ui/packages/features/src/acp/components/chat/desktopFilesTreeContextMenu.test.ts` | 3 | Provider and compatibility fixtures |
| `ui/packages/features/src/acp/components/chat/desktopImageContextMenu.test.ts` | 3 | Provider and compatibility fixtures |
| `ui/packages/features/src/acp/components/chat/desktopLayoutPersistence.test.ts` | 2 | Compatibility regression fixtures |
| `ui/packages/features/src/acp/components/chat/menus/config/ConfigSelectDropdown.test.ts` | 7 | Provider and compatibility fixtures |
| `ui/packages/features/src/acp/components/chat/menus/config/PromptConfigControls.test.ts` | 22 | Provider and compatibility fixtures |
| `ui/packages/features/src/acp/components/chat/menus/config/agentConfig.test.ts` | 11 | Provider and compatibility fixtures |
| `ui/packages/features/src/acp/components/events/PermissionRequest.test.ts` | 1 | Provider and compatibility fixtures |
| `ui/packages/features/src/acp/components/events/tool/SubagentToolCall.fixture.svelte` | 1 | Provider and compatibility fixtures |
| `ui/packages/features/src/acp/components/fixtures.ts` | 2 | Provider and compatibility fixtures |
| `ui/packages/features/src/acp/components/hosts/FederatedWorkspaces.svelte.test.ts` | 3 | Provider and compatibility fixtures |
| `ui/packages/features/src/acp/components/mcp/ConnectorCatalog.test.ts` | 1 | Compatibility regression fixtures |
| `ui/packages/features/src/acp/components/mcp/connectorCatalog.ts` | 1 | External bundle and OAuth registrations |
| `ui/packages/features/src/acp/components/sessionPickerUtil.test.ts` | 1 | Provider and compatibility fixtures |
| `ui/packages/features/src/acp/components/sidebar/ConversationGroup.test.ts` | 3 | Provider and compatibility fixtures |
| `ui/packages/features/src/acp/components/sidebar/ConversationRowPopover.test.ts` | 1 | Provider and compatibility fixtures |
| `ui/packages/features/src/acp/components/sidebar/ConversationRowPopoverContent.test.ts` | 1 | Provider and compatibility fixtures |
| `ui/packages/features/src/acp/components/sidebar/DesktopProjectSection.test.ts` | 2 | Provider and compatibility fixtures |
| `ui/packages/features/src/acp/components/sidebar/desktopConversationSearchFileOpen.test.ts` | 1 | Provider and compatibility fixtures |
| `ui/packages/features/src/acp/components/sidebar/desktopConversationSearchFileOpen.ts` | 1 | Persisted storage and file-opener aliases |
| `ui/packages/features/src/acp/components/sidebar/sidebarSection.test.ts` | 1 | Provider and compatibility fixtures |
| `ui/packages/features/src/acp/components/terminalLinks.test.ts` | 3 | Provider and compatibility fixtures |
| `ui/packages/features/src/acp/features/AgentRepository.test.ts` | 205 | Provider and compatibility fixtures |
| `ui/packages/features/src/acp/features/AgentServersRepository.test.ts` | 1 | Provider and compatibility fixtures |
| `ui/packages/features/src/acp/features/AgentUpdateRepository.test.ts` | 45 | Provider and compatibility fixtures |
| `ui/packages/features/src/acp/features/ChatSessionScope.test.ts` | 7 | Provider and compatibility fixtures |
| `ui/packages/features/src/acp/features/ConversationRepository.test.ts` | 7 | Provider and compatibility fixtures |
| `ui/packages/features/src/acp/features/HistoryRepository.test.ts` | 4 | Provider and compatibility fixtures |
| `ui/packages/features/src/acp/features/MCPSettingsRepository.svelte.ts` | 8 | Poolside provider identity and behavior |
| `ui/packages/features/src/acp/features/MCPSettingsRepository.test.ts` | 2 | Provider and compatibility fixtures |
| `ui/packages/features/src/acp/features/SessionRepository.test.ts` | 5 | Provider and compatibility fixtures |
| `ui/packages/features/src/acp/features/refreshACPNavState.test.ts` | 1 | Provider and compatibility fixtures |
| `ui/packages/features/src/acp/features/session/handoffContext.test.ts` | 1 | Provider and compatibility fixtures |
| `ui/packages/features/src/acp/features/session/handoffContext.ts` | 3 | Saved transcript markers |
| `ui/packages/features/src/acp/features/session/handoffHistory.test.ts` | 3 | Provider and compatibility fixtures |
| `ui/packages/features/src/acp/features/session/hostContext.test.ts` | 3 | Compatibility regression fixtures, Provider and compatibility fixtures |
| `ui/packages/features/src/acp/features/session/hostContext.ts` | 4 | Saved transcript markers |
| `ui/packages/features/src/acp/localAgentIcon.test.ts` | 3 | Provider and compatibility fixtures |
| `ui/packages/features/src/acp/navTypes.test.ts` | 2 | Provider and compatibility fixtures |
| `ui/packages/features/src/acp/owned/agentServices.test.ts` | 59 | Provider and compatibility fixtures |
| `ui/packages/features/src/acp/owned/poolCompaction.test.ts` | 4 | Provider and compatibility fixtures |
| `ui/packages/features/src/acp/owned/sessionProjection.svelte.ts` | 3 | Poolside protocol extensions |
| `ui/packages/features/src/acp/owned/viewportPreview.ts` | 2 | Persisted browser state and markup |
| `ui/packages/features/src/acp/wireACPSessionSync.test.ts` | 11 | Provider and compatibility fixtures |
| `ui/packages/helperapi/orval.config.ts` | 4 | Poolside protocol extensions |
| `ui/packages/lib/src/identity/index.test.ts` | 5 | Compatibility regression fixtures |
| `ui/packages/lib/src/identity/index.ts` | 4 | RPC and reserved metadata aliases |
| `ui/packages/lib/src/storage/index.test.ts` | 2 | Compatibility regression fixtures |
| `ui/packages/lib/src/storage/index.ts` | 2 | Persisted browser state and markup |
| `ui/packages/remote-client/src/deviceSession.ts` | 2 | Phone recovery cookies, headers and fragments |
| `ui/scripts/release-helper/src/runtime-assets.test.ts` | 3 | Compatibility regression fixtures |
