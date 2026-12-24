import type { AssistantTerminalTab } from "@camber/rpc";
import type { PaneID, PixelRect, SplitsController, Tab, TabID } from "@camber/splits";
import { SvelteSet } from "svelte/reactivity";
import type {
  AssistantTerminalCommandMode,
  AssistantTerminalPlacement,
} from "../../../features/AssistantTerminalRepository.svelte";
import type { DesktopFileEditSession } from "../desktopFileViewerPanel";

export const DESKTOP_SPLITS_CACHE_LIMIT = 10;

export function desktopWorkspaceLayoutKey(hostId: string, path: string): string {
  return "workspace:" + JSON.stringify([hostId, path]);
}

// A restored tab may only have a navigation row. A live prompt can already
// be running while the helper is still assigning its first session ID.
export function isWorkspaceDraft(
  session:
    | { pendingConversationId: string | null; isSending: boolean; events: readonly unknown[] }
    | null
    | undefined,
  row?: { sessionId: string | null },
): boolean {
  if (row?.sessionId) return false;
  return session
    ? !!session.pendingConversationId && !session.isSending && !session.events.length
    : row?.sessionId === null;
}

export type DesktopTabDescriptor =
  | {
      kind: "chat";
      conversationId?: string;
    }
  | {
      kind: "subagent-chat";
      conversationId: string;
      subagentKey: string;
      title: string;
    }
  | {
      kind: "terminal";
      worktreePath: string;
      status: "pending" | "ready" | "failed";
      terminalId?: string;
      requestId: string;
      error?: string;
    }
  | {
      kind: "files";
      rootPath: string;
    }
  | {
      kind: "github";
      worktreePath: string;
    }
  | {
      kind: "file";
      path: string;
      cwd?: string;
      line?: number;
      column?: number;
      openToken: number;
    }
  | {
      /**
       * Singleton all-files git diff viewer. At most one diff tab exists per
       * layout: opening a diff refocuses the existing tab (optionally
       * scrolling to a requested file).
       */
      kind: "diff";
      worktreePath: string;
      /** File to scroll into view when the tab is (re)targeted. */
      relativePath?: string;
      openToken: number;
    };

export interface TerminalCreateOptions {
  worktreePath: string;
  cwd?: string;
  command?: string;
  env?: Record<string, string>;
  commandMode?: AssistantTerminalCommandMode;
  placement?: AssistantTerminalPlacement;
  /**
   * Whether opening the terminal takes keyboard focus. False for terminals the
   * app opens on its own behalf (worktree setup): they claim a tab and become
   * visible, but leave the keyboard where the user put it.
   */
  focus?: boolean;
}

export type RestorableDesktopTabDescriptor =
  | { kind: "chat"; conversationId: string }
  | {
      kind: "subagent-chat";
      conversationId: string;
      subagentKey: string;
      title: string;
    }
  | {
      kind: "terminal";
      worktreePath: string;
      cwd?: string;
    }
  | {
      kind: "files";
      rootPath: string;
    }
  | {
      kind: "github";
      worktreePath: string;
    }
  | {
      kind: "file";
      path: string;
      cwd?: string;
      line?: number;
      column?: number;
    };

export interface ClosedDesktopTab {
  tabId: TabID;
  tab: Pick<Tab, "title" | "icon" | "isDirty" | "isClosable">;
  descriptor: RestorableDesktopTabDescriptor;
  surface: DesktopSplitSurface;
  paneId: PaneID;
  paneFrame?: PixelRect;
  wasOnlyTabInPane: boolean;
}

export type DesktopSplitSurface = "main" | "rightSidebar" | "bottomPanel";

export interface DesktopSplitsEntry {
  cacheKey: string;
  mainController: SplitsController;
  rightSidebarController: SplitsController;
  bottomPanelController: SplitsController;
  descriptors: Record<TabID, DesktopTabDescriptor>;
  fileEdits?: Map<TabID, DesktopFileEditSession>;
  lastChatTab?: TabID;
  lastFocusedTab?: TabID;
  subagentRevisionByTab?: Record<TabID, string>;
  unreadSubagentTabIds?: SvelteSet<TabID>;
  terminalPromises: Map<TabID, Promise<AssistantTerminalTab | undefined>>;
  lastClosedTab?: ClosedDesktopTab;
  pendingClosedTab?: ClosedDesktopTab;
  disposed?: boolean;
  dispose: () => void;
}

export type DesktopSplitsCacheEvictionReason = "lru" | "replace" | "dispose";

export interface DesktopSplitsCacheOptions {
  maxEntries?: number;
  onEvictEntry?: (entry: DesktopSplitsEntry, reason: DesktopSplitsCacheEvictionReason) => void;
}

export class DesktopSplitsCache {
  // Host switches remount the pane. Remember which chat click it already handled.
  lastConversationFocusToken = 0;
  private readonly maxEntries: number;
  private readonly onEvictEntry?: DesktopSplitsCacheOptions["onEvictEntry"];
  private readonly entries = new Map<string, DesktopSplitsEntry>();
  private readonly entriesByController = new WeakMap<SplitsController, DesktopSplitsEntry>();

  constructor(options: DesktopSplitsCacheOptions = {}) {
    this.maxEntries = options.maxEntries ?? DESKTOP_SPLITS_CACHE_LIMIT;
    this.onEvictEntry = options.onEvictEntry;
  }

  get size(): number {
    return this.entries.size;
  }

  keys(): string[] {
    return [...this.entries.keys()];
  }

  entryForController(controller: SplitsController): DesktopSplitsEntry | undefined {
    return this.entriesByController.get(controller);
  }

  get(key: string): DesktopSplitsEntry | undefined {
    return this.entries.get(stableDesktopSplitsKey(key));
  }

  getOrCreate(key: string, createEntry: (key: string) => DesktopSplitsEntry): DesktopSplitsEntry {
    const stableKey = stableDesktopSplitsKey(key);
    const existing = this.entries.get(stableKey);
    if (existing) {
      this.touch(stableKey, existing);
      return existing;
    }

    const entry = createEntry(stableKey);
    entry.cacheKey = stableKey;
    entry.disposed = false;
    entry.unreadSubagentTabIds ??= new SvelteSet();
    this.entries.set(stableKey, entry);
    this.entriesByController.set(entry.mainController, entry);
    this.entriesByController.set(entry.rightSidebarController, entry);
    this.entriesByController.set(entry.bottomPanelController, entry);
    void this.evictOverflow(entry);
    return entry;
  }

  rename(fromKey: string, toKey: string): DesktopSplitsEntry | undefined {
    const stableFromKey = stableDesktopSplitsKey(fromKey);
    const stableToKey = stableDesktopSplitsKey(toKey);
    if (stableFromKey === stableToKey) {
      const existing = this.entries.get(stableToKey);
      if (existing) this.touch(stableToKey, existing);
      return existing;
    }

    const entry = this.entries.get(stableFromKey);
    if (!entry) {
      const existing = this.entries.get(stableToKey);
      if (existing) this.touch(stableToKey, existing);
      return existing;
    }

    const replaced = this.entries.get(stableToKey);
    if (replaced && replaced !== entry) {
      this.evict(stableToKey, replaced, "replace");
    }

    this.entries.delete(stableFromKey);
    entry.cacheKey = stableToKey;
    this.entries.set(stableToKey, entry);
    this.touch(stableToKey, entry);
    void this.evictOverflow(entry);
    return entry;
  }

  disposeAll(): void {
    for (const [key, entry] of [...this.entries]) {
      this.evict(key, entry, "dispose");
    }
  }

  private touch(key: string, entry: DesktopSplitsEntry): void {
    this.evictionGeneration++;
    this.entries.delete(key);
    this.entries.set(key, entry);
  }

  private evictionGeneration = 0;

  private async evictOverflow(active: DesktopSplitsEntry): Promise<void> {
    const generation = ++this.evictionGeneration;
    if (this.entries.size <= this.maxEntries) return;
    for (const [key, entry] of [...this.entries]) {
      if (this.entries.size <= this.maxEntries) return;
      if (entry === active) continue;
      const edits = [...(entry.fileEdits?.values() ?? [])];
      if (edits.some((edit) => edit.draft || edit.pendingSave || edit.pendingBackend)) continue;
      const live = edits.filter((edit) => edit.neovimID);
      if (live.length) {
        const clean = await Promise.all(
          live.map(async (edit) => edit.checkInactiveBuffer?.().catch(() => false)),
        );
        // A newer workspace selection supersedes this check.
        if (generation !== this.evictionGeneration || entry.disposed) return;
        if (
          !clean.every(Boolean) ||
          edits.some((edit) => edit.draft || edit.pendingSave || edit.pendingBackend)
        )
          continue;
      }
      this.evict(key, entry, "lru");
    }
  }

  private evict(
    key: string,
    entry: DesktopSplitsEntry,
    reason: DesktopSplitsCacheEvictionReason,
  ): void {
    this.entries.delete(key);
    this.entriesByController.delete(entry.mainController);
    this.entriesByController.delete(entry.rightSidebarController);
    this.entriesByController.delete(entry.bottomPanelController);
    entry.disposed = true;
    for (const editor of entry.fileEdits?.values() ?? []) void editor.closeBackend?.();
    entry.dispose();
    this.onEvictEntry?.(entry, reason);
  }
}

export function controllerForTab(
  targetEntry: DesktopSplitsEntry,
  tabId: TabID,
): SplitsController | undefined {
  if (targetEntry.mainController.tab(tabId)) return targetEntry.mainController;
  if (targetEntry.rightSidebarController.tab(tabId)) return targetEntry.rightSidebarController;
  if (targetEntry.bottomPanelController.tab(tabId)) return targetEntry.bottomPanelController;
  return undefined;
}

export function allDesktopTabIds(targetEntry: DesktopSplitsEntry): TabID[] {
  return [
    ...targetEntry.mainController.allTabIds,
    ...targetEntry.rightSidebarController.allTabIds,
    ...targetEntry.bottomPanelController.allTabIds,
  ];
}

export function terminalIdsForDesktopSplitsEntry(entry: DesktopSplitsEntry): string[] {
  const terminalIds: string[] = [];
  for (const descriptor of Object.values(entry.descriptors)) {
    if (descriptor.kind === "terminal" && descriptor.terminalId) {
      terminalIds.push(descriptor.terminalId);
    }
  }
  return terminalIds;
}

export function stableDesktopSplitsKey(key: string): string {
  return key || "desktop-chat";
}
