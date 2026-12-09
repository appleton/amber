import type { RemoteWorkspaceTarget } from "@camber/features/acp";

type WorkspaceOpener = (hostId: string, target: RemoteWorkspaceTarget) => Promise<void>;
let openSurface: WorkspaceOpener | undefined;

export function setRemoteWorkspaceOpener(open: WorkspaceOpener): () => void {
  openSurface = open;
  return () => {
    if (openSurface === open) openSurface = undefined;
  };
}

export async function openRemoteWorkspace(hostId: string, target: RemoteWorkspaceTarget) {
  if (!openSurface) throw new Error("The remote workspace surface is unavailable.");
  await openSurface(hostId, target);
}
