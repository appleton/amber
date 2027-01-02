<script lang="ts">
  import { untrack } from "svelte";
  import type { ContentBlock } from "@agentclientprotocol/sdk";
  import Icon from "@camber/components/icon";
  import { Spinner } from "@camber/components/spinner";
  import { getACPAgentRegistryRepo } from "../../features/AgentRegistryRepository.svelte";
  import { getACPContext } from "../../features/SessionRepository.svelte";
  import { setACPChatSessionScope } from "../../features/ChatSessionScope.svelte";
  import {
    subagentStatusIsRunning,
    subagentStatusLabel,
    type CodexSubagentEntry,
    type SubagentTranscriptIndex,
  } from "../../subagents";
  import type { ToolCall, TranscriptUpdate } from "../../types";
  import {
    codexHistoryUpdates,
    codexTranscript,
    readCodexHistory,
    type CodexHistory,
  } from "./codexHistory";
  import {
    getOptionalSubagentTranscriptNavigation,
    setSubagentTranscriptNavigation,
  } from "./subagentTranscriptNavigation";
  import { codexFollowUpMessages } from "../../subagentFollowUp";
  import SubagentFollowUp from "./SubagentFollowUp.svelte";
  import { getHostScope } from "../../hostScope";
  import { toolActivityFrom } from "../SessionEventsState.svelte";
  import SessionEventsRenderer from "../SessionEventsRenderer.svelte";
  import RegistryAgentIcon from "../RegistryAgentIcon.svelte";
  import UserMessageBubble from "../ui/UserMessageBubble.svelte";
  import { agentPickerIconProps, agentPickerIconUrl } from "./menus/config/agentConfig";

  interface Props {
    active?: boolean;
    conversationId: string;
    subagentKey: string;
    parentThreadId?: string;
    onParentIndex?: (index: SubagentTranscriptIndex | undefined) => void;
  }

  let {
    conversationId,
    subagentKey,
    parentThreadId,
    onParentIndex,
    active = true,
  }: Props = $props();
  const { api, appState } = getHostScope();
  const acp = getACPContext();
  const chatSession = setACPChatSessionScope(acp, () => conversationId);
  const registry = getACPAgentRegistryRepo();

  // A grandchild's delegation and status are recorded in the immediate
  // parent's history. Only the thread ID is kept in the tab layout.
  const parentKey = $derived(parentThreadId && "codex:" + parentThreadId);
  const parentRunning = $derived(
    !!parentKey &&
      subagentStatusIsRunning(chatSession.subagents.referenceForKey(parentKey)?.status),
  );
  const rootBusy = $derived(
    !!parentKey &&
      (chatSession.isPrompting || chatSession.isSending || chatSession.isRemoteWorking),
  );
  const parentActivity = $derived(
    parentKey && chatSession.subagents.codexEntries(parentKey).at(-1)?.event.toolCallId,
  );
  let refreshRequest = $state(0);
  const parentHistory = watchHistory(() => parentThreadId, true);
  const parent = $derived.by(() => {
    const updates = parentHistory.updates;
    if (updates) return codexTranscript(updates, agentServer, parentRunning || rootBusy);
  });
  $effect(() => {
    const publish = onParentIndex;
    if (!parent || !publish) return;
    publish(parent.index);
    return () => publish(undefined);
  });
  const source = $derived(parent?.index ?? chatSession.subagents);
  const sourceEvents = $derived(parent?.events ?? chatSession.events);
  let reference = $derived(source.referenceForKey(subagentKey));
  let claudeEvents = $derived(chatSession.subagents.claudeEvents(subagentKey));
  let codexEntries = $derived(source.codexEntries(subagentKey));
  const lastActivity = $derived(codexEntries.at(-1)?.event.toolCallId);
  const directActivity = $derived(
    parentThreadId && chatSession.subagents.codexEntries(subagentKey).at(-1)?.event.toolCallId,
  );
  let running = $derived(
    subagentStatusIsRunning(reference?.status) ||
      (!!parentThreadId &&
        subagentStatusIsRunning(chatSession.subagents.referenceForKey(subagentKey)?.status)),
  );
  const codexThread = $derived(subagentKey.startsWith("codex:") ? subagentKey.slice(6) : undefined);
  const childHistory = watchHistory(() => codexThread, false);
  const historyKey = $derived(JSON.stringify([conversationId, subagentKey]));
  const childTranscript = $derived.by(() => {
    const updates = childHistory.updates;
    if (!updates) return;
    const replies = reference && codexFollowUpMessages(reference, codexEntries, sourceEvents);
    // The root may send input directly to a grandchild. Match confirmations
    // within each history separately since their event offsets are unrelated.
    if (parentThreadId && reference && replies) {
      const direct = codexFollowUpMessages(
        reference,
        chatSession.subagents.codexEntries(subagentKey),
        chatSession.events,
      );
      for (const [turn, text] of direct) replies.set(turn, text);
    }
    return codexTranscript(updates, agentServer, running, replies);
  });
  const codexEvents = $derived(childTranscript?.events);
  // Child histories have their own tool IDs and delegations. Keep navigation
  // anchored to the root conversation while resolving rows in this transcript.
  const navigation = getOptionalSubagentTranscriptNavigation();
  if (navigation)
    setSubagentTranscriptNavigation({
      open: (child, id) => navigation.open(child, id, codexThread),
      index: () => childTranscript?.index,
    });
  const initialInput = $derived(codexEvents?.[0]?.eventKind === "user_message");
  let scrollElement = $state<HTMLElement>();

  // Only open a provider when selected. Once a nested tab has been viewed,
  // keep tracking its parent through root activity for the background badge.
  function watchHistory(thread: () => string | undefined, isParent: boolean) {
    let history = $state.raw<{ key: string; pages: CodexHistory; updates: TranscriptUpdate[] }>();
    let failedKey = $state<string>();
    let visited: string | undefined;
    const watchKey = $derived(JSON.stringify([conversationId, thread()]));
    $effect(() => {
      const threadId = thread();
      if (!threadId) return;
      const key = watchKey;
      if (active) visited = key;
      else if (!isParent || visited !== key) return;
      const params = { conversationId, threadId };
      // An idle child may be resumed, or start and finish between renders.
      void refreshRequest;
      void parentActivity;
      if (!isParent) {
        void lastActivity;
        void directActivity;
      }
      // Observe each transition, including a final read when any source settles.
      const refresh = [running, parentRunning, rootBusy].some(Boolean);
      let disposed = false;
      let failures = 0;
      let timer: ReturnType<typeof setTimeout>;
      async function read(poll = false) {
        let nextPoll = true;
        try {
          const previous = untrack(() => (history?.key === key ? history.pages : undefined));
          const pages = await readCodexHistory(
            (cursor, knownRevision) =>
              api.camberConversationReadSubagent({
                ...params,
                ...(cursor && { cursor }),
                ...(knownRevision && { knownRevision }),
              }),
            previous,
            poll,
            () => disposed,
          );
          if (disposed) return;
          if (pages && pages !== previous)
            history = { key, pages, updates: [...codexHistoryUpdates(pages)] };
          failedKey = undefined;
          failures = 0;
        } catch {
          // Keep the last good snapshot. Revalidate the chain after a stale
          // cursor or transient failure, even when no activity is known yet.
          if (disposed) return;
          nextPoll = false;
          failures++;
          if (failures >= 3) {
            failedKey = key;
            return;
          }
        }
        if (failures || refresh)
          timer = setTimeout(() => void read(nextPoll), failures ? failures * 1000 : 5000);
      }
      void read();
      return () => {
        disposed = true;
        clearTimeout(timer);
      };
    });
    return {
      get updates() {
        return history?.key === watchKey ? history.updates : undefined;
      },
      get failed() {
        return failedKey === watchKey;
      },
    };
  }
  let sourceTool = $derived.by<ToolCall | undefined>(() => {
    const sourceToolCallId = reference?.sourceToolCallId;
    if (!sourceToolCallId) return undefined;
    const event = sourceEvents.find(
      (candidate) =>
        candidate.eventKind === "tool_call" && candidate.toolCallId === sourceToolCallId,
    );
    return event?.eventKind === "tool_call" ? event : undefined;
  });
  let fallbackResult = $derived(resultText(sourceTool));
  let agentServer = $derived(chatSession.sessionAgentServer ?? chatSession.activeAgentServer);
  let agentIconUrl = $derived(agentPickerIconUrl(registry, agentServer));
  let agentIconProps = $derived(agentPickerIconProps(registry, agentServer));

  function resultText(tool: ToolCall | undefined): string | undefined {
    if (!tool) return undefined;
    if (typeof tool.rawOutput === "string" && tool.rawOutput.trim() !== "") return tool.rawOutput;
    if (tool.rawOutput && typeof tool.rawOutput === "object") {
      const output = tool.rawOutput as Record<string, unknown>;
      for (const key of ["result", "message", "text", "content"]) {
        if (typeof output[key] === "string" && output[key].trim() !== "") {
          return output[key];
        }
      }
    }
    return undefined;
  }

  function delegatedTaskContent(prompt: string): ContentBlock[] {
    return [{ type: "text", text: prompt }];
  }

  function codexEntryLabel(entry: CodexSubagentEntry): string {
    if (entry.activity === "started") return "Started";
    if (entry.activity === "interacted") return "Received input";
    if (entry.activity === "completed") return "Completed";
    if (entry.activity === "interrupted") return "Interrupted";
    if (entry.action === "spawnAgent") return "Delegated task";
    if (entry.action === "sendInput") return "Sent input";
    if (entry.action === "resumeAgent") return "Resumed";
    if (entry.action === "wait") return "Checked status";
    if (entry.action === "closeAgent") return "Closed";
    return entry.event.title || "Activity";
  }
  // An interaction or completion can be loaded before the original spawn.
  const missingDelegation = $derived(
    !reference ||
      (codexThread &&
        !reference.prompt &&
        !initialInput &&
        !codexEntries.some(
          (entry) => entry.action === "spawnAgent" || entry.activity === "started",
        )),
  );
  const canRecover = $derived(
    !parentThreadId &&
      (chatSession.isPreparingSessionOptions ||
        chatSession.loadingOlder ||
        acp.getSessionByConversationId(conversationId)?.hasOlder),
  );
</script>

{#snippet recoverReference()}
  {#if chatSession.isPreparingSessionOptions || chatSession.loadingOlder}
    <p class="text-psx-foreground-secondary text-sm">Loading subagent history…</p>
  {:else}
    <button
      type="button"
      class="text-psx-link cursor-default text-sm"
      onclick={() => chatSession.loadOlder()}
    >
      Load earlier history to find this subagent
    </button>
  {/if}
{/snippet}

<div class="bg-psx-background text-psx-foreground flex h-full min-w-0 flex-col">
  {#if parentHistory.failed || childHistory.failed}
    <button
      type="button"
      class="text-psx-link mx-auto p-3 text-sm"
      onclick={() => refreshRequest++}
    >
      Retry loading subagent history
    </button>
  {/if}
  {#if codexThread && !codexEvents && !childHistory.failed}
    <p class="text-psx-foreground-secondary mx-auto p-5 text-sm" role="status">
      Loading subagent history…
    </p>
  {:else if codexEvents?.length}
    <div class="min-h-0 flex-1 overflow-y-auto" bind:this={scrollElement}>
      <main
        data-chat-transcript-content
        class="relative mx-auto flex w-full max-w-3xl flex-col gap-2.5 px-4 py-10"
      >
        {#if missingDelegation && canRecover}
          {@render recoverReference()}
        {/if}
        {#if reference?.prompt && !initialInput}
          <UserMessageBubble content={delegatedTaskContent(reference.prompt)} />
        {/if}
        {#if scrollElement}
          <SessionEventsRenderer
            events={codexEvents}
            isPrompting={running}
            toolActivity={toolActivityFrom($appState)}
            {scrollElement}
          />
        {/if}
      </main>
    </div>
  {:else}
    <header class="border-psx-border flex shrink-0 items-center gap-3 border-b px-4 py-3">
      <span class="text-psx-icon flex h-8 w-8 shrink-0 items-center justify-center rounded-lg">
        <RegistryAgentIcon
          iconUrl={agentIconUrl}
          size={18}
          {...agentIconProps}
          class={agentIconProps.class}
        />
      </span>
      <div class="min-w-0 flex-1">
        <h1 class="truncate text-sm font-medium">{reference?.title ?? "Subagent transcript"}</h1>
        {#if reference}
          <div class="text-psx-foreground-tertiary flex items-center gap-2 text-xs">
            <span>{reference.provider === "claude" ? "Claude subagent" : "Codex subagent"}</span>
            <span aria-hidden="true">·</span>
            <span>{subagentStatusLabel(reference.status)}</span>
          </div>
        {/if}
      </div>
    </header>

    <div class="min-h-0 flex-1 overflow-y-auto">
      <main class="mx-auto flex w-full max-w-3xl flex-col gap-4 px-5 py-5">
        {#if missingDelegation && canRecover}
          {@render recoverReference()}
        {/if}
        {#if !reference && !canRecover}
          <div class="border-psx-border bg-psx-editor-background rounded-xl border px-4 py-3">
            <div class="text-sm font-medium">Transcript unavailable</div>
            <p class="text-psx-foreground-secondary mt-1 text-sm">
              This subagent could not be found in the restored conversation history.
            </p>
          </div>
        {:else if reference}
          {#if reference.prompt}
            <section aria-label="Delegated task" class="flex flex-col items-end gap-1">
              <div class="text-psx-foreground-tertiary text-[11px] font-medium uppercase">
                Delegated task
              </div>
              <UserMessageBubble content={delegatedTaskContent(reference.prompt)} />
            </section>
          {/if}

          {#if reference.model || reference.reasoningEffort}
            <div class="text-psx-foreground-tertiary flex flex-wrap gap-2 text-xs">
              {#if reference.model}<span class="bg-psx-editor-background rounded px-1.5 py-0.5"
                  >{reference.model}</span
                >{/if}
              {#if reference.reasoningEffort}<span
                  class="bg-psx-editor-background rounded px-1.5 py-0.5"
                  >{reference.reasoningEffort} reasoning</span
                >{/if}
            </div>
          {/if}

          {#if reference.provider === "claude"}
            {#if claudeEvents.length > 0}
              <SessionEventsRenderer
                events={claudeEvents}
                isPrompting={running}
                toolActivity="detailed"
              />
            {:else if fallbackResult}
              <div class="whitespace-pre-wrap text-sm">{fallbackResult}</div>
            {:else if running}
              <div class="text-psx-foreground-tertiary flex items-center gap-2 text-sm">
                <Spinner size={14} aria-hidden />
                <span>Waiting for subagent output…</span>
              </div>
            {:else}
              <div class="text-psx-foreground-tertiary text-sm">
                No transcript output was provided by the agent.
              </div>
            {/if}
          {:else}
            <p class="text-psx-foreground-tertiary text-xs">
              The full transcript is unavailable. Showing activity recorded by the parent
              conversation.
            </p>
            <ol class="flex flex-col gap-2" aria-label="Subagent activity">
              {#each codexEntries as entry (`${entry.event.toolCallId}:${entry.index}`)}
                <li
                  class="border-psx-border bg-psx-editor-background rounded-lg border px-3 py-2.5"
                >
                  <div class="flex items-center gap-2 text-xs">
                    <Icon name="thread" size={14} aria-hidden="true" />
                    <span class="font-medium">{codexEntryLabel(entry)}</span>
                    {#if entry.status}
                      <span class="text-psx-foreground-tertiary ml-auto"
                        >{subagentStatusLabel(entry.status)}</span
                      >
                    {/if}
                  </div>
                  {#if entry.message}
                    <div class="mt-2 whitespace-pre-wrap text-sm">{entry.message}</div>
                  {/if}
                </li>
              {/each}
            </ol>
            {#if codexEntries.length === 0}
              <div class="text-psx-foreground-tertiary text-sm">
                No subagent activity is available.
              </div>
            {/if}
          {/if}
        {/if}
      </main>
    </div>
  {/if}
  {#if reference && reference.provider !== "pool" && !chatSession.isReadOnly}
    {#key historyKey}
      <SubagentFollowUp
        onAccepted={() => refreshRequest++}
        child={reference}
        missingPrompt={!reference.prompt && !initialInput}
      />
    {/key}
  {/if}
</div>
