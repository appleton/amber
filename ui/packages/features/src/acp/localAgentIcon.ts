import { CAMBER_MARK_PATH } from "@camber/components/icon/camber-mark";
import { registryIconUrl, type ACPRegistryAgent } from "./agentRegistry";

// These SVGs are used as CSS masks and rasterized for native menus.
function brandMark(): string {
  return `<path d="${CAMBER_MARK_PATH}" fill="none" stroke="#000" stroke-width="2.5" stroke-linecap="round" stroke-linejoin="round"/>`;
}

const CAMBER_ROUNDEL_ICON_SVG = [
  '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16">',
  brandMark(),
  "</svg>",
].join("");

export const CAMBER_ROUNDEL_ICON_URL = `data:image/svg+xml,${encodeURIComponent(CAMBER_ROUNDEL_ICON_SVG)}`;

export function agentServerIconUrl(
  agentServer: string,
  agent: Pick<ACPRegistryAgent, "icon"> | null | undefined,
): string | undefined {
  return agent ? registryIconUrl(agent) : undefined;
}
