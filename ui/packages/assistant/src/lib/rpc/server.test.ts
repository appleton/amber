import type { AssistantMessage } from "@camber/rpc/assistant";
import { describe, type Mock, type MockInstance } from "vitest";
import {
  SET_CURRENT_CONVERSATION_EVENT,
  type WebViewRPCResponseSender,
  WebviewRPCServer,
} from "./server";

describe("client", () => {
  let server: WebviewRPCServer;
  let conversationStream: Record<keyof NonNullable<WebviewRPCServer["conversationStream"]>, Mock>;
  let addEventListener: Mock;
  let removeEventListener: Mock;
  let send: MockInstance<WebViewRPCResponseSender>;
  const handleAuthenticateUpdate = vi.fn();
  let localInferenceRepo: { applyDidChange: Mock };
  let assistantTerminals: {
    terminalDidOpen: Mock;
    terminalDidUpdate: Mock;
    terminalDidWrite: Mock;
    terminalDidExit: Mock;
    terminalDidClose: Mock;
  };

  beforeEach(async () => {
    conversationStream = {
      conversationDisconnected: vi.fn(),
      conversationOverviewDidChange: vi.fn(),
      conversationDebugDidChange: vi.fn(),
      conversationAgentDidChange: vi.fn(),
      conversationDidAppend: vi.fn(),
      conversationResyncRequired: vi.fn(),
    };
    addEventListener = vi.fn();
    removeEventListener = vi.fn();
    handleAuthenticateUpdate.mockClear();
    localInferenceRepo = { applyDidChange: vi.fn() };
    assistantTerminals = {
      terminalDidOpen: vi.fn(),
      terminalDidUpdate: vi.fn(),
      terminalDidWrite: vi.fn(),
      terminalDidExit: vi.fn(),
      terminalDidClose: vi.fn(),
    };

    server = new WebviewRPCServer(
      { addEventListener, removeEventListener },
      (_command, _payload) => {}, // We intercept calls for the test
      {} as any, // appState
      {} as any, // contextRepo
      assistantTerminals,
      { agents: { handleAuthenticateUpdate } } as any,
      undefined,
      undefined,
      undefined,
      undefined,
      localInferenceRepo as any,
      undefined,
      conversationStream,
    );

    send = vi.spyOn(server, "sendMessage");
  });

  describe(".constructor", () => {
    it("sets up an event listener", () => {
      expect(addEventListener).toHaveBeenCalledWith("message", expect.anything());
    });
  });

  describe(".dispose", () => {
    it("removes the listener", () => {
      const handler = addEventListener.mock.calls[0][1];
      server.dispose();
      expect(removeEventListener).toHaveBeenCalledWith("message", handler);
    });
  });

  describe(".route", () => {
    it("ignores host notifications forged by an embedded frame", async () => {
      const iframe = document.createElement("iframe");
      document.body.append(iframe);
      try {
        expect(iframe.contentWindow).not.toBeNull();
        await server.route({
          source: iframe.contentWindow,
          data: {
            command: "localInferenceDidChange",
            payload: [
              {
                state: {
                  modelsDirectory: "/tmp/models",
                  catalog: [],
                  runtime: { supported: true, status: "stopped", agentServer: "local" },
                },
              },
            ],
            requestId: "forged",
          },
        });
        expect(localInferenceRepo.applyDidChange).not.toHaveBeenCalled();
        expect(send).not.toHaveBeenCalled();
      } finally {
        iframe.remove();
      }
    });

    it("skips when no handler is configured", async () => {
      await server.route({ data: {} } as MessageEvent<AssistantMessage>);
      expect(send).not.toHaveBeenCalled();
    });

    it("acknowledges an owned row after application and reports a rejected row", async () => {
      const delivery = {
        subscriptionId: "dc1c788a-39f3-4c32-ab95-5599f26afc48",
        event: {
          conversationId: "chat",
          seq: 1,
          at: "2026-01-01T00:00:00Z",
          kind: "turnStarted" as const,
          data: { turnId: "turn" },
        },
      };
      const append = (requestId: string) =>
        server.route({
          data: { command: "conversationDidAppend", payload: [delivery], requestId },
        });
      conversationStream.conversationDidAppend.mockImplementationOnce(() => {
        expect(send).not.toHaveBeenCalled();
      });
      await append("applied");
      expect(conversationStream.conversationDidAppend).toHaveBeenCalledWith(delivery);
      expect(send).toHaveBeenCalledWith("conversationDidAppend", {
        requestId: "applied",
        response: undefined,
      });
      conversationStream.conversationDidAppend.mockImplementationOnce(() => {
        throw new Error("stale cursor");
      });
      await append("failed");
      expect(send).toHaveBeenCalledWith("conversationDidAppend", {
        requestId: "failed",
        error: expect.objectContaining({ message: "stale cursor" }),
      });
      const reset = { subscriptionId: delivery.subscriptionId };
      await server.route({
        data: { command: "conversationResyncRequired", requestId: "reload", payload: [reset] },
      });
      expect(conversationStream.conversationResyncRequired).toHaveBeenCalledWith(reset);
    });

    it("applies local inference notifications to the injected repository", async () => {
      const params = {
        state: {
          modelsDirectory: "/tmp/models",
          catalog: [],
          runtime: {
            supported: true,
            status: "stopped",
            agentServer: "local",
          },
        },
      };

      await server.route({
        data: {
          command: "localInferenceDidChange",
          payload: [params],
          requestId: "local-inference",
        },
      });

      expect(localInferenceRepo.applyDidChange).toHaveBeenCalledWith(params);
      expect(send).toHaveBeenCalledWith("localInferenceDidChange", {
        requestId: "local-inference",
        response: undefined,
      });
    });

    it("hands agent server store changes to the runtime's subscribers", async () => {
      const { onACPAgentServersDidChange } = await import("@camber/features/acp");
      const listener = vi.fn();
      const stop = onACPAgentServersDidChange(listener);
      try {
        await server.route({
          data: { command: "acpAgentServersDidChange", payload: [], requestId: "agent-servers" },
        });
      } finally {
        stop();
      }
      expect(listener).toHaveBeenCalledTimes(1);
    });

    it("routes terminal metadata updates to the injected terminal repository", async () => {
      const update = {
        terminalId: "terminal-1",
        title: "npm test",
        cwd: "/repo/packages/features",
      };

      await server.route({
        data: {
          command: "assistantTerminalDidUpdate",
          payload: [update],
          requestId: "terminal-update-1",
        },
      });

      expect(assistantTerminals.terminalDidUpdate).toHaveBeenCalledWith(update);
      expect(send).toHaveBeenCalledWith("assistantTerminalDidUpdate", {
        requestId: "terminal-update-1",
      });
    });

    it("broadcasts a host conversation selection as a window event", async () => {
      const received: CustomEvent[] = [];
      const listener = (event: Event) => received.push(event as CustomEvent);
      window.addEventListener(SET_CURRENT_CONVERSATION_EVENT, listener);
      try {
        await server.route({
          data: {
            command: "setCurrentConversation",
            payload: ["conversation-9"],
            requestId: "set-current-conversation-1",
          },
        });
      } finally {
        window.removeEventListener(SET_CURRENT_CONVERSATION_EVENT, listener);
      }

      expect(received).toHaveLength(1);
      expect(received[0].detail).toEqual({ conversationId: "conversation-9" });
    });

    it("removes a project for the desktop app request and reports missing repositories", async () => {
      await server.route({
        data: { command: "removeProject", payload: ["/repo"], requestId: "remove-1" },
      });
      expect(send).toHaveBeenCalledWith("removeProject", {
        requestId: "remove-1",
        error: expect.objectContaining({ message: "This window cannot remove projects" }),
      });

      const order: string[] = [];
      const desktop = new WebviewRPCServer(
        { addEventListener: vi.fn(), removeEventListener: vi.fn() },
        () => {},
        {} as any,
        {} as any,
        {} as any,
        {} as any,
        undefined,
        undefined,
        { removeProject: async (path: string) => void order.push(`remove:${path}`) } as any,
        { refresh: async () => void order.push("refresh") } as any,
        undefined,
        { closeProject: async (path: string) => void order.push(`close:${path}`) },
      );
      const desktopSend = vi.spyOn(desktop, "sendMessage");
      await desktop.route({
        data: { command: "removeProject", payload: ["/repo"], requestId: "remove-2" },
      });
      expect(order).toEqual(["remove:/repo", "close:/repo", "refresh"]);
      expect(desktopSend).toHaveBeenCalledWith("removeProject", {
        requestId: "remove-2",
        response: undefined,
      });
    });

    it("routes authentication progress to its agent", async () => {
      const params = { authUri: "https://example.test/device" };
      await server.route({
        data: {
          command: "jsonrpcNotify",
          requestId: "auth",
          payload: [{ agentServer: "test", message: { method: "authenticate/update", params } }],
        },
      });
      expect(handleAuthenticateUpdate).toHaveBeenCalledExactlyOnceWith(params, "test");
    });
  });
});
