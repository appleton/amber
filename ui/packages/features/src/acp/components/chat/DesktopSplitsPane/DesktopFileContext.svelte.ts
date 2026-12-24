import type { AttachedFile } from "@camber/rpc";
import type { TabID } from "@camber/splits";
import type { getContextRepoContext } from "../../../../context";
import { normalizeWorkspacePath } from "../../../prompt/menus/files/fileSearch";
import type { DesktopSplitsEntry, DesktopTabDescriptor } from "./desktopSplitsCache";

export class DesktopFileContext {
  private revision = $state(0);
  private counter = 0;
  private readonly order = new Map<TabID, number>();
  private readonly files = new Map<string, AttachedFile>();

  constructor(private readonly repo: ReturnType<typeof getContextRepoContext>) {}

  update(descriptor: DesktopTabDescriptor | undefined, file: AttachedFile) {
    if (descriptor?.kind !== "file") return;
    const path = file.path || descriptor.path;
    this.files.set(normalizeWorkspacePath(path), { ...file, path });
    this.invalidate();
  }

  view(id: TabID) {
    this.order.set(id, ++this.counter);
    this.invalidate();
  }

  remove(id: TabID) {
    this.order.delete(id);
  }

  invalidate() {
    this.revision++;
  }

  sync(
    entry: DesktopSplitsEntry | undefined,
    descriptors: Record<TabID, DesktopTabDescriptor>,
    rightVisible: boolean,
    bottomVisible: boolean,
  ) {
    // Split controller selection changes are reported through delegate callbacks.
    void this.revision;
    const controllers = entry ? [entry.mainController] : [];
    if (entry && rightVisible) controllers.push(entry.rightSidebarController);
    if (entry && bottomVisible) controllers.push(entry.bottomPanelController);
    const active: AttachedFile[] = [];
    let recent: AttachedFile | undefined;
    let latest = 0;
    for (const controller of controllers) {
      for (const { selectedTabId } of controller.layoutSnapshot().panes) {
        if (!selectedTabId) continue;
        const descriptor = descriptors[selectedTabId];
        if (descriptor?.kind !== "file") continue;
        const file = this.files.get(normalizeWorkspacePath(descriptor.path)) ?? {
          path: descriptor.path,
        };
        active.push(file);
        const order = this.order.get(selectedTabId) ?? 0;
        if (order >= latest) {
          latest = order;
          recent = file;
        }
      }
    }
    this.repo.setActiveFiles(active);
    if (recent) this.repo.setRecentFile(recent);
    else this.repo.clearRecentFile();
  }
}
