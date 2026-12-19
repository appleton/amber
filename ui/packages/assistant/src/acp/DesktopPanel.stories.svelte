<script module lang="ts">
  import { defineMeta } from "@storybook/addon-svelte-csf";
  import { expect, waitFor } from "storybook/test";
  import DesktopPanel from "./DesktopPanel.svelte";
  import type { ComponentProps } from "svelte";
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
  function createMockHostRequestHandler(cliTurn = false) {
    const cliId = "cli-conversation";
    const turnId = "cli-turn";
    const binding = {
      agentServer: "poolside",
      legId: "leg",
      sessionId: "cli-session",
      cwd: "/",
      workingDirectories: ["/"],
    };
    const title = "CLI fixture conversation";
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
      capabilities: { mcp: false, steer: cliTurn, goal: false, rename: false, delete: false },
    };
    const conversations = cliTurn
      ? [
          {
            ...binding,
            id: cliId,
            title,
            workspacePath: "CHAT",
            updatedAt: new Date().toISOString(),
            active: true,
          },
        ]
      : [];
    const makeEvent = (conversationId: string, kind: string, data: unknown) => ({
      conversationId,
      seq: ++seq,
      at: new Date().toISOString(),
      kind,
      data,
    });
    function append(conversationId: string, kind: string, data: unknown) {
      const event = makeEvent(conversationId, kind, data);
      for (const [subscriptionId, id] of subscriptions) {
        if (id !== conversationId) continue;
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
      return event.seq;
    }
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
        case "showDesktopContextMenu":
          await expect(args[0].items).toEqual(
            expect.arrayContaining([expect.objectContaining({ label: "Steer" })]),
          );
          return "interrupt-and-send-now";
        case "jsonrpc":
          if (args[0].startsWith("camber/acp/"))
            throw new Error("Owned shell requested " + args[0]);
          switch (args[0]) {
            case "camber/conversation/overview":
              return { revision: 1, summaries: [], pending: [], agentStates: [agentState] };
            case "camber/conversation/agent/state":
            case "camber/conversation/agent/refreshConfig":
              return agentState;
            case "camber/conversation/open":
              return {
                binding: cliTurn && args[1].conversationId === cliId ? binding : null,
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
              const events =
                cliTurn && conversationId === cliId && !seq
                  ? [
                      makeEvent(cliId, "sessionBound", binding),
                      makeEvent(cliId, "turnStarted", { turnId }),
                      makeEvent(cliId, "userMessage", {
                        turnId,
                        commandId: "cli",
                        messageId: "cli",
                        dispatch: "start",
                        text: "Started from CLI",
                        content: [{ type: "text", text: "Started from CLI" }],
                      }),
                    ]
                  : [];
              return {
                storeId: "fixture",
                subscriptionId,
                headSeq: events.at(-1)?.seq ?? args[1].afterSeq,
                revision: 1,
                events,
              };
            }
            case "camber/conversation/activateSubscription":
            case "camber/conversation/setPresence":
              return {};
            case "camber/conversation/unsubscribe":
              subscriptions.delete(args[1].subscriptionId);
              return {};
            case "camber/conversation/sendBlocks": {
              const { conversationId, commandId, text, content, dispatch } = args[1];
              if (cliTurn) {
                expect(conversationId).toBe(cliId);
                expect(dispatch).toBe(text === "Queue from desktop" ? "queue" : "steer");
                if (dispatch === "steer") {
                  expect(args[1].turnId).toBe(turnId);
                  return {
                    commandId,
                    seq: append(cliId, "userMessage", {
                      turnId,
                      commandId,
                      messageId: commandId,
                      dispatch,
                      text,
                      content,
                    }),
                  };
                }
                return {
                  commandId,
                  seq: append(cliId, "queueChanged", {
                    action: "added",
                    commandId,
                    itemId: commandId,
                    text,
                    content,
                    revision: 1,
                  }),
                };
              }
              const localTurnId = "first";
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
                ["turnStarted", { turnId: localTurnId }],
                [
                  "userMessage",
                  {
                    turnId: localTurnId,
                    commandId,
                    dispatch: "start",
                    text,
                    content,
                    messageId: commandId,
                  },
                ],
                ["turnEnded", { turnId: localTurnId, status: "completed" }],
              ]) {
                append(conversationId, kind as string, data);
              }
              return { commandId, seq };
            }
            case "camber/conversation/cancelTurn": {
              const { conversationId, commandId, queuePolicy } = args[1];
              expect(conversationId).toBe(cliId);
              expect(args[1].turnId).toBe(turnId);
              expect(queuePolicy).toBe("drain");
              return {
                commandId,
                seq: append(cliId, "turnEnded", { turnId, status: "cancelled" }),
              };
            }
            case "camber/acpNav/list":
              return { projects: [], conversations };
            case "camber/acpNav/listAgentServers":
              return {
                defaultAgentServer: "poolside",
                agentServers: { poolside: { type: "custom", command: "fixture" } },
              };
            case "camber/acpNav/createChat":
              return { path: "/" };
            case "camber/acpNav/getConfigCache":
              return {};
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
  function cliTurnArgs(
    desktopSteerWithEnter: boolean,
  ): Partial<ComponentProps<typeof DesktopPanel>> {
    const environment = {
      ...mockInitialState.environment,
      assistantHost: "desktop",
      operatingSystem: "darwin",
      desktopSteerWithEnter,
    };
    return {
      rpcHostRequestHandler: createMockHostRequestHandler(true),
      rpcWebViewResponseHandler: createMockWebViewResponseHandler(),
      webviewRpcListener: createMockWebviewRpcListener(),
      initialState: { ...mockInitialState, environment },
      conversationCapability: { mode: "owned", protocolVersion: 2, storeId: "fixture" },
    };
  }

  const playCliTurn =
    (desktopSteerWithEnter: boolean): NonNullable<ComponentProps<typeof Story>["play"]> =>
    async ({ canvas, userEvent }) => {
      await userEvent.click(await canvas.findByText("CLI fixture conversation"));
      await expect(await canvas.findByText("Started from CLI")).toBeVisible();
      // Background workspace tabs keep their editors mounted. Target the visible composer.
      const editor = await canvas.findByRole("combobox");
      const text = desktopSteerWithEnter ? "Steer from desktop" : "Queue from desktop";
      await userEvent.type(editor, text);
      const submit = await canvas.findByRole("button", {
        name: desktopSteerWithEnter ? "Steer" : "Enqueue",
      });
      await expect(submit).toBeEnabled();
      await userEvent.keyboard("{Enter}");
      await expect(await canvas.findByText(text, { selector: ".user-bubble *" })).toBeVisible();

      if (!desktopSteerWithEnter) {
        await userEvent.type(editor, "Steer with menu");
        const enqueue = await canvas.findByRole("button", { name: "Enqueue" });
        await userEvent.pointer({ target: enqueue, keys: "[MouseRight]" });
        await expect(
          await canvas.findByText("Steer with menu", { selector: ".user-bubble *" }),
        ).toBeVisible();
      }

      await userEvent.click(canvas.getByRole("button", { name: "Stop" }));
      await waitFor(() => expect(canvas.queryByRole("button", { name: "Stop" })).toBeNull());
    };
</script>

<Story
  name="DesktopPanel integration test - hello world"
  args={{
    rpcHostRequestHandler: createMockHostRequestHandler(),
    rpcWebViewResponseHandler: createMockWebViewResponseHandler(),
    webviewRpcListener: createMockWebviewRpcListener(),
    initialState: mockInitialState,
    conversationCapability: { mode: "owned", protocolVersion: 2, storeId: "fixture" },
  }}
/>

<Story
  name="Owned desktop prompt"
  args={{
    rpcHostRequestHandler: createMockHostRequestHandler(),
    rpcWebViewResponseHandler: createMockWebViewResponseHandler(),
    webviewRpcListener: createMockWebviewRpcListener(),
    initialState: mockInitialState,
    conversationCapability: { mode: "owned", protocolVersion: 2, storeId: "fixture" },
  }}
/>

<Story
  name="Queue and steer during a CLI turn"
  args={cliTurnArgs(false)}
  play={playCliTurn(false)}
/>
<Story
  name="Steer with Enter during a CLI turn"
  args={cliTurnArgs(true)}
  play={playCliTurn(true)}
/>
