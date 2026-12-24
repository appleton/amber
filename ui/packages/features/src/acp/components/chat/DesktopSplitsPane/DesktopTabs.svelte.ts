import type { TabID } from "@camber/splits";
import type {
  DesktopSplitsEntry,
  DesktopTabDescriptor,
  RestorableDesktopTabDescriptor,
  TerminalCreateOptions,
} from "./desktopSplitsCache";

type PendingTab =
  | Exclude<RestorableDesktopTabDescriptor, { kind: "file" | "terminal" }>
  | Extract<DesktopTabDescriptor, { kind: "file" | "diff" }>
  | ({ kind: "terminal" } & TerminalCreateOptions);

export class DesktopTabs {
  private active?: DesktopSplitsEntry;
  descriptors = $state.raw<Record<TabID, DesktopTabDescriptor>>({});
  pending?: PendingTab;

  constructor(private readonly scheduleSave: () => void) {}

  activate(entry: DesktopSplitsEntry) {
    this.active = entry;
    this.descriptors = entry.descriptors;
  }

  // SplitsController invokes didCreateTab synchronously, including during split and undo.
  creating<T>(request: PendingTab, create: () => T): T {
    const previous = this.pending;
    this.pending = request;
    try {
      return create();
    } finally {
      this.pending = previous;
    }
  }

  set(entry: DesktopSplitsEntry, id: TabID, descriptor: DesktopTabDescriptor) {
    if (entry.disposed) return;
    entry.descriptors = { ...entry.descriptors, [id]: descriptor };
    this.changed(entry);
  }

  remove(entry: DesktopSplitsEntry, id: TabID) {
    if (entry.disposed) return;
    const { [id]: _removed, ...next } = entry.descriptors;
    entry.descriptors = next;
    this.changed(entry);
  }

  changed(entry: DesktopSplitsEntry) {
    if (this.active === entry) {
      this.descriptors = entry.descriptors;
      this.scheduleSave();
    }
  }
}
