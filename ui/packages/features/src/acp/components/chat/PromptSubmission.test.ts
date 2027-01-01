import { fireEvent, render, screen } from "@testing-library/svelte";
import { get } from "svelte/store";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ownedSessionFixture } from "../../features/testSupport/ownedSession";
import { appState } from "../../hostAdapter";
import AnnotationsHarness from "./annotations/AnnotationsHarness.test.svelte";
import Prompt from "./Prompt.svelte";

const mocks = vi.hoisted(() => {
  const chatSession = {
    activeAgentServer: "poolside",
    canChangeAgent: false,
    canEnqueuePrompt: false,
    canSteerPrompt: false,
    configOptions: [] as { id: string; currentValue: string | boolean }[],
    draftModeId: undefined as string | undefined,
    conversationId: "conversation-1",
    ensureDraftPersisted: vi.fn(),
    isChat: false,
    isPrompting: false,
    isRemoteWorking: false,
    isSending: false,
    isSessionSetupPending: false,
    enqueuePrompt: vi.fn(),
    pendingConversationId: "conversation-1" as string | null,
    pendingSessionCwd: "/workspace",
    promptContentOptions: { supportsEmbeddedContext: false, supportsImages: false },
    promptFocusRequested: false,
    send: vi.fn(async () => {
      chatSession.isSending = true;
      return "session-1";
    }),
    steerPrompt: vi.fn().mockResolvedValue(undefined),
    sessionAgentServer: null,
    sessionInfo: null,
  };

  return {
    chatSession,
    context: {
      activeFiles: [],
      asPromptContentBlocks: vi.fn<() => import("@agentclientprotocol/sdk").ContentBlock[]>(
        () => [],
      ),
      reset: vi.fn(),
    },
    conversations: {
      setDraftPromptPresence: vi.fn(),
      setDraftTitle: vi.fn(),
    },
    registry: {
      getAgent: vi.fn(),
    },
    keybindings: {
      register: vi.fn(),
    },
  };
});

vi.mock("@camber/components/prompt", async () => ({
  Root: (await import("./PromptSubmit.test.svelte")).default,
}));
vi.mock("../../features/ChatSessionScope.svelte", async (original) => ({
  ...(await original<typeof import("../../features/ChatSessionScope.svelte")>()),
  getACPChatSessionScope: () => mocks.chatSession,
}));
vi.mock("../../features/ConversationRepository.svelte", () => ({
  getACPConversationRepo: () => mocks.conversations,
}));
vi.mock("../../features/AgentRegistryRepository.svelte", () => ({
  getACPAgentRegistryRepo: () => mocks.registry,
}));
vi.mock("../../../context", () => ({
  setPromptContextRepo: () => mocks.context,
}));
vi.mock("../../../keybindings", () => ({
  getKeybindingService: () => mocks.keybindings,
  withShortcut: (label: string) => `${label} (⌘.)`,
}));

describe("ACP Prompt submission", () => {
  beforeEach(() => {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    vi.clearAllMocks();
    mocks.chatSession.activeAgentServer = "poolside";
    mocks.chatSession.configOptions = [];
    mocks.chatSession.draftModeId = undefined;
    mocks.chatSession.isSessionSetupPending = false;
    mocks.chatSession.isChat = false;
    mocks.chatSession.canEnqueuePrompt = false;
    mocks.chatSession.canSteerPrompt = false;
    mocks.chatSession.isPrompting = false;
    mocks.chatSession.isSending = false;
    mocks.chatSession.pendingConversationId = "conversation-1";
    mocks.registry.getAgent.mockReturnValue(undefined);
    mocks.keybindings.register.mockReturnValue(vi.fn());
    const currentAppState = get(appState);
    appState.set({
      ...currentAppState,
      environment: { ...currentAppState.environment, desktopSteerWithEnter: false },
    });
  });

  it.each(["send", "queue", "steer", "route", "rejected"])(
    "includes an annotation exactly once on %s",
    async (mode) => {
      const { annotations } = render(AnnotationsHarness, { props: { draftKey: mode } }).component;
      const draft = annotations.draft;
      const route = vi.fn().mockResolvedValue(undefined);
      const active = mode === "queue" || mode === "steer";
      mocks.chatSession.isPrompting = active;
      mocks.chatSession.canEnqueuePrompt = active;
      mocks.chatSession.canSteerPrompt = mode === "steer";
      if (mode === "steer")
        appState.update((s) => ({
          ...s,
          environment: { ...s.environment, desktopSteerWithEnter: true },
        }));
      if (mode === "rejected") mocks.chatSession.send.mockRejectedValueOnce(new Error("blocked"));
      render(Prompt, {
        props: {
          annotations,
          draftKey: mode,
          onRouteFirstSubmit: mode === "route" ? route : undefined,
        },
      });
      annotations.select({
        id: "1",
        highlightedText: "keep",
      });
      await annotations.commit("why?", true);
      await vi.advanceTimersByTimeAsync(0);
      const action =
        mode === "steer"
          ? mocks.chatSession.steerPrompt
          : active
            ? mocks.chatSession.enqueuePrompt
            : mode === "route"
              ? route
              : mocks.chatSession.send;
      expect(action).toHaveBeenCalledOnce();
      const first = action.mock.calls[0]![0];
      expect(typeof first === "string" ? first : first.text).toBe("why?");
      expect(JSON.stringify(action.mock.calls[0])).toContain(JSON.stringify("> keep\n\nwhy?"));
      expect(draft.items).toHaveLength(mode === "rejected" ? 1 : 0);
    },
  );
  afterEach(() => {
    vi.useRealTimers();
  });

  it.each([false, true])(
    "persists the first input on the owning host (routed=%s)",
    async (routed) => {
      render(Prompt, {
        props: {
          draftKey: "first-input",
          onRouteFirstSubmit: routed ? vi.fn() : undefined,
          persistDraftOnInput: true,
        },
      });
      expect(mocks.chatSession.ensureDraftPersisted).not.toHaveBeenCalled();
      await fireEvent.input(screen.getByTestId("prompt-input"), { target: { value: "x" } });
      expect(mocks.chatSession.ensureDraftPersisted).toHaveBeenCalledOnce();
    },
  );

  it("does not create a draft on the source host before a transfer", async () => {
    render(Prompt, {
      props: {
        draftKey: "transfer-input",
        onRouteFirstSubmit: vi.fn(),
        persistDraftOnInput: false,
      },
    });
    await fireEvent.input(screen.getByTestId("prompt-input"), { target: { value: "x" } });
    expect(mocks.chatSession.ensureDraftPersisted).not.toHaveBeenCalled();
  });

  it("keeps an idle draft subscribed across a burst of composer edits", async () => {
    const f = ownedSessionFixture();
    try {
      const draft = f.repo.createSession("/repo", "codex", "a");
      const open = f.methods.open.getMockImplementation()!;
      f.methods.open.mockImplementation(async (params) => {
        const reply = await open(params);
        return { ...reply, state: { ...reply.state, loadState: "idle" } };
      });
      await draft.open();
      f.methods.open.mockClear();
      f.methods.subscribeV2.mockClear();
      mocks.chatSession.ensureDraftPersisted.mockImplementation(() =>
        f.scope.ensureDraftPersisted(),
      );
      render(Prompt, { props: { draftKey: "burst" } });
      for (let i = 0; i < 40; i++) {
        await fireEvent.input(screen.getByTestId("prompt-input"), {
          target: { value: "x".repeat(i + 1) },
        });
        await vi.advanceTimersByTimeAsync(100);
      }
      expect(f.methods.open).not.toHaveBeenCalled();
      expect(f.methods.subscribeV2).not.toHaveBeenCalled();
    } finally {
      mocks.chatSession.ensureDraftPersisted.mockReset();
      f.repo.dispose();
    }
  });

  it("previews an empty pending draft while sign-in disables the editor", () => {
    render(Prompt, { props: { draftKey: "sign-in-draft", disabled: true } });
    expect(mocks.conversations.setDraftTitle).toHaveBeenCalledWith("conversation-1", "");
  });

  it("retains remote text through settings and failed send, routing with the destination agent only", async () => {
    mocks.chatSession.configOptions = [{ id: "model", currentValue: "local-only" }];
    mocks.chatSession.draftModeId = "local-mode";
    mocks.chatSession.isSessionSetupPending = true;
    const route = vi
      .fn()
      .mockRejectedValueOnce(new Error("Connection lost"))
      .mockResolvedValueOnce(undefined);
    const props = { draftKey: "remote-settings-draft", onRouteFirstSubmit: route };
    const composing = render(Prompt, { props: { ...props, remoteAgent: {} } });
    await fireEvent.input(screen.getByTestId("prompt-input"), {
      target: { value: "/model is a literal message on this host" },
    });
    await fireEvent.click(screen.getByRole("button", { name: "Submit" }));
    expect(route).not.toHaveBeenCalled();
    expect(mocks.chatSession.send).not.toHaveBeenCalled();
    composing.unmount();

    render(Prompt, {
      props: { ...props, remoteAgent: { id: "vakna-agent", name: "Remote Agent" } },
    });
    const text = "/model is a literal message on this host";
    expect(screen.getByTestId("prompt-input")).toHaveValue(text);
    await fireEvent.click(screen.getByRole("button", { name: "Submit" }));
    expect(route).toHaveBeenCalledOnce();
    expect(screen.getByTestId("prompt-input")).toHaveValue(text);
    await fireEvent.click(screen.getByRole("button", { name: "Submit" }));
    expect(route.mock.calls).toEqual(
      Array.from({ length: 2 }, () => [
        { text, content: [{ type: "text", text }], agentServer: "vakna-agent", config: {} },
      ]),
    );
    expect(screen.getByTestId("prompt-input")).toHaveValue("");
    expect(mocks.chatSession.send).not.toHaveBeenCalled();
  });

  it("clears the editor when the host starts the session in the same tab before acknowledging", async () => {
    const onRouteFirstSubmit = async () => {
      mocks.chatSession.pendingConversationId = null;
    };
    render(Prompt, { props: { draftKey: "conversation-1", onRouteFirstSubmit } });
    await fireEvent.input(screen.getByTestId("prompt-input"), { target: { value: "Hello" } });
    await fireEvent.click(screen.getByRole("button", { name: "Submit" }));
    expect(screen.getByTestId("prompt-input")).toHaveValue("");
    expect(mocks.context.reset).toHaveBeenCalledOnce();
  });

  it("keeps local config and mode when routing to a workspace on this host", async () => {
    mocks.chatSession.configOptions = [{ id: "model", currentValue: "local-model" }];
    mocks.chatSession.draftModeId = "local-mode";
    const onRouteFirstSubmit = vi.fn().mockResolvedValue(undefined);
    render(Prompt, { props: { onRouteFirstSubmit } });
    await fireEvent.input(screen.getByTestId("prompt-input"), { target: { value: "Hello" } });
    await fireEvent.click(screen.getByRole("button", { name: "Submit" }));
    expect(onRouteFirstSubmit).toHaveBeenCalledExactlyOnceWith({
      text: "Hello",
      content: [{ type: "text", text: "Hello" }],
      agentServer: "poolside",
      config: { model: "local-model" },
      mode: "local-mode",
    });
  });

  it("clears the draft indicator when a pending conversation is submitted", async () => {
    render(Prompt, { props: { draftKey: "conversation-1" } });

    await fireEvent.input(screen.getByTestId("prompt-input"), {
      target: { value: "Start the conversation" },
    });
    await vi.advanceTimersByTimeAsync(1000);
    expect(mocks.conversations.setDraftTitle).toHaveBeenCalledWith(
      "conversation-1",
      "Start the conversation",
    );

    await fireEvent.click(screen.getByRole("button", { name: "Submit" }));

    expect(mocks.chatSession.send).toHaveBeenCalled();
    expect(mocks.conversations.setDraftPromptPresence).toHaveBeenCalledWith(
      "conversation-1",
      false,
    );
  });

  it("retains a routed draft through failure and suppresses concurrent local and remote sends", async () => {
    mocks.chatSession.configOptions = [{ id: "fast", currentValue: true }];
    const context = {
      type: "resource" as const,
      resource: { uri: "file:///source.ts", text: "const source = 1" },
    };
    mocks.context.asPromptContentBlocks.mockReturnValueOnce([context]);
    let fail!: (reason: Error) => void;
    const route = vi
      .fn()
      .mockImplementationOnce(
        () =>
          new Promise<void>((_, reject) => {
            fail = reject;
          }),
      )
      .mockResolvedValue(undefined);
    render(Prompt, { props: { draftKey: "route-retry", onRouteFirstSubmit: route } });
    const input = screen.getByTestId("prompt-input");
    await fireEvent.input(input, { target: { value: "Keep my draft" } });
    const submit = screen.getByRole("button", { name: "Submit" });
    await fireEvent.click(submit);
    await fireEvent.click(submit);
    expect(route).toHaveBeenCalledExactlyOnceWith({
      text: "Keep my draft",
      agentServer: "poolside",
      config: { fast: true },
      content: [{ type: "text", text: "Keep my draft" }, context],
      mode: undefined,
    });
    fail(new Error("Remote host unavailable"));
    await vi.advanceTimersByTimeAsync(0);
    expect(input).toHaveValue("Keep my draft");
    expect(mocks.context.reset).not.toHaveBeenCalled();
    await fireEvent.click(submit);
    expect(route).toHaveBeenCalledTimes(2);
    expect(input).toHaveValue("");
    expect(mocks.context.reset).toHaveBeenCalledOnce();
    expect(mocks.chatSession.send).not.toHaveBeenCalled();
  });

  it("previews the submitted project prompt even before the draft debounce fires", async () => {
    // The session serializes sends on a promise, so the editor clears before isSending changes.
    mocks.chatSession.send.mockImplementationOnce(async () => {
      await Promise.resolve();
      mocks.chatSession.pendingConversationId = null;
      return "session-1";
    });
    render(Prompt, { props: { draftKey: "quick-submit" } });
    await fireEvent.input(screen.getByTestId("prompt-input"), {
      target: { value: "Pasted prompt" },
    });
    await fireEvent.click(screen.getByRole("button", { name: "Submit" }));

    await vi.advanceTimersByTimeAsync(1000);
    expect(mocks.conversations.setDraftTitle).toHaveBeenCalledExactlyOnceWith(
      "conversation-1",
      "Pasted prompt",
    );
  });

  it("enables native prompt suggestions for an aliased Claude agent", async () => {
    mocks.chatSession.activeAgentServer = "my-claude";
    mocks.registry.getAgent.mockReturnValue({ id: "claude-acp", name: "Claude" });
    render(Prompt, { props: { draftKey: "conversation-1" } });

    await fireEvent.input(screen.getByTestId("prompt-input"), {
      target: { value: "Start the conversation" },
    });
    await fireEvent.click(screen.getByRole("button", { name: "Submit" }));

    expect(mocks.chatSession.send).toHaveBeenCalledWith(
      "Start the conversation",
      undefined,
      {
        claudeCode: {
          options: { promptSuggestions: true },
          emitRawSDKMessages: [{ type: "prompt_suggestion" }, { type: "active_goal" }],
        },
      },
      "/workspace",
      [{ type: "text", text: "Start the conversation" }],
    );
  });

  it("uses every submitted chat message as the sidebar title", async () => {
    mocks.chatSession.isChat = true;
    mocks.chatSession.pendingConversationId = null;
    render(Prompt, { props: { draftKey: "conversation-1" } });

    await fireEvent.input(screen.getByTestId("prompt-input"), {
      target: { value: "Second chat message" },
    });
    await vi.advanceTimersByTimeAsync(1000);
    expect(mocks.conversations.setDraftTitle).not.toHaveBeenCalled();
    expect(mocks.conversations.setDraftPromptPresence).toHaveBeenCalledWith("conversation-1", true);

    await fireEvent.click(screen.getByRole("button", { name: "Submit" }));

    expect(mocks.conversations.setDraftTitle).toHaveBeenCalledWith(
      "conversation-1",
      "Second chat message",
    );
    expect(mocks.conversations.setDraftPromptPresence).toHaveBeenCalledWith(
      "conversation-1",
      false,
    );
  });

  it("keeps established project conversation titles stable while composing", async () => {
    mocks.chatSession.pendingConversationId = null;
    render(Prompt, { props: { draftKey: "conversation-1" } });

    await fireEvent.input(screen.getByTestId("prompt-input"), {
      target: { value: "Project follow-up" },
    });
    await vi.advanceTimersByTimeAsync(1000);

    expect(mocks.conversations.setDraftTitle).not.toHaveBeenCalled();
    expect(mocks.conversations.setDraftPromptPresence).toHaveBeenCalledWith("conversation-1", true);
    await fireEvent.click(screen.getByRole("button", { name: "Submit" }));
    expect(mocks.conversations.setDraftTitle).not.toHaveBeenCalled();
  });

  it("enqueues and interrupts an active turn when submitting with Command+Enter", async () => {
    const onInterrupt = vi.fn();
    mocks.chatSession.canEnqueuePrompt = true;
    mocks.chatSession.isPrompting = true;
    render(Prompt, { props: { draftKey: "conversation-1", onInterrupt } });

    await fireEvent.input(screen.getByTestId("prompt-input"), {
      target: { value: "Send this now" },
    });
    await fireEvent.click(screen.getByRole("button", { name: "Interrupt & Send Now" }));

    expect(mocks.chatSession.enqueuePrompt).toHaveBeenCalledWith({
      text: "Send this now",
      content: [{ type: "text", text: "Send this now" }],
      cwd: "/workspace",
    });
    expect(onInterrupt).toHaveBeenCalledOnce();
    expect(mocks.chatSession.send).not.toHaveBeenCalled();
  });

  it("steers an active turn when the agent advertises steering", async () => {
    const onInterrupt = vi.fn();
    mocks.chatSession.canEnqueuePrompt = true;
    mocks.chatSession.canSteerPrompt = true;
    mocks.chatSession.isPrompting = true;
    render(Prompt, { props: { draftKey: "conversation-1", onInterrupt } });

    await fireEvent.input(screen.getByTestId("prompt-input"), {
      target: { value: "Focus on the failing test" },
    });
    await fireEvent.click(screen.getByRole("button", { name: "Interrupt & Send Now" }));

    expect(mocks.chatSession.steerPrompt).toHaveBeenCalledWith("Focus on the failing test", [
      { type: "text", text: "Focus on the failing test" },
    ]);
    expect(mocks.chatSession.enqueuePrompt).not.toHaveBeenCalled();
    expect(onInterrupt).not.toHaveBeenCalled();
  });

  it("swaps Enter to steer and Command+Enter to enqueue when configured", async () => {
    const currentAppState = get(appState);
    appState.set({
      ...currentAppState,
      environment: { ...currentAppState.environment, desktopSteerWithEnter: true },
    });
    mocks.chatSession.canEnqueuePrompt = true;
    mocks.chatSession.canSteerPrompt = true;
    mocks.chatSession.isPrompting = true;
    render(Prompt, { props: { draftKey: "conversation-1", onInterrupt: vi.fn() } });

    await fireEvent.input(screen.getByTestId("prompt-input"), {
      target: { value: "Steer with Enter" },
    });
    await fireEvent.click(screen.getByRole("button", { name: "Submit" }));

    expect(mocks.chatSession.steerPrompt).toHaveBeenCalledWith("Steer with Enter", [
      { type: "text", text: "Steer with Enter" },
    ]);

    await fireEvent.input(screen.getByTestId("prompt-input"), {
      target: { value: "Queue with Command+Enter" },
    });
    await fireEvent.click(screen.getByRole("button", { name: "Interrupt & Send Now" }));

    expect(mocks.chatSession.enqueuePrompt).toHaveBeenCalledWith({
      text: "Queue with Command+Enter",
      content: [{ type: "text", text: "Queue with Command+Enter" }],
      cwd: "/workspace",
    });
  });

  it("registers the stop-agent shortcut only while a turn is active", () => {
    const onInterrupt = vi.fn();
    mocks.chatSession.isPrompting = true;
    render(Prompt, { props: { draftKey: "conversation-1", onInterrupt } });

    expect(mocks.keybindings.register).toHaveBeenCalledWith("interrupt", onInterrupt);
  });

  it("does not claim the stop-agent shortcut while idle", () => {
    render(Prompt, { props: { draftKey: "conversation-1", onInterrupt: vi.fn() } });

    expect(mocks.keybindings.register).not.toHaveBeenCalled();
  });
});
