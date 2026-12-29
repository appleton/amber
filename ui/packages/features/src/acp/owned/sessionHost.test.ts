import type { ContentBlock } from "@agentclientprotocol/sdk";
import * as api from "@camber/helperapi";
import { get, writable } from "svelte/store";
import { describe, expect, it, vi } from "vitest";
import type { PublicAgentRepository, PublicSession } from "../features/session/public";
import { appState } from "../hostAdapter";
import { firstPrompt } from "./sessionHost";

describe("first prompt host context", () => {
  it.each(["claude-native", "claude-acp", "custom-claude"])(
    "uses system context for every %s message shape",
    async (agentServer) => {
      const agents = {
        promptCapabilitiesFor: () => ({ embeddedContext: true }),
      } as unknown as PublicAgentRepository;
      const scope = { api, appState: writable(get(appState)) };
      const session = { agentServer, cwd: "/repo/worktree", isChat: false } as PublicSession;
      const messages: ContentBlock[][] = [
        [{ type: "text", text: "hello" }],
        [{ type: "text", text: "/help" }],
        [
          { type: "text", text: "look" },
          { type: "image", mimeType: "image/png", data: "YQ==" },
        ],
      ];
      for (const content of messages) {
        const result = await firstPrompt(scope, agents, () => true, session, content);
        expect(result.content).toEqual(content);
        expect(result.newSessionMeta?.useHostContext).toBe(true);
      }
    },
  );

  it("keeps embedded context for other agents", async () => {
    const agents = {
      promptCapabilitiesFor: vi.fn(() => ({ embeddedContext: true })),
    } as unknown as PublicAgentRepository;
    const result = await firstPrompt(
      { api, appState: writable(get(appState)) },
      agents,
      undefined,
      { agentServer: "other", cwd: "/repo", isChat: false } as PublicSession,
      [{ type: "text", text: "hello" }],
    );
    expect(result.content).toHaveLength(2);
    expect(result.content[1]?.type).toBe("resource");
    expect(result.newSessionMeta).toBeUndefined();
  });
});
