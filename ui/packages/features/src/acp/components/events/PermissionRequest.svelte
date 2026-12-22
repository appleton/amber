<script lang="ts">
  import type { PermissionOption, ToolKind } from "@agentclientprotocol/sdk";
  import type { ToolCall } from "../../types";
  import { insideModalOverlay, isAppleUser } from "@camber/components";
  import { getACPAgentRegistryRepo } from "../../features/AgentRegistryRepository.svelte";
  import { isRecord } from "../../owned/wire";
  import { DEFAULT_AGENT_SERVER } from "../../agentServers";
  import { agentName as getAgentName } from "../chat/menus/config/agentConfig";
  import { Button } from "@camber/components/button";
  import Icon from "@camber/components/icon";
  import Kbd from "@camber/components/kbd";
  import { createDropdownMenu, melt } from "@melt-ui/svelte";
  import { HighlightedShellCommand } from "@camber/components/assistant-ui";
  import type { ACPPendingPermissionRequest } from "../../features/Session.svelte";
  import { ACP_PERMISSION_SUGGESTED_RULES_META_KEY } from "../../permissionMeta";
  import { getToolCommand, getToolCommandLabel, getToolDescription } from "../shared/toolStatus";
  import { shortenHomeDirectoryInText, shortenHomePath } from "../../shared/paths";
  import { appState } from "../../hostAdapter";
  import { getACPContext } from "../../features/SessionRepository.svelte";
  import ToolCallContentRenderer from "../shared/ToolCallContentRenderer.svelte";
  import { getKeybindingService, matchesChord, type Platform } from "../../../keybindings";
  import { supportsNativeMenus } from "../chat/desktopContextMenu";
  import { presentNativeMenu, type MenuSpecItem } from "../ui/menuSpec";
  import { getHostScope } from "../../hostScope";

  const host = getHostScope();
  const { appState } = host;

  // Approve/Reject chords come from the shared keybindings registry so they're listed
  // in settings and (on desktop) user-configurable. This component owns the dispatch on
  // every host — it knows the pending request and works inside the VS Code webview, where
  // the global desktop dispatcher does not run.
  const keybindings = getKeybindingService();
  const platform: Platform = isAppleUser() ? "mac" : "other";
  const approveChord = $derived(keybindings?.binding("approve") ?? "alt+a");
  const rejectChord = $derived(keybindings?.binding("reject") ?? "escape");
  const approveHint = $derived(keybindings?.hint("approve") ?? (isAppleUser() ? "⌥A" : "Alt+A"));
  const rejectHint = $derived(keybindings?.hint("reject") ?? "esc");

  type ApprovalOptionKind = "allow_once" | "allow_always" | "reject_once" | "reject_always";

  const LABELS: Record<Exclude<ToolKind, "other">, string> = {
    read: "Read",
    edit: "Edit",
    delete: "Delete",
    move: "Move",
    search: "Search",
    execute: "Run",
    think: "Think",
    fetch: "Fetch",
    switch_mode: "Switch mode",
  };

  interface Props {
    request: ACPPendingPermissionRequest;
    shortcutsActive?: boolean;
    toolCallContext?: ToolCall;
  }

  let { shortcutsActive = true, request, toolCallContext }: Props = $props();

  const acp = getACPContext();
  const registry = getACPAgentRegistryRepo();
  // Keyboard hints are noise on a touch surface with no hardware keyboard.
  const showKeyHints = $derived(
    shortcutsActive && $appState.environment.assistantHost !== "mobile",
  );
  const currentAgentServer = request.agentServer ?? DEFAULT_AGENT_SERVER;
  const currentAgentName = $derived(
    getAgentName(registry, currentAgentServer, $appState.userSettings.acpAgentServers),
  );

  let isSubmitting = $state(false);
  let containerDiv: HTMLDivElement | undefined = $state();
  let focusIndex = $state(0);
  let allowShortcutOption = $derived(findOptionByKinds(["allow_once"]));
  let denyShortcutOption = $derived(findOptionByKinds(["reject_once", "reject_always"]));
  let alwaysAllowOption = $derived(findOptionByKinds(["allow_always"]));
  let suggestedRules = $derived(alwaysAllowOption ? getSuggestedRules(alwaysAllowOption) : []);
  let showAllSubCommandsButton = $derived(suggestedRules.length > 4);
  // A single Codex tool can have several approval requests. Each request
  // describes its own command and scope, even when the item IDs match.
  const input = $derived(
    isRecord(request.toolCall.rawInput) ? request.toolCall.rawInput : undefined,
  );
  const grant = $derived(request.toolCall.kind === "other" && isRecord(input?.permissions));
  const execution = $derived(
    request.toolCall.kind === "execute" && typeof input?.itemId === "string" ? input : undefined,
  );
  const requestedCommand = $derived(
    typeof execution?.command === "string" && execution.command ? execution.command : undefined,
  );
  const permissions = $derived.by(() => {
    const details = grant ? input?.permissions : execution?.additionalPermissions;
    const entries = isRecord(details) ? permissionEntries(details) : [];
    const network = execution?.networkApprovalContext;
    if (network != null) {
      entries.push({
        label: "Network request",
        detail:
          isRecord(network) &&
          typeof network.host === "string" &&
          typeof network.protocol === "string" &&
          Object.keys(network).length === 2
            ? `${network.protocol}://${network.host}`
            : JSON.stringify(network, null, 2),
      });
    }
    if (typeof execution?.cwd === "string") {
      entries.unshift({ label: "Working directory", detail: displayPath(execution.cwd) });
    }
    return entries;
  });
  const reason = $derived(
    (grant || execution) && typeof input?.reason === "string"
      ? shortenHomeDirectoryInText(input.reason, $appState.homeDirectory)
      : undefined,
  );

  function displayPath(path: string) {
    // Keep a filename containing a newline on a single line in the approval list.
    return shortenHomePath(path, $appState.homeDirectory).replace(
      /[\p{Cc}\p{Zl}\p{Zp}]/gu,
      (char) => "\\u" + char.charCodeAt(0).toString(16).padStart(4, "0"),
    );
  }

  function fileSystemDetail(value: unknown): string {
    if (typeof value === "string") return displayPath(value);
    if (Array.isArray(value) && value.length) {
      const separator = value.every((entry) => typeof entry === "string") ? "\n" : "\n\n";
      return value.map(fileSystemDetail).join(separator);
    }
    if (isRecord(value) && Object.keys(value).length) {
      if (
        value.type === "path" &&
        typeof value.path === "string" &&
        Object.keys(value).length === 2
      ) {
        return displayPath(value.path);
      }
      return Object.entries(value)
        .map(([key, item]) => {
          const detail = fileSystemDetail(item);
          return detail.includes("\n")
            ? `${key}:\n${detail.replace(/^/gm, "  ")}`
            : `${key}: ${detail}`;
        })
        .join("\n");
    }
    return JSON.stringify(value);
  }

  function permissionEntries(permissions: Record<string, unknown>) {
    return Object.entries(permissions).flatMap(([key, value]) => {
      if (
        key === "network" &&
        isRecord(value) &&
        Object.keys(value).length === 1 &&
        value.enabled === true
      )
        return [{ label: "Network access", detail: "Enabled" }];
      if (key === "fileSystem" && isRecord(value) && Object.keys(value).length) {
        return Object.entries(value).map(([scope, paths]) => ({
          label:
            scope === "read"
              ? "Read files"
              : scope === "write"
                ? "Write files"
                : `File system access · ${scope}`,
          detail: fileSystemDetail(paths),
        }));
      }
      return { label: key, detail: JSON.stringify(value, null, 2) };
    });
  }

  let displayToolCall = $derived(toolCallContext ?? request.toolCall);
  let command = $derived(
    execution
      ? (requestedCommand ?? (toolCallContext && getToolCommand(toolCallContext)))
      : getToolCommand(displayToolCall),
  );
  let hasContent = $derived((displayToolCall.content?.length ?? 0) > 0);
  let actionLabel = $derived(
    grant ? "request permissions" : command ? "execute" : getActionLabel(request.toolCall.kind),
  );
  let description = $derived(execution ? reason : getToolDescription(displayToolCall));
  let headerSubject = $derived(
    execution
      ? command?.split(/\s+/).find(Boolean)
      : (getToolCommandLabel(request.toolCall) ??
          getToolCommandLabel(displayToolCall) ??
          request.toolCall.title),
  );
  let rawInput = $derived.by(() => {
    const raw = request.toolCall.rawInput;
    if (raw == null || typeof raw === "string") return raw;
    // Claude file tools include the path alongside edit content. Only format
    // path arguments, preserving the proposed content exactly as JSON.
    if (isRecord(raw)) {
      const fields = Object.entries(raw);
      const isPath = (key: string) =>
        ["file_path", "filePath", "notebook_path", "path", "cwd"].includes(key);
      if (fields.some(([key, value]) => isPath(key) && typeof value === "string")) {
        return fields
          .map(([key, value]) => {
            const detail =
              isPath(key) && typeof value === "string"
                ? displayPath(value)
                : JSON.stringify(value, null, 2);
            return `${key}: ${detail}`;
          })
          .join("\n");
      }
    }
    return JSON.stringify(raw, null, 2);
  });

  // Broader glob variants for each suggested rule (e.g. "gh pr checks 31268 *"
  // -> ["gh pr checks *", "gh pr *", "gh *"]). Amber ACP can persist the
  // selected override via RequestPermissionOutcomeSelected._meta.
  let suggestedRuleAlternatives = $derived.by(() => {
    const seen = new Set<string>(suggestedRules);
    const out: string[] = [];
    for (const rule of suggestedRules) {
      for (const variant of progressiveGlobVariants(rule)) {
        if (!seen.has(variant)) {
          seen.add(variant);
          out.push(variant);
        }
      }
    }
    return out;
  });

  const alternativesMenu = createDropdownMenu({
    positioning: { placement: "bottom-end" },
    forceVisible: true,
  });
  const {
    elements: { trigger: alternativesTrigger, menu: alternativesMenuEl },
    states: { open: alternativesOpen },
  } = alternativesMenu;

  // Native menu path for the "Instead, always allow" alternatives list. Built
  // from the same `suggestedRuleAlternatives` the DOM popover renders, so the
  // set of variants and their order always match.
  const nativeMenus = $derived(supportsNativeMenus($appState.environment));
  const alternativesMenuItems = $derived<MenuSpecItem[]>(
    suggestedRuleAlternatives.map((variant) => ({ kind: "action", id: variant, label: variant })),
  );
  const alternativesTriggerClass =
    "bg-psx-button-secondary-background text-psx-button-secondary-foreground hover:bg-psx-button-secondary-hover-background focus-visible:outline-psx-focus ui-xs:min-h-6 ui-sm:min-h-7 ui-md:min-h-8 ui-lg:min-h-9 flex items-center justify-center rounded-r px-1.5 transition-colors focus-visible:outline-2 focus-visible:outline-offset-1 active:brightness-110 disabled:pointer-events-none disabled:opacity-50";

  let alternativesTriggerButton: HTMLButtonElement | undefined = $state();
  let nativeAlternativesOpen = $state(false);

  async function openAlternativesNativeMenu(optionId: string): Promise<void> {
    if (!alternativesTriggerButton || nativeAlternativesOpen || isSubmitting) return;
    const rect = alternativesTriggerButton.getBoundingClientRect();
    nativeAlternativesOpen = true;
    try {
      const variant = await presentNativeMenu(
        alternativesMenuItems,
        {
          x: rect.right,
          y: rect.bottom + 4,
          align: "end",
        },
        { host },
      );
      if (variant !== undefined) selectOption(optionId, overrideRulesForVariant(variant));
    } finally {
      nativeAlternativesOpen = false;
    }
  }

  function findOptionByKinds(kinds: ApprovalOptionKind[]): PermissionOption | undefined {
    for (const kind of kinds) {
      const option = request.options.find((candidate) => candidate.kind === kind);
      if (option) {
        return option;
      }
    }

    return undefined;
  }

  function getActionLabel(kind: ToolKind | null | undefined): string {
    if (!kind || kind === "other") return "use";
    return kind === "execute" ? "execute" : LABELS[kind].toLowerCase();
  }

  function optionLabel(option: PermissionOption): string {
    // Preserve the provider's scope and distinguish cancelling a turn from denying an action.
    if (
      option.optionId === "cancel-turn" ||
      option.optionId.startsWith("policy-") ||
      option.name === "Allow for this turn"
    )
      return option.name;
    switch (option.kind) {
      case "allow_once":
        return "Allow Once";
      case "reject_once":
      case "reject_always":
        return "Deny";
      default:
        return option.name;
    }
  }

  function getSuggestedRules(option: PermissionOption): string[] {
    const raw = option._meta?.[ACP_PERMISSION_SUGGESTED_RULES_META_KEY];
    if (!Array.isArray(raw)) {
      return [];
    }

    return raw.every((item): item is string => typeof item === "string") ? raw : [];
  }

  function progressiveGlobVariants(rule: string): string[] {
    if (!rule.endsWith(" *")) return [];
    const prefix = rule.slice(0, -2);
    const tokens = prefix.split(/\s+/).filter(Boolean);
    if (tokens.length <= 1) return [];
    const variants: string[] = [];
    for (let i = tokens.length - 1; i >= 1; i--) {
      variants.push(tokens.slice(0, i).join(" ") + " *");
    }
    return variants;
  }

  function ruleTokens(rule: string): string[] | null {
    if (!rule.endsWith(" *")) return null;
    return rule.slice(0, -2).split(/\s+/).filter(Boolean);
  }

  function variantSubsumes(variant: string, rule: string): boolean {
    const v = ruleTokens(variant);
    const r = ruleTokens(rule);
    if (!v || !r || v.length > r.length) return false;
    return v.every((tok, i) => tok === r[i]);
  }

  function overrideRulesForVariant(variant: string): string[] {
    const kept = suggestedRules.filter((rule) => !variantSubsumes(variant, rule));
    return [variant, ...kept];
  }

  function selectOption(optionId: string, overrideRules?: string[]): void {
    if (isSubmitting) return;
    isSubmitting = true;
    if (overrideRules && overrideRules.length > 0) {
      acp.selectPermissionOption(request.id, optionId, overrideRules);
      return;
    }
    acp.selectPermissionOption(request.id, optionId);
  }

  function handleKeydown(e: KeyboardEvent): void {
    // Keystrokes inside a modal overlay (e.g. the conversation search) belong
    // to that overlay: Escape there closes it, it must not reject the request.
    if (!shortcutsActive || e.defaultPrevented || e.repeat || insideModalOverlay(e.target)) return;

    // Window capture runs before a sidebar rename can handle Escape.
    if (
      e.target instanceof Element &&
      e.target.closest('input, textarea, [contenteditable]:not([contenteditable="false"])') &&
      !e.target.closest("#prompt-editor")
    )
      return;

    if (denyShortcutOption && matchesChord(e, rejectChord, platform)) {
      e.preventDefault();
      e.stopImmediatePropagation();
      selectOption(denyShortcutOption.optionId);
      return;
    }

    if (allowShortcutOption && matchesChord(e, approveChord, platform)) {
      e.preventDefault();
      e.stopImmediatePropagation();
      selectOption(allowShortcutOption.optionId);
      return;
    }

    if (e.code === "ArrowDown" || e.code === "ArrowUp") {
      e.preventDefault();

      if (!containerDiv) return;

      const buttons = Array.from(containerDiv.querySelectorAll("button:not([disabled])"));
      if (buttons.length === 0) return;

      const currentIndex = buttons.findIndex((btn) => btn === document.activeElement);
      if (currentIndex !== -1) {
        focusIndex = currentIndex;
      }

      if (e.code === "ArrowDown") {
        focusIndex = (focusIndex + 1) % buttons.length;
      } else {
        focusIndex = (focusIndex - 1 + buttons.length) % buttons.length;
      }

      (buttons[focusIndex] as HTMLElement)?.focus();
    }
  }
</script>

<svelte:window onkeydowncapture={handleKeydown} />

<div
  data-testid="acp-permission-request"
  class="bg-psx-editor-background outline-psx-border text-auto shadow-high dark:shadow-high-dark border-psx-border isolate flex max-w-full shrink-0 flex-col overflow-hidden rounded-xl outline outline-1"
>
  <div
    class="group/header text-auto relative isolate flex items-center justify-between gap-1.5 truncate px-3 py-2.5"
  >
    <div class="inline-flex min-w-0 items-center gap-1 truncate">
      <Icon class="text-psx-icon self-center" name="pause" />

      <span class="flex min-w-0 items-baseline gap-1 truncate">
        <span class="shrink-0">{currentAgentName} wants to</span>
        <span class="shrink-0">{actionLabel}</span>
        {#if headerSubject && !grant}
          <span class="bg-psx-chrome truncate rounded-sm px-1 py-0.5 font-mono">
            {shortenHomeDirectoryInText(headerSubject, $appState.homeDirectory)}
          </span>
        {/if}
      </span>
    </div>
  </div>

  {#snippet accessDetails()}
    {#each permissions as entry}
      <div>
        <div class="font-medium">{entry.label}</div>
        <pre
          class="select-text whitespace-pre-wrap break-all font-mono text-xs">{entry.detail}</pre>
      </div>
    {:else}
      <pre class="select-text whitespace-pre-wrap break-all text-xs">{rawInput}</pre>
    {/each}
  {/snippet}

  {#if grant || (execution && !command)}
    <div
      class="border-psx-border flex max-h-56 flex-col gap-2 overflow-auto overscroll-contain border-t px-3 py-2 text-sm"
      data-testid="acp-permission-grant"
    >
      {#if reason}<p class="text-psx-foreground-secondary whitespace-pre-wrap break-words">
          {reason}
        </p>{/if}
      {@render accessDetails()}
    </div>
  {:else if command}
    <div
      class="border-psx-border text-psx-foreground-primary flex max-h-56 max-w-full flex-col overflow-auto overscroll-contain border-t"
      data-testid="acp-permission-command"
    >
      {#if description}
        <div
          class="text-psx-foreground-secondary whitespace-pre-wrap break-words px-2.5 pt-2 text-xs italic"
        >
          {description}
        </div>
      {/if}
      <div class="font-(family-name:--editor-font-size) block min-h-4 shrink-0 px-2.5 py-2 text-sm">
        <pre class="whitespace-pre-wrap break-all"><span
            class="text-psx-foreground-secondary select-none"
            >$ </span><HighlightedShellCommand {command} /></pre>
      </div>
      {#if permissions.length}
        <div class="flex flex-col gap-2 px-3 pb-2 text-sm">
          {@render accessDetails()}
        </div>
      {/if}
    </div>
  {:else if hasContent}
    <div
      class="border-psx-border flex max-h-56 flex-col gap-2 overflow-auto overscroll-contain border-t"
    >
      {#each displayToolCall.content ?? [] as content, i (`${content.type}-${i}`)}
        <ToolCallContentRenderer {content} />
      {/each}
    </div>
  {:else if rawInput}
    <div
      class="border-psx-border font-(family-name:--editor-font-size) block max-h-56 min-h-4 overflow-auto overscroll-contain border-t px-2.5 py-2 text-sm"
    >
      <pre class="whitespace-pre-wrap break-all font-mono">{rawInput}</pre>
    </div>
  {/if}

  <div bind:this={containerDiv} class="border-psx-border flex flex-col gap-1.5 border-t p-2">
    {#each request.options as option}
      {#if option.kind === "allow_always" && suggestedRules.length > 0}
        <div class="flex items-stretch gap-px">
          <Button
            aria-label={showAllSubCommandsButton
              ? "Auto-allow all sub-commands"
              : "Auto-allow action"}
            onclick={() => selectOption(option.optionId)}
            disabled={isSubmitting}
            class={[
              "flex-1 justify-start text-start",
              suggestedRuleAlternatives.length > 0 && "rounded-r-none",
            ]}
          >
            {#if showAllSubCommandsButton}
              <span>Always allow all commands used here</span>
            {:else}
              <span>
                Always Allow
                {#each suggestedRules as suggestion, i}
                  <span class="rounded-xs bg-black/5 px-1 py-0.5 align-middle font-mono text-xs"
                    >{suggestion}</span
                  >{#if i < suggestedRules.length - 1}{", "}{/if}
                {/each}
              </span>
            {/if}
          </Button>
          {#if suggestedRuleAlternatives.length > 0}
            {#if nativeMenus}
              <button
                type="button"
                bind:this={alternativesTriggerButton}
                aria-label="Pick a broader allow rule"
                data-testid="always-allow-alternatives-trigger"
                aria-haspopup="menu"
                aria-expanded={nativeAlternativesOpen}
                disabled={isSubmitting}
                onclick={() => openAlternativesNativeMenu(option.optionId)}
                class={alternativesTriggerClass}
              >
                <Icon name="chevron" size={14} aria-hidden="true" />
              </button>
            {:else}
              <button
                type="button"
                use:melt={$alternativesTrigger}
                aria-label="Pick a broader allow rule"
                data-testid="always-allow-alternatives-trigger"
                disabled={isSubmitting}
                class={alternativesTriggerClass}
              >
                <Icon name="chevron" size={14} aria-hidden="true" />
              </button>
            {/if}
          {/if}
        </div>
        {#if !nativeMenus && $alternativesOpen && suggestedRuleAlternatives.length > 0}
          <div
            use:melt={$alternativesMenuEl}
            class="menu-surface z-50 w-[min(calc(100vw-2rem),320px)] overflow-hidden p-1"
          >
            <div
              class="text-psx-foreground-secondary px-2 py-1 text-[11px] uppercase tracking-wide"
            >
              Instead, always allow
            </div>
            {#each suggestedRuleAlternatives as variant}
              <button
                type="button"
                onclick={() => selectOption(option.optionId, overrideRulesForVariant(variant))}
                disabled={isSubmitting}
                class="text-psx-foreground-primary outline-hidden hover:bg-psx-menu-hover-background flex w-full items-center gap-2 rounded-md px-2 py-1.5 text-left text-sm"
              >
                <span
                  class="rounded-xs truncate bg-black/5 px-1 py-0.5 align-middle font-mono text-xs"
                  >{variant}</span
                >
              </button>
            {/each}
          </div>
        {/if}
      {:else}
        <Button
          aria-label={option.name}
          onclick={() => selectOption(option.optionId)}
          prominence={option.kind === "allow_once" ? "increased" : "standard"}
          disabled={isSubmitting}
          class="h-auto min-h-7 justify-between whitespace-normal text-start"
        >
          <span class="min-w-0 break-all">{optionLabel(option)}</span>
          {#if showKeyHints && allowShortcutOption && option.optionId === allowShortcutOption.optionId}
            <Kbd label={approveHint} />
          {:else if showKeyHints && denyShortcutOption && option.optionId === denyShortcutOption.optionId}
            <Kbd label={rejectHint} />
          {/if}
        </Button>
      {/if}
    {/each}
  </div>
</div>
