import { CAMBER_MARK_PATH } from "@camber/components/icon/camber-mark";
import { describe, expect, it } from "vitest";
import { ACP_AGENT_REGISTRY_URL } from "./agentRegistry";
import { DEFAULT_AGENT_SERVER } from "./agentServers";
import { CAMBER_ROUNDEL_ICON_URL, agentServerIconUrl } from "./localAgentIcon";

describe("agent icons", () => {
  it("resolves registry icons for ordinary agent servers", () => {
    expect(agentServerIconUrl("codex", { icon: "agent.svg" })).toBe(
      new URL("agent.svg", ACP_AGENT_REGISTRY_URL).toString(),
    );
    expect(agentServerIconUrl("local", undefined)).toBeUndefined();
    expect(agentServerIconUrl("custom", undefined)).toBeUndefined();
  });

  it("uses the ACP registry icon for Poolside", () => {
    expect(agentServerIconUrl(DEFAULT_AGENT_SERVER, { icon: "poolside.svg" })).toBe(
      new URL("poolside.svg", ACP_AGENT_REGISTRY_URL).toString(),
    );
    expect(agentServerIconUrl(DEFAULT_AGENT_SERVER, undefined)).toBeUndefined();
  });

  it("uses the Amber chevron for Amber's monochrome mark", () => {
    const svg = decodeSvg(CAMBER_ROUNDEL_ICON_URL);
    expect(svg).toContain('viewBox="0 0 16 16"');
    expect(svg).toContain(CAMBER_MARK_PATH);
    expect(svg).toContain('stroke-linejoin="round"');
    expect(svg).not.toContain("badge-hole");
  });
});

function decodeSvg(url: string): string {
  return decodeURIComponent(url.replace("data:image/svg+xml,", ""));
}
