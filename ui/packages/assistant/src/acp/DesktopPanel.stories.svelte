<script module lang="ts">
  import { defineMeta } from "@storybook/addon-svelte-csf";
  import { expect, waitFor } from "storybook/test";
  import DesktopPanel from "./DesktopPanel.svelte";
  import type { RPCError } from "@camber/rpc/generics";

  const { Story } = defineMeta({
    component: DesktopPanel,
    play: async ({ canvas, step, userEvent }) => {
      await step("send a prompt", async () => {
        const testMessage = "Hello from integration test!";

        const promptEditor = await canvas.findByTestId("prompt-input");
        await userEvent.click(promptEditor);

        await userEvent.type(promptEditor, testMessage);

        await userEvent.keyboard("{Enter}");

        await waitFor(async () =>
          expect(
            await canvas.findByText(testMessage, { selector: ".user-bubble *" }),
          ).toBeVisible(),
        );
      });
    },
  });

  // Create mock RPC handlers for Storybook
  function createMockHostRequestHandler(owned = false) {
    const subscriptions = new Map<string, string>();
    let seq = 0;
    const agentState = {
      agentServer: "poolside",
      revision: 1,
      readiness: "ready",
      options: [],
      modes: null,
      authMethods: [],
      availableCommands: [],
      capabilities: { mcp: false, steer: false, goal: false, rename: false, delete: false },
    };
    const conversations = new Map<string, object>();
    return async (method: string, args: any) => {
      console.log("📞 RPC Call:", method, args);

      switch (method) {
        case "getConfiguration":
          return {
            uri: "https://api.poolsi.de",
            themeOverride: null,
            wrapLines: false,
            showMermaidDiagrams: false,
            boolFeatures: {},
            fontLigatures: false,
          };
        case "getContext":
          return {
            workspaces: [
              {
                path: "/test/workspace",
                name: "test-workspace",
                index: 0,
              },
            ],
            activeFile: {
              path: "/test/workspace/test.ts",
              content: "console.log('test');",
              selection: [0, 10],
              selectedCode: "console.log",
            },
          };
        case "jsonrpc":
          if (owned && args[0].startsWith("camber/acp/"))
            throw new Error("Owned shell requested " + args[0]);
          switch (args[0]) {
            case "camber/conversation/overview":
              return { revision: 1, summaries: [], pending: [], agentStates: [agentState] };
            case "camber/conversation/agent/state":
            case "camber/conversation/agent/refreshConfig":
              return agentState;
            case "camber/conversation/open":
              return {
                binding: null,
                readOnly: false,
                revision: 0,
                state: {
                  loadState: "idle",
                  historyState: "empty",
                  readOnly: false,
                  capabilities: agentState.capabilities,
                },
              };
            case "camber/conversation/subscribeV2": {
              const { conversationId, subscriptionId } = args[1];
              subscriptions.set(subscriptionId, conversationId);
              return { storeId: "fixture", subscriptionId, headSeq: 0, revision: 1, events: [] };
            }
            case "camber/conversation/activateSubscription":
            case "camber/conversation/setPresence":
              return {};
            case "camber/conversation/unsubscribe":
              subscriptions.delete(args[1].subscriptionId);
              return {};
            case "camber/conversation/sendBlocks": {
              const { conversationId, commandId, text, content } = args[1];
              const turnId = "first";
              for (const [kind, data] of [
                [
                  "sessionBound",
                  {
                    agentServer: "poolside",
                    legId: "leg",
                    sessionId: "story",
                    cwd: "/",
                    workingDirectories: ["/"],
                  },
                ],
                ["turnStarted", { turnId }],
                [
                  "userMessage",
                  { turnId, commandId, dispatch: "start", text, content, messageId: commandId },
                ],
                ["turnEnded", { turnId, status: "completed" }],
              ]) {
                const event = {
                  conversationId,
                  seq: ++seq,
                  at: new Date().toISOString(),
                  kind,
                  data,
                };
                for (const [subscriptionId, id] of subscriptions)
                  if (id === conversationId)
                    window.dispatchEvent(
                      new MessageEvent("message", {
                        data: {
                          command: "conversationDidAppend",
                          payload: [{ subscriptionId, event }],
                          requestId: crypto.randomUUID(),
                        },
                      }),
                    );
              }
              return { commandId, seq };
            }
            case "camber/acpNav/list":
              return { projects: [], conversations: [...conversations.values()] };
            case "camber/acpNav/upsertConversation": {
              const row = args[1].conversation;
              conversations.set(row.id, row);
              return { projects: [], conversations: [...conversations.values()] };
            }
            case "camber/acpNav/listAgentServers":
              return {
                defaultAgentServer: "poolside",
                agentServers: { poolside: { type: "custom", command: "fixture" } },
              };
            case "camber/acpNav/getConfigCache":
              return {};
            case "camber/acp/approvals/list":
              return { pending: [] };
            case "camber/acp/initialize":
              return { protocolVersion: 1, agentCapabilities: {}, authMethods: [] };
            case "camber/acp/session/new":
              return { sessionId: crypto.randomUUID() };
            case "camber/acp/session/prompt":
              return { stopReason: "end_turn" };
            case "camber/getUserConfig":
              return {
                settingsFilePaths: [],
              };
            default:
              return undefined;
          }
        case "ready":
          return undefined;
        case "promptModel":
          console.log("🚀 SUCCESS: promptModel called in Storybook!", args);
          return { promptId: "prompt-123" };
        case "getPromptContext":
          return [];
        default:
          console.log("⚠️ Unhandled RPC method:", method);
          return undefined;
      }
    };
  }

  function createMockWebViewResponseHandler() {
    return (command: string, response: { requestId: string; response?: any; error?: RPCError }) => {
      console.log("📤 WebView Response:", command, response);
    };
  }

  function createMockWebviewRpcListener() {
    return {
      addEventListener: (type: string, listener: EventListener) => {
        window.addEventListener(type, listener);
      },
      removeEventListener: (type: string, listener: EventListener) => {
        window.removeEventListener(type, listener);
      },
    };
  }

  const mockInitialState = {
    accessToken: "ps-fake-token-123",
    isAuthenticated: true,
    environment: {
      assistantEnv: "development" as const,
      assistantHost: "storybook",
      assistantHostVersion: "1.0.0",
      assistantVersion: "1.0.0",
      capabilities: {
        demo: false,
        header: false,
        fileContext: true,
        customUI: false,
        hostClipboardWrite: false,
        runTerminalCommands: false,
      },
    },
  };
</script>

<Story
  name="DesktopPanel integration test - hello world"
  args={{
    rpcHostRequestHandler: createMockHostRequestHandler(),
    rpcWebViewResponseHandler: createMockWebViewResponseHandler(),
    webviewRpcListener: createMockWebviewRpcListener(),
    initialState: mockInitialState,
  }}
/>

<Story
  name="Owned desktop prompt"
  args={{
    rpcHostRequestHandler: createMockHostRequestHandler(true),
    rpcWebViewResponseHandler: createMockWebViewResponseHandler(),
    webviewRpcListener: createMockWebviewRpcListener(),
    initialState: mockInitialState,
    conversationCapability: { mode: "owned", protocolVersion: 2, storeId: "fixture" },
  }}
/>
