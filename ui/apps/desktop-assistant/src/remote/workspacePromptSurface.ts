import type { RemotePaneTarget, RemoteWorkspaceTarget } from "@camber/features/acp";

type PaneOpener = (
  hostId: string,
  target: RemotePaneTarget,
  anchor?: HTMLElement,
  onHeight?: (height: number, expanded: boolean) => void,
) => Promise<void>;
let openSurface: PaneOpener | undefined;

export function setRemoteWorkspaceOpener(open: PaneOpener): () => void {
  openSurface = open;
  return () => {
    if (openSurface === open) openSurface = undefined;
  };
}

export async function openRemoteWorkspace(hostId: string, target: RemoteWorkspaceTarget) {
  if (!openSurface) throw new Error("The remote workspace surface is unavailable.");
  await openSurface(hostId, target);
}

export async function openRemoteAgentSettings(hostId: string) {
  if (!openSurface) throw new Error("The remote Agents settings surface is unavailable.");
  await openSurface(hostId, { agentSettings: true });
}

export async function signInRemoteAgent(
  hostId: string,
  agentServer: string,
  anchor: HTMLElement,
  onHeight: (height: number, expanded: boolean) => void,
) {
  if (!openSurface) throw new Error("The remote sign-in surface is unavailable.");
  await openSurface(hostId, { agentSettings: true, signInAgent: agentServer }, anchor, onHeight);
}
