<script module lang="ts">
  const draftPrompts = new Map<string, string>();
</script>

<script lang="ts">
  import type { Annotations } from "./annotations/createAnnotations.svelte";
  import AnnotationChipInserter from "./annotations/AnnotationChipInserter.svelte";
  import { getPaneContext } from "./PaneProvider.svelte";
  import type { ContentBlock } from "@agentclientprotocol/sdk";
  import { InfoMessageType } from "@camber/rpc";
  import Icon from "@camber/components/icon";
  import * as Prompt from "@camber/components/prompt";
  import {
    flushSync,
    onDestroy,
    onMount,
    untrack,
    type ComponentProps,
    type Snippet,
  } from "svelte";
  import { getOptionalACPConnectionPoolContext } from "../../connectionPoolContext";
  import { getACPChatSessionScope } from "../../features/ChatSessionScope.svelte";
  import { getACPConversationRepo } from "../../features/ConversationRepository.svelte";
  import { getACPAgentRegistryRepo } from "../../features/AgentRegistryRepository.svelte";
  import { resolveSessionCwd } from "../../hostAdapter";
  import { nativeProvider } from "../../nativeProviders";
  import { DEFAULT_AGENT_SERVER } from "../../agentServers";
  import { enableClaudeSessionFeatures } from "../../claudePromptSuggestions";
  import { agentName as getAgentName, isClaudeAgent } from "./menus/config/agentConfig";
  import CommandMenu from "./menus/command/CommandMenu.svelte";
  import SkillsMenu from "./menus/command/SkillsMenu.svelte";
  import ConfigValueMenus from "./menus/config/ConfigValueMenus.svelte";
  import PromptConfigControls from "./menus/config/PromptConfigControls.svelte";
  import PlanModeIndicator from "./PlanModeIndicator.svelte";
  import GoalIndicator from "./GoalIndicator.svelte";
  import QuotaUsageButton from "./QuotaUsageButton.svelte";
  import PromptModeControl from "./menus/config/PromptModeControl.svelte";
  import {
    AcpSlashCommand,
    bareSlashCommand,
    legacyDeleteWorktree,
    isSlashCommandOnlyPrompt,
  } from "./menus/command/commands";
  import {
    AGENT_CONFIG_OPTION_ID,
    AGENT_CONFIG_OPTION_LABEL,
    acpMenus,
    configMenuValue,
  } from "./menus/menus";
  import { saveACPConversationDump } from "../../dumpACPConversation";
  import { menus } from "../../prompt/menus/menus";
  import FilesMenu from "../../prompt/menus/files/FilesMenu.svelte";
  import SymbolsMenu from "../../prompt/menus/symbols/SymbolsMenu.svelte";
  import WebsitesMenu from "../../prompt/menus/websites/WebsitesMenu.svelte";
  import SecretsMenu from "../../prompt/menus/secrets/SecretsMenu.svelte";
  import SecretEditMenu from "../../prompt/menus/secrets/SecretEditMenu.svelte";
  import DesktopFilePromptChipInserter from "./DesktopFilePromptChipInserter.svelte";
  import PastedAttachments from "./PastedAttachments.svelte";
  import DictationWaveform from "./speech/DictationWaveform.svelte";
  import SpeechButton from "./speech/SpeechButton.svelte";
  import { createDictation } from "./speech/createDictation.svelte";
  import { buildACPPromptContent } from "./promptContent";
  import { normalizeDumpEntries } from "../../debugDump";
  import { scopeTrajectoryToConversation } from "../../trajectory";
  import { setPromptContextRepo } from "../../../context";
  import { getInstalledSkills } from "./menus/command/InstalledSkillsRepository.svelte";
  import { showDesktopContextMenu } from "./desktopContextMenu";
  import {
    buildPromptSubmitContextMenuItems,
    performPromptSubmitContextMenuAction,
    supportsNativePromptSubmitContextMenu,
  } from "./promptSubmitContextMenu";
  import { getKeybindingService, withShortcut } from "../../../keybindings";
  import ActivePromptSubmit from "./ActivePromptSubmit.svelte";
  import { getConversationActions } from "../../conversationActions.svelte";
  import { isSkillCommand } from "./menus/command/serverCommands";

  import type { FirstPromptSubmission } from "../hosts/firstPromptRouter";
  import { extractErrorMessage } from "../../errors";
  import { getHostScope } from "../../hostScope";

  const host = getHostScope();
  const { appState, rpc, api } = host;
  const installedSkills = getInstalledSkills(api);

  const pane = getPaneContext();
  const shortcutsActive = $derived(pane.shortcutsActive);

  interface Props extends ComponentProps<typeof Prompt.Root> {
    annotations?: Annotations;
    previewingSubmission?: boolean;
    onRouteFirstSubmit?: (submission: FirstPromptSubmission) => Promise<void | false>;
    persistDraftOnInput?: boolean;
    fileContextAvailable?: boolean;
    remoteAgent?: { id?: string; name?: string };
    onConfigureAgents?: () => void;
    onInterrupt?: () => void;
    onNewConversation?: () => void | Promise<void>;
    onSubmit?: (value: string) => void;
    submitDisabled?: boolean;
    disabled?: boolean;
    draftKey?: string | null;
    promptBanners?: Snippet;
    promptCommandItems?: Snippet;
    promptMenus?: Snippet;
    footerLeading?: Snippet;
    desktopFilePromptChipTarget?: boolean;
    showConfigControls?: boolean;
    /** Focus the editor once it mounts (e.g. a freshly opened conversation). */
    autofocus?: boolean;
  }

  let {
    annotations,
    previewingSubmission = false,
    onRouteFirstSubmit,
    persistDraftOnInput = !onRouteFirstSubmit,
    fileContextAvailable = true,
    remoteAgent,
    onConfigureAgents,
    onInterrupt,
    onNewConversation,
    onSubmit,
    submitDisabled = false,
    disabled = false,
    draftKey = null,
    promptBanners,
    promptCommandItems,
    promptMenus,
    footerLeading,
    desktopFilePromptChipTarget = true,
    showConfigControls = true,
    autofocus = false,
    ...rest
  }: Props = $props();

  // The editor mounts with this component (child-first), so it is ready by the
  // time this runs. iOS only reliably raises the keyboard from within a user
  // gesture, so on a phone this focuses the field but may not open the keyboard
  // until the field is tapped.
  onMount(() => {
    if (autofocus) prompt?.focus();
    void installedSkills.refresh();
  });

  const acpConnectionPool = getOptionalACPConnectionPoolContext();
  const chatSession = getACPChatSessionScope();
  const conversations = getACPConversationRepo();
  const contextRepo = setPromptContextRepo();
  const registry = getACPAgentRegistryRepo();
  const keybindings = getKeybindingService();
  const isTurnActive = $derived(chatSession.isPrompting || chatSession.isRemoteWorking);
  const steerWithEnter = $derived(
    chatSession.canSteerPrompt && $appState.environment.desktopSteerWithEnter === true,
  );
  const currentAgentServer = $derived(
    chatSession.sessionAgentServer ?? chatSession.activeAgentServer ?? DEFAULT_AGENT_SERVER,
  );
  const currentAgentName = $derived(
    getAgentName(registry, currentAgentServer, $appState.userSettings.acpAgentServers),
  );
  let routing = $state(false);
  let routeError = $state<{ key: typeof draftKey; message: string }>();
  const resolvedDisabled = $derived(disabled || routing);
  const resolvedSubmitDisabled = $derived(
    Boolean(
      routing ||
        annotations?.draft.sending ||
        submitDisabled ||
        (remoteAgent
          ? !remoteAgent.id || !onRouteFirstSubmit
          : chatSession.isSessionSetupPending) ||
        (isTurnActive && !chatSession.canEnqueuePrompt),
    ),
  );
  let prompt: Prompt.Root;
  let pastedAttachments = $state<PastedAttachments>();
  let activeSessionCwd = $derived(
    chatSession.sessionInfo?.cwd || chatSession.pendingSessionCwd || resolveSessionCwd($appState),
  );
  let promptValue = $state("");
  const mediaSummary = $derived(pastedAttachments?.mediaSummary() ?? "");
  const annotated = $derived(!!annotations?.draft.items.length);
  let hasPromptContent = $derived(annotated || promptValue.trim().length > 0 || !!mediaSummary);
  // The phone composer is a single-line pill (see mobile-remote app.css): the
  // field fills the row and the footer shrinks to the compose actions, leaving
  // no room for config controls there. They move to a slim accessory strip
  // above the pill instead.
  const isMobile = $derived($appState.environment.assistantHost === "mobile");
  const isDesktop = $derived($appState.environment.assistantHost === "desktop");

  $effect(() => {
    if (!shortcutsActive || !isTurnActive || !onInterrupt) return;
    return keybindings?.register("interrupt", onInterrupt);
  });

  // Progressive overflow handling for the footer: when the leading (slash/mode)
  // and trailing (config + actions) clusters would collide, the consolidated
  // config trigger is hidden until they fit. Measured against actual geometry
  // rather than width breakpoints, so it adapts to any agent/model label length.
  // Mobile is exempt: its config controls live in the accessory strip.
  let leadingClusterEl = $state<HTMLElement>();
  let trailingClusterEl = $state<HTMLElement>();
  let configHiddenCount = $state(0);
  const MAX_CONFIG_HIDDEN = 1;
  const CLUSTER_MIN_GAP = 12;
  const DRAFT_SIDEBAR_PREVIEW_DEBOUNCE_MS = 1000;
  let submittedDraftId: string | null = null;
  let draftSidebarPreviewTimer: ReturnType<typeof setTimeout> | undefined;
  let pendingDraftSidebarPreview:
    | {
        conversationId: string;
        value: string;
        updateTitle: boolean;
      }
    | undefined;

  function clustersOverlap(): boolean {
    if (!leadingClusterEl || !trailingClusterEl) return false;
    const leadingRight = leadingClusterEl.getBoundingClientRect().right;
    const trailingLeft = trailingClusterEl.getBoundingClientRect().left;
    return leadingRight + CLUSTER_MIN_GAP > trailingLeft;
  }

  function reflowFooter(): void {
    if (!leadingClusterEl || !trailingClusterEl) return;
    // Hide controls while the clusters would collide.
    while (configHiddenCount < MAX_CONFIG_HIDDEN && clustersOverlap()) {
      configHiddenCount += 1;
      flushSync();
    }
    // Reveal controls again while the next one still fits.
    while (configHiddenCount > 0) {
      configHiddenCount -= 1;
      flushSync();
      if (clustersOverlap()) {
        configHiddenCount += 1;
        flushSync();
        break;
      }
    }
  }

  $effect(() => {
    if (isMobile) return;
    const footer = leadingClusterEl?.parentElement;
    if (!footer) return;
    const observer = new ResizeObserver(() => reflowFooter());
    observer.observe(footer);
    return () => observer.disconnect();
  });

  // Re-fit when the control set or label widths change (agent/model/mode names,
  // the agent dropdown appearing on send) without a footer resize.
  $effect(() => {
    if (isMobile) return;
    void chatSession.configOptions;
    void chatSession.canChangeAgent;
    void currentAgentName;
    const frame = requestAnimationFrame(() => reflowFooter());
    return () => cancelAnimationFrame(frame);
  });

  $effect(() => {
    return annotations?.register({
      get writable() {
        return !resolvedDisabled && !previewingSubmission;
      },
      get canSend() {
        return !resolvedSubmitDisabled;
      },
      get action() {
        return isTurnActive ? (steerWithEnter ? "Steer" : "Queue") : "Send";
      },
      submit: () => prompt.submit(),
    });
  });
  async function sendPrompt(value: string, { sendNow = false } = {}): Promise<void> {
    if (resolvedSubmitDisabled) return;
    // The transcript renders the content blocks. Use attachment names only
    // as the conversation summary when there is no typed text.
    const content = promptContent(value);
    if (!value.trim()) value = mediaSummary;
    clearDraftSidebarPreview();
    submittedDraftId = chatSession.pendingConversationId;
    const conversationId = submittedDraftId ?? chatSession.conversationId;
    if (conversationId) {
      // Projects preview the first prompt, Chats the latest. A quick paste-and-send
      // can beat the debounced preview, so use the final text on submission.
      if (submittedDraftId || chatSession.isChat) {
        conversations.setDraftTitle(conversationId, value);
      }
      conversations.setDraftPromptPresence(conversationId, false);
    }
    contextRepo.reset();
    pastedAttachments?.clear();
    onSubmit?.(value);
    await dispatchPrompt(value, content, sendNow);
  }

  // Existing sessions return null even after accepting a prompt. The session
  // signals when its echo and retry path take ownership of the prepared content.
  async function dispatchPrompt(
    value: string,
    content: ContentBlock[],
    sendNow: boolean,
    onHandoff?: () => void,
  ) {
    if (isTurnActive) {
      if (sendNow && chatSession.canSteerPrompt) {
        const outcome = await chatSession.steerPrompt(value, content);
        if (outcome !== null && outcome !== "failed") onHandoff?.();
        return;
      }
      chatSession.enqueuePrompt({ text: value, content, cwd: activeSessionCwd });
      onHandoff?.();
      if (sendNow) onInterrupt?.();
      return;
    }
    const meta = isClaudeAgent(registry, currentAgentServer)
      ? enableClaudeSessionFeatures()
      : undefined;
    const args = [value, undefined, meta, activeSessionCwd, content] as const;
    if (!onHandoff) {
      await chatSession.send(...args);
      return;
    }
    const created = await chatSession.send(...args, onHandoff);
    if (created) onHandoff();
  }

  function submitValue(value: string, sendNow: boolean) {
    if (routing || resolvedSubmitDisabled) return false;
    const annotationDraft = annotations?.draft.items.length ? annotations.draft : undefined;
    const typed = promptValue;
    // The value becomes the title. The content blocks carry the annotations.
    const text = annotationDraft ? annotationDraft.format(value) : value;
    if (annotationDraft) value = annotationDraft.summary(value);
    else if (!remoteAgent && handleTypedLocalCommand(value)) return;
    if (onRouteFirstSubmit) {
      if (chatSession.hasSession || isTurnActive) {
        routeError = {
          key: draftKey,
          message: "The draft changed before the prompt could be sent.",
        };
        return false;
      }
      const key = draftKey;
      const editor = prompt;
      const id = chatSession.pendingConversationId;
      const attachments = pastedAttachments;
      const submission: FirstPromptSubmission = {
        text: value.trim() ? value : mediaSummary,
        content: promptContent(text, { supportsEmbeddedContext: true, supportsImages: true }),
        ...(remoteAgent?.id
          ? { agentServer: remoteAgent.id, config: {} }
          : {
              agentServer: currentAgentServer,
              config: Object.fromEntries(
                chatSession.configOptions.map((option) => [option.id, option.currentValue]),
              ),
              mode: chatSession.draftModeId,
            }),
      };

      routing = true;
      routeError = undefined;
      const route = onRouteFirstSubmit;
      void (async () => {
        try {
          if (annotationDraft) {
            const routed = await annotationDraft.submit(async (acknowledge) => {
              if ((await route(submission)) === false) return false;
              acknowledge();
            });
            if (!routed) return;
          } else if ((await route(submission)) === false) return;
          if (key && (!annotationDraft || draftPrompts.get(key) === typed))
            draftPrompts.delete(key);
          if (pendingDraftSidebarPreview?.conversationId === id) clearDraftSidebarPreview();
          if (id) conversations.setDraftTitle(id, "");
          // The same tab may already have a live session when the host acknowledges the draft.
          if (
            (!annotationDraft || promptValue === typed) &&
            prompt === editor &&
            key === draftKey &&
            id === chatSession.conversationId
          ) {
            clearDraftSidebarPreview();
            editor.clear();
            contextRepo.reset();
            attachments?.clear();
            onSubmit?.(submission.text);
          }
        } catch (error) {
          routeError = { key, message: extractErrorMessage(error, "Could not send the prompt.") };
        } finally {
          routing = false;
        }
      })();
      return false;
    }
    if (annotationDraft) {
      const key = draftKey;
      const editor = prompt;
      const content = promptContent(text);
      const id = chatSession.conversationId;
      const clearMedia = pastedAttachments?.captureClear();
      const revision = editorRevision;
      routeError = undefined;
      void annotationDraft
        .submit(
          (acknowledge) => dispatchPrompt(value, content, sendNow, acknowledge),
          () => {
            if (key && draftPrompts.get(key) === typed) draftPrompts.delete(key);
            if (prompt !== editor || key !== draftKey || id !== chatSession.conversationId) return;
            clearDraftSidebarPreview();
            clearMedia?.();
            if (editorRevision === revision) {
              editor.clear();
              contextRepo.reset();
            }
            if (id && chatSession.isChat) conversations.setDraftTitle(id, value);
            if (id)
              conversations.setDraftPromptPresence(
                id,
                !!annotations?.draft.items.length || !!promptValue,
              );
            onSubmit?.(value);
          },
        )
        .catch((error) => {
          routeError = { key, message: extractErrorMessage(error, "Could not send the prompt.") };
        });
      return false;
    }
    void sendPrompt(value, { sendNow });
  }

  const submit = (value: string) => submitValue(value, steerWithEnter);
  const submitNow = (value: string) => submitValue(value, !steerWithEnter);

  function openPromptSubmitContextMenu(event: MouseEvent): void {
    if (!supportsNativePromptSubmitContextMenu($appState.environment)) return;
    event.preventDefault();
    event.stopPropagation();

    void showDesktopContextMenu(
      buildPromptSubmitContextMenuItems(chatSession.canSteerPrompt, steerWithEnter),
      {
        x: event.clientX,
        y: event.clientY,
      },
      { host: { appState, rpc } },
    ).then((actionId) =>
      performPromptSubmitContextMenuAction(actionId, {
        enqueue: () => (steerWithEnter ? prompt.submitNow() : prompt.submit()),
        sendNow: () => (steerWithEnter ? prompt.submit() : prompt.submitNow()),
      }),
    );
  }

  function handleCommand(command: AcpSlashCommand) {
    switch (command) {
      case AcpSlashCommand.new: {
        if (onNewConversation) {
          void onNewConversation();
          break;
        }
        const cwd = activeSessionCwd;
        chatSession.createSession(
          cwd,
          chatSession.activeAgentServer,
          chatSession.pendingConversationId,
        );
        break;
      }

      case AcpSlashCommand.dump: {
        void dumpActiveACPConversation();
        break;
      }

      case AcpSlashCommand.load: {
        void loadACPConversation();
        break;
      }

      case AcpSlashCommand.secrets: {
        pushPromptMenu(menus.secrets.value);
        break;
      }

      case AcpSlashCommand.plan: {
        void chatSession.togglePlanMode();
        break;
      }

      case AcpSlashCommand.archive: {
        archiveConversation();
        break;
      }

      case AcpSlashCommand.deleteWorkspace: {
        deleteConversationWorktree();
        break;
      }
    }
  }

  // Archive and worktree deletion switch away from this conversation, so they
  // run after the composer has cleared the command text; otherwise the clear
  // lands on the next conversation's draft and "/archive" lingers here.
  function archiveConversation(): boolean {
    const actions = getConversationActions();
    const conversationId = chatSession.conversationId;
    if (!actions || !conversationId || !actions.canArchive(conversationId)) return false;
    setTimeout(() => {
      if (!actions.archiveConversation(conversationId)) {
        rpc.showInfoMessage("This conversation can't be archived right now", InfoMessageType.error);
      }
    }, 0);
    return true;
  }

  function deleteConversationWorktree(): boolean {
    const actions = getConversationActions();
    const conversationId = chatSession.conversationId;
    const worktree = actions && conversationId ? actions.worktreeFor(conversationId) : null;
    if (!actions || !worktree) return false;
    setTimeout(() => actions.deleteWorktree(worktree.path), 0);
    return true;
  }

  function handleTypedLocalCommand(value: string): boolean {
    const command = slashCommandName(value);
    // Amber's conversation commands win over a same-named config option.
    if (
      command === AcpSlashCommand.archive ||
      command === AcpSlashCommand.deleteWorkspace ||
      command === legacyDeleteWorktree
    ) {
      if (bareSlashCommand(value) === command && handleConversationCommand(command)) return true;
    }
    if (command === AGENT_CONFIG_OPTION_LABEL) {
      return openAgentConfigMenu();
    }

    const matchingConfigOption = chatSession.configOptions.find((option) => option.id === command);

    if (matchingConfigOption) {
      if (matchingConfigOption.type === "boolean") {
        void chatSession.setBooleanConfigOption(
          matchingConfigOption.id,
          !matchingConfigOption.currentValue,
        );
        return true;
      }
      setTimeout(() => pushPromptMenu(configMenuValue(matchingConfigOption.id)), 0);
      return true;
    }

    switch (command) {
      case AcpSlashCommand.new:
        handleCommand(AcpSlashCommand.new);
        return true;
      case AcpSlashCommand.plan:
        handleCommand(AcpSlashCommand.plan);
        return true;
      case AcpSlashCommand.dump:
        handleCommand(AcpSlashCommand.dump);
        return true;
      case AcpSlashCommand.load:
        handleCommand(AcpSlashCommand.load);
        return true;
      case AcpSlashCommand.secrets:
        setTimeout(() => handleCommand(AcpSlashCommand.secrets), 0);
        return true;
      default:
        return false;
    }
  }

  // Where it doesn't apply, a bare /archive or /delete-workspace is still kept
  // from the agent unless the agent publishes that command itself: an agent
  // with shell access could act on "/delete-workspace" without Amber's
  // confirmation or conversation cleanup.
  function handleConversationCommand(command: string): boolean {
    const ran =
      command === AcpSlashCommand.archive ? archiveConversation() : deleteConversationWorktree();
    if (ran) return true;
    // A host without these actions (e.g. the chat-only panel) keeps sending
    // the text to the agent, as before the commands existed.
    if (!getConversationActions()) return false;
    // A same-named config option keeps its typed shortcut.
    if (chatSession.configOptions.some((option) => option.id === command)) return false;
    // Skills of the same name are invoked as $name, so they don't own it.
    if (
      chatSession.availableCommands.some(
        (agentCommand) => agentCommand.name === command && !isSkillCommand(agentCommand),
      )
    ) {
      return false;
    }
    rpc.showInfoMessage(`/${command} isn't available in this conversation`, InfoMessageType.info);
    return true;
  }

  function slashCommandName(value: string): string | null {
    const trimmed = value.trim();
    if (!trimmed.startsWith("/")) return null;
    return trimmed.slice(1).split(/\s+/, 1)[0] ?? null;
  }

  function openAgentConfigMenu(): boolean {
    if (chatSession.canChangeAgent) {
      setTimeout(() => pushPromptMenu(configMenuValue(AGENT_CONFIG_OPTION_ID)), 0);
    }
    return true;
  }

  function pushPromptMenu(value: string): void {
    (
      prompt as Prompt.Root & {
        menus?: {
          push(value: string): void;
        };
      }
    )?.menus?.push(value);
  }

  function promptContent(
    value: string,
    options = chatSession.promptContentOptions,
  ): ContentBlock[] {
    return buildACPPromptContent(
      value,
      pastedAttachments?.contentBlocks() ?? [],
      contextRepo.asPromptContentBlocks(options.supportsEmbeddedContext),
      options,
      mediaSummary,
    );
  }

  function scheduleDraftSidebarPreview(
    conversationId: string,
    value: string,
    { updateTitle }: { updateTitle: boolean },
  ): void {
    pendingDraftSidebarPreview = { conversationId, value, updateTitle };
    if (draftSidebarPreviewTimer) {
      clearTimeout(draftSidebarPreviewTimer);
    }
    draftSidebarPreviewTimer = setTimeout(() => {
      draftSidebarPreviewTimer = undefined;
      const next = pendingDraftSidebarPreview;
      pendingDraftSidebarPreview = undefined;
      if (next) applyDraftSidebarPreview(next);
    }, DRAFT_SIDEBAR_PREVIEW_DEBOUNCE_MS);
  }

  function clearDraftSidebarPreview(): void {
    if (draftSidebarPreviewTimer) {
      clearTimeout(draftSidebarPreviewTimer);
      draftSidebarPreviewTimer = undefined;
    }
    pendingDraftSidebarPreview = undefined;
  }

  function flushDraftSidebarPreview(): void {
    if (draftSidebarPreviewTimer) {
      clearTimeout(draftSidebarPreviewTimer);
      draftSidebarPreviewTimer = undefined;
    }
    const next = pendingDraftSidebarPreview;
    pendingDraftSidebarPreview = undefined;
    if (next) applyDraftSidebarPreview(next);
  }

  function applyDraftSidebarPreview(next: NonNullable<typeof pendingDraftSidebarPreview>): void {
    if (chatSession.isSending) return;
    if (next.updateTitle) {
      conversations.setDraftTitle(next.conversationId, next.value);
    } else {
      conversations.setDraftPromptPresence(next.conversationId, next.value.trim().length > 0);
    }
  }

  onDestroy(flushDraftSidebarPreview);

  async function dumpActiveACPConversation(): Promise<void> {
    if (!acpConnectionPool) {
      rpc.showInfoMessage("ACP dump is unavailable", InfoMessageType.error);
      return;
    }

    const server = chatSession.sessionAgentServer ?? chatSession.activeAgentServer;
    const entries = scopeTrajectoryToConversation(
      acpConnectionPool.debug.dump(server),
      chatSession.sessionId,
    );
    const data = JSON.stringify(entries, null, 2);
    await saveACPConversationDump(data, $appState.environment.assistantHost, rpc);
  }

  async function loadACPConversation(): Promise<void> {
    const input = document.createElement("input");
    input.type = "file";
    input.accept = "application/json,.json";
    input.onchange = async () => {
      const file = input.files?.[0];
      if (!file) return;
      try {
        if (!acpConnectionPool) {
          rpc.showInfoMessage("ACP dump loading is unavailable", InfoMessageType.error);
          return;
        }

        const entries = normalizeDumpEntries(JSON.parse(await file.text()));
        await acpConnectionPool.debug.load(entries, chatSession.activeAgentServer);
        rpc.showInfoMessage("ACP dump loaded", InfoMessageType.info);
      } catch (error) {
        console.error("Failed to load ACP dump", error);
        rpc.showInfoMessage("Failed to load ACP dump", InfoMessageType.error);
      }
    };
    input.click();
  }

  let capabilities = $derived($appState.environment.capabilities);
  let supportsSymbolsMenu = $derived(
    fileContextAvailable &&
      capabilities.fileContext &&
      $appState.environment.assistantHost !== "desktop",
  );
  let draftPrompt = $derived(draftKey ? (draftPrompts.get(draftKey) ?? "") : "");

  $effect(() => {
    promptValue = draftPrompt;
  });

  $effect(() => {
    // A pending sign-in disables editor change callbacks. Mirror the initial
    // draft text as the enabled editor does, keeping its saved row intact.
    const id = chatSession.pendingConversationId;
    if (disabled && id && !chatSession.isReadOnly) {
      untrack(() => conversations.setDraftTitle(id, promptValue));
    }
  });

  const dictation = createDictation({
    disabled: () => resolvedDisabled || previewingSubmission,
    insert(text) {
      if (!text) return;
      prompt?.appendText(text);
      if (shortcutsActive) prompt?.focus();
    },
  });

  let hadAnnotations = false;
  $effect(() => {
    const draft = annotations?.draft;
    if (!draft || (!draft.items.length && !hadAnnotations)) return;
    hadAnnotations = !!draft.items.length;
    untrack(() => {
      const id = chatSession.pendingConversationId ?? chatSession.conversationId;
      if (id)
        scheduleDraftSidebarPreview(id, draft.summary(promptValue), {
          updateTitle: !!chatSession.pendingConversationId,
        });
    });
  });
  let editorRevision = 0;
  function handleDraftPromptChange(value: string): void {
    editorRevision++;
    promptValue = value;
    if (value && persistDraftOnInput) {
      // Surface a draft in the sidebar as soon as the user starts composing, so
      // it can be left and returned to (no send required).
      chatSession.ensureDraftPersisted();
    }
    // The editor clears synchronously, before the queued send sets isSending.
    // Only a user edit should schedule a new preview for the submitted draft.
    const draftConversationId = chatSession.pendingConversationId;
    const submitClear =
      !value && submittedDraftId !== null && submittedDraftId === draftConversationId;
    submittedDraftId = null;
    const conversationId = draftConversationId ?? chatSession.conversationId;
    if (conversationId && !submitClear && !chatSession.isSending) {
      scheduleDraftSidebarPreview(conversationId, annotations?.draft.summary(value) ?? value, {
        updateTitle: !!draftConversationId,
      });
    }
    if (!draftKey) return;
    if (value) {
      draftPrompts.set(draftKey, value);
    } else {
      draftPrompts.delete(draftKey);
    }
  }

  // Flows that land the user here ready to type ("New conversation", "Add
  // project") request focus on the session; consume it only once focusing
  // succeeds — on the first run after a fresh mount the editor may not be
  // attached yet, so retry once after the next frame.
  $effect(() => {
    if (!chatSession.promptFocusRequested) return;
    if (prompt?.focus()) {
      chatSession.consumePromptFocusRequest();
      return;
    }
    const handle = requestAnimationFrame(() => {
      if (chatSession.promptFocusRequested && prompt?.focus()) {
        chatSession.consumePromptFocusRequest();
      }
    });
    return () => cancelAnimationFrame(handle);
  });
</script>

<Prompt.Root
  onInterrupt={shortcutsActive && isTurnActive ? onInterrupt : undefined}
  value={previewingSubmission ? "" : draftPrompt}
  suggestion={annotated || remoteAgent || isTurnActive || resolvedDisabled || mediaSummary
    ? null
    : chatSession.promptSuggestion?.text}
  onSuggestionAccepted={() => chatSession.clearPromptSuggestion()}
  onValueChange={handleDraftPromptChange}
  onSubmit={submit}
  onSubmitNow={submitNow}
  submitDisabled={resolvedSubmitDisabled}
  disabled={resolvedDisabled}
  bind:this={prompt}
  {...rest}
>
  {#if annotations}<AnnotationChipInserter draft={annotations.draft} edit={annotations.edit} />{/if}
  <DesktopFilePromptChipInserter enabled={desktopFilePromptChipTarget && !routing} />
  {#if routeError && routeError.key === draftKey}
    <p role="alert" class="text-psx-error-foreground">{routeError.message}</p>
  {/if}
  {#if !remoteAgent}
    {@render promptBanners?.()}
    <ConfigValueMenus {onConfigureAgents} />

    <Prompt.Menu.Root {...acpMenus.command}>
      <CommandMenu
        onCommand={handleCommand}
        commandOnlyPrompt={isSlashCommandOnlyPrompt(promptValue)}
        {promptCommandItems}
        fallbackSkills={installedSkills.commands}
      />
    </Prompt.Menu.Root>

    <Prompt.Menu.Root {...acpMenus.skills}>
      <SkillsMenu fallbackSkills={installedSkills.commands} />
    </Prompt.Menu.Root>
  {/if}

  <Prompt.Menu.Root {...menus.secrets}>
    <SecretsMenu />
  </Prompt.Menu.Root>

  <Prompt.Menu.Root {...menus["secret-edit"]}>
    <SecretEditMenu />
  </Prompt.Menu.Root>

  {#if fileContextAvailable && capabilities.fileContext}
    <Prompt.Menu.Root {...menus.files}>
      <FilesMenu />
    </Prompt.Menu.Root>

    <Prompt.Menu.Root {...menus.websites}>
      <WebsitesMenu />
    </Prompt.Menu.Root>

    {#if supportsSymbolsMenu}
      <Prompt.Menu.Root {...menus.symbols}>
        <SymbolsMenu />
      </Prompt.Menu.Root>
    {/if}
  {/if}

  {@render promptMenus?.()}

  {#if !remoteAgent && isMobile && (chatSession.configOptions.length > 0 || chatSession.goal)}
    <!-- Accessory strip above the pill composer: permission mode (with the
         plan chip beside it) leading, the consolidated agent/model/options
         trigger trailing. The pill's shrunken footer (see mobile-remote
         app.css) has no room for them. -->
    <div class="flex min-w-0 items-center justify-between gap-2 px-1 pb-1" data-size="xs">
      <div class="flex min-w-0 items-center gap-1">
        <PromptModeControl />
        <PromptModeControl kind="collaboration" />
        <PlanModeIndicator />
        <GoalIndicator />
      </div>
      <div
        class="prompt-config-controls-visibility flex min-w-0"
        class:prompt-config-controls-hidden={!showConfigControls}
        aria-hidden={!showConfigControls}
        inert={!showConfigControls}
      >
        <PromptConfigControls />
      </div>
    </div>
  {/if}

  <div
    class="dictation-scope"
    class:prompt-desktop={isDesktop}
    class:dictation-recording={dictation.phase === "recording"}
    class:dictation-transcribing={dictation.phase === "transcribing"}
  >
    <Prompt.Form.Root>
      <PastedAttachments
        bind:this={pastedAttachments}
        enabled={desktopFilePromptChipTarget && !routing}
      />
      <Prompt.Form.Field.Root>
        <Prompt.Form.Field.Editor.Root
          {shortcutsActive}
          id={desktopFilePromptChipTarget ? "prompt-editor" : undefined}
        >
          <Prompt.Form.Field.Editor.Suggestion />
          <Prompt.Form.Field.Editor.Placeholder>
            {#if remoteAgent}
              {remoteAgent.name ? `Ask ${remoteAgent.name} something...` : "Write a message..."}
            {:else}
              Ask {currentAgentName} something...
            {/if}
          </Prompt.Form.Field.Editor.Placeholder>
        </Prompt.Form.Field.Editor.Root>
      </Prompt.Form.Field.Root>
      <Prompt.Form.Footer
        data-size="sm"
        class={["justify-between gap-2 pb-1.5 pl-2 pr-2", isDesktop && "mt-2"]}
      >
        <!-- Leading cluster: slash command, permission mode, and — while a
             collaboration-mode agent is planning — the plan chip. The slash
             trigger is sized to match the mode control (h-7) so the row keeps
             an even rhythm. -->
        <div class="flex min-w-0 items-center gap-1" data-size="xs" bind:this={leadingClusterEl}>
          {#if !remoteAgent}
            <Prompt.Menu.Trigger
              appearance="ghost"
              value={acpMenus.command.value}
              class="!text-psx-icon !m-0 flex !size-7 items-center justify-center rounded-md"
            >
              <Icon name="slash" />
            </Prompt.Menu.Trigger>
            {#if !isMobile}
              <PromptModeControl />
              <PromptModeControl kind="collaboration" />
              <PlanModeIndicator />
              <GoalIndicator />
            {/if}
          {/if}
          {@render footerLeading?.()}
        </div>

        {#if dictation.phase === "recording"}
          <DictationWaveform
            readLevel={dictation.readLevel}
            readStartedAt={dictation.readStartedAt}
          />
        {/if}

        <!-- Trailing cluster: agent, model, fast mode, effort, then compose
             actions. Config controls collapse (see reflowFooter) when tight;
             min-w-0 lets the config trigger's label truncate on narrow
             (mobile) footers instead of pushing the send button off-screen. -->
        <div class="flex min-w-0 items-center gap-0.5" data-size="xs" bind:this={trailingClusterEl}>
          {#if !remoteAgent && !isMobile}
            <div
              class="prompt-config-controls-visibility flex min-w-0"
              class:prompt-config-controls-hidden={!showConfigControls}
              aria-hidden={!showConfigControls}
              inert={!showConfigControls}
            >
              <PromptConfigControls hiddenCount={configHiddenCount} />
            </div>
          {/if}
          <div class="ml-1 flex shrink-0 items-center gap-1">
            {#if !remoteAgent && nativeProvider(currentAgentServer)}
              {#key currentAgentServer}
                <QuotaUsageButton
                  agentServer={currentAgentServer}
                  hasSession={chatSession.hasSession}
                  turnActive={isTurnActive}
                />
              {/key}
            {/if}
            <SpeechButton {dictation} />
            {#if isTurnActive}
              {#if chatSession.canEnqueuePrompt && hasPromptContent}
                <ActivePromptSubmit
                  canSteerPrompt={chatSession.canSteerPrompt}
                  {steerWithEnter}
                  oncontextmenu={openPromptSubmitContextMenu}
                />
              {/if}
              <Prompt.Form.SubmitButton
                icon="stop"
                label="Stop"
                title={withShortcut("Stop", "interrupt")}
                onclick={onInterrupt}
              />
            {:else}
              <Prompt.Form.Submit icon="submit-solid" />
            {/if}
          </div>
        </div>
      </Prompt.Form.Footer>
    </Prompt.Form.Root>
  </div>
</Prompt.Root>

<style lang="postcss">
  .prompt-config-controls-visibility {
    opacity: 1;
    transition: opacity 180ms ease-out;
  }

  .prompt-config-controls-hidden {
    visibility: hidden;
    pointer-events: none;
    opacity: 0;
  }

  .dictation-scope {
    display: contents;
  }

  .dictation-scope.prompt-desktop :global(form) {
    border-radius: 12px;
    /* ChatPane publishes the composer's text size so the elicitation form
       above the prompt can match it. The fallback keeps this rule standing on
       its own wherever the prompt renders outside that column. */
    font-size: var(--psx-composer-font-size, 15px);
    border-color: transparent;
    outline: 1px solid rgb(0 0 0 / 8%);
    outline-offset: -1px;
    box-shadow: 0 1px 2px 0 rgb(0 0 0 / 8%);
  }

  :global(.vscode-dark) .dictation-scope.prompt-desktop :global(form) {
    outline-color: rgb(255 255 255 / 6%);
  }

  /* While dictating, the prompt box carries the accent color (red reads as an
     error) and the footer waveform shows speech being heard; transcribing
     settles into a steady glow until the final text lands. Targets the form
     element Prompt.Form.Root renders. */
  .dictation-scope.dictation-recording :global(form) {
    border-color: color-mix(in srgb, var(--color-psx-focus) 70%, transparent);
    animation: dictation-breathe 1.8s ease-in-out infinite;
  }

  .dictation-scope.dictation-transcribing :global(form) {
    border-color: var(--color-psx-focus);
    box-shadow: 0 0 10px 1px color-mix(in srgb, var(--color-psx-focus) 30%, transparent);
    transition: box-shadow 300ms ease;
  }

  @keyframes dictation-breathe {
    0%,
    100% {
      box-shadow: 0 0 0 0 color-mix(in srgb, var(--color-psx-focus) 25%, transparent);
    }
    50% {
      box-shadow: 0 0 14px 3px color-mix(in srgb, var(--color-psx-focus) 40%, transparent);
    }
  }

  @media (prefers-reduced-motion: reduce) {
    .prompt-config-controls-visibility {
      transition-duration: 0ms;
    }
  }
</style>
