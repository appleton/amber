<script lang="ts">
  import { onDestroy, untrack, type Snippet } from "svelte";
  import {
    ACP_CHAT_WORKSPACE_PATH,
    createACPChatWorkingDirectory,
    DesktopSplitsCache,
    DESKTOP_SPLITS_CACHE_LIMIT,
    getHostScope,
    getACPWorktreeRepo,
    getCurrentAssistantTerminalRepo,
    terminalIdsForDesktopSplitsEntry,
    extractErrorMessage,
    type FederatedWorkspaces,
    type FederatedConversationTarget,
  } from "@camber/features/acp";
  import { getHostRuntime } from "./runtime/hostConnection";
  import { DesktopRuntime, type DesktopWorkspaceTarget } from "./runtime/DesktopRuntime.svelte";
  let {
    target,
    children,
    ready,
    shell,
    model,
    draft,
    onDraftReady,
    onNavigate,
    caches,
    views,
  }: {
    target?: DesktopWorkspaceTarget;
    children: Snippet<[DesktopRuntime, DesktopSplitsCache]>;
    shell: DesktopRuntime;
    ready: boolean;
    model: FederatedWorkspaces;
    draft?: { id: string; target: FederatedConversationTarget };
    onDraftReady: (id: string | undefined) => void;
    onNavigate: (id: string | null, path: string) => void;
    views: Map<string, DesktopRuntime>;
    caches: Map<string, DesktopSplitsCache>;
  } = $props();
  const core = getHostRuntime();
  const host = getHostScope();
  const { hostId } = host;
  const { acpRepo, acpProjectRepo, acpConversationRepo } = core;
  const runtime = {
    refreshAgents: () => core.acpAgentServers.refresh({ background: true }),
    host,
    acpRepo,
    acpProjectRepo,
    acpConversationRepo,
    acpWorktreeRepo: getACPWorktreeRepo(),
  };
  const desktop = new DesktopRuntime(core);
  desktop.initialize();
  const terminals = getCurrentAssistantTerminalRepo();
  const cache = new DesktopSplitsCache({
    maxEntries: DESKTOP_SPLITS_CACHE_LIMIT,
    onEvictEntry(entry) {
      for (const id of terminalIdsForDesktopSplitsEntry(entry))
        void terminals.deleteTab(id).catch(console.error);
    },
  });
  desktop.splitsCache = cache;
  onDestroy(() => cache.disposeAll());
  $effect(() => {
    const federation = model;
    const entries = caches;
    const controllers = views;
    controllers.set(hostId, desktop);
    entries.set(hostId, cache);
    federation.runtimes.set(hostId, runtime);
    return () => {
      controllers.delete(hostId);
      entries.delete(hostId);
      federation.runtimes.delete(hostId);
    };
  });
  // Coalesce bursts of helper notifications. Polling still covers missed events.
  $effect(() => {
    const revision = core.overviewRevision;
    const projects = acpProjectRepo.refreshState;
    const conversations = acpConversationRepo.refreshState;
    if (
      revision === undefined &&
      projects.status !== "success" &&
      conversations.status !== "success"
    )
      return;
    const timer = setTimeout(() => void model.refreshCatalog(hostId, { force: true }), 150);
    return () => clearTimeout(timer);
  });

  let delivered: DesktopWorkspaceTarget | undefined;
  $effect(() => {
    const next = target;
    if (!next || next === delivered) return;
    const projects = acpProjectRepo.refreshState.status;
    const conversations = acpConversationRepo.refreshState.status;
    const failed = projects === "failure" || conversations === "failure";
    if (!failed && (projects !== "success" || conversations !== "success")) return;
    delivered = next;
    // deliverWorkspaceTarget acknowledges both success and failure to the shell.
    untrack(
      () =>
        void desktop.deliverWorkspaceTarget(next, failed, () => target === next).catch(() => {}),
    );
  });

  const draftId = $derived(draft?.id);
  const chat = $derived(!!draft?.target.chat);
  const path = $derived(
    draft?.target.workspace?.host.id === hostId ? draft.target.workspace.project.path : undefined,
  );
  const configured = $derived(
    core.acpAgentServers.state.status === "success" && acpRepo.agents.agentServerNames.length > 0,
  );
  $effect(() => {
    const id = draftId;
    const cwd = path;
    const isChat = chat;
    if (!id || !configured) return;
    let cancelled = false;
    untrack(() => {
      const prepare = async () => {
        const existing = acpRepo.getSessionByConversationId(id);
        const root =
          cwd ??
          (existing?.isChat ? existing.pendingCwd : undefined) ??
          (await createACPChatWorkingDirectory(id, host.api.camberAcpNavCreateChat));
        if (cancelled) return;
        const session =
          existing?.pendingCwd === root && !!existing.isChat === isChat
            ? existing
            : acpRepo.createSession(
                root,
                existing?.agentServer ?? acpRepo.agents.defaultAgentServer,
                id,
                { isChat },
              );
        core.activeConversationId = session.conversationId;
        onDraftReady(id);
        session.requestPromptFocus();
      };
      void prepare().catch((error) => {
        if (!cancelled)
          shell.workspaceTargetError = extractErrorMessage(
            error,
            "Could not prepare the destination.",
          );
      });
    });
    return () => {
      cancelled = true;
      onDraftReady(undefined);
    };
  });
  $effect(() => {
    if (!ready) return;
    const owner = shell;
    owner.hostedWorkspace = desktop;
    return () => {
      if (owner.hostedWorkspace === desktop) owner.hostedWorkspace = undefined;
    };
  });
  $effect(() => {
    if (!ready || draftId) return;
    const id = desktop.activeConversationId;
    const session = desktop.activeSession;
    if (id && !session) return;
    const cwd = session?.isChat ? ACP_CHAT_WORKSPACE_PATH : session?.cwd;
    if (cwd || !id) untrack(() => onNavigate(id, cwd ?? ""));
  });
</script>

{#if ready}
  {@render children(desktop, cache)}
{/if}
