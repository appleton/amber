import { camberGitStatus, type GitStatusOutput } from "@camber/helperapi";
import { InfoMessageType } from "@camber/rpc";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/svelte";
import { tick } from "svelte";
import { fromStore, get, writable } from "svelte/store";
import { beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { ACPError } from "../../errors";
import { ownedSessionFixture } from "../../features/testSupport/ownedSession";
import { appState } from "../../hostAdapter";
import { initializeStatefulModule } from "../../hostRpc";
import { markdownHost } from "../../markdownHost";
import type { ACPNavProject } from "../../navTypes";
import { forgetViewport, readViewport, saveViewport } from "../../owned/viewportPreview";
import { FederatedWorkspaces } from "../hosts/FederatedWorkspaces.svelte";
import type { RemoteAgentCatalog } from "../hosts/remoteHosts";
import Harness from "./ChatPane.test.svelte";
import { ScrollManager } from "./ScrollManager";

const { signIn } = vi.hoisted(() => ({ signIn: vi.fn() }));
vi.mock("../../hostScope", async (original) => ({
  ...(await original<typeof import("../../hostScope")>()),
  getHostView: () => (anchor: unknown, props: { children: (anchor: unknown) => void }) =>
    props.children(anchor),
}));
vi.mock("../settings/RemoteAgentActions.svelte", () => ({
  default: (
    _: unknown,
    props: { agentServer: string; onState: (expanded: boolean) => void; onSignedIn: () => void },
  ) => {
    signIn(props.agentServer, props.onState, props.onSignedIn);
  },
}));

vi.mock("./Prompt.svelte", async () => ({
  default: (await import("./Prompt.mock.svelte")).default,
}));

vi.mock("@camber/components/interactive-logo", async () => ({
  default: (await import("./InteractiveLogo.mock.svelte")).default,
  InteractiveLogo: (await import("./InteractiveLogo.mock.svelte")).default,
}));

vi.mock("@camber/helperapi", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@camber/helperapi")>()),
  camberGitStatus: vi.fn(),
}));

// jsdom cannot host @pierre/diffs' shadow-DOM renderer; swap PatchDiff for a
// stub that renders the new-side text so assertions still see diff content.
vi.mock("@camber/components/file-diff", async () => ({
  PatchDiff: (await import("../shared/PatchDiff.mock.svelte")).default,
}));

describe("AcpChatPane", () => {
  let hostMessageSender: ReturnType<typeof vi.fn>;
  const gitStatusMock = vi.mocked(camberGitStatus);
  let resizeObserverCallbacks: ResizeObserverCallback[] = [];

  beforeAll(() => {
    // Finish each animation on the next tick so Svelte outros (such as the
    // modal fade) complete and remove their nodes, as they would in a browser.
    Element.prototype.animate = vi.fn().mockImplementation(() => {
      const animation = {
        onfinish: null as (() => void) | null,
        cancel: vi.fn(),
        finish: vi.fn(),
        pause: vi.fn(),
        play: vi.fn(),
        reverse: vi.fn(),
      };
      window.setTimeout(() => animation.onfinish?.(), 0);
      return animation;
    });
    vi.stubGlobal(
      "ResizeObserver",
      vi.fn().mockImplementation((callback: ResizeObserverCallback) => {
        resizeObserverCallbacks.push(callback);
        return {
          observe: vi.fn(),
          unobserve: vi.fn(),
          disconnect: vi.fn(),
        };
      }),
    );
    HTMLElement.prototype.scrollTo = vi.fn();
    vi.stubGlobal("requestAnimationFrame", (callback: FrameRequestCallback) => {
      return window.setTimeout(() => callback(performance.now()), 0);
    });
    vi.stubGlobal("cancelAnimationFrame", (id: number) => window.clearTimeout(id));
  });

  beforeEach(() => {
    resizeObserverCallbacks = [];
    gitStatusMock.mockReset();
    gitStatusMock.mockResolvedValue(gitStatus());
    hostMessageSender = vi.fn().mockResolvedValue(undefined);
    initializeStatefulModule(hostMessageSender);
    const previousAppState = get(appState);
    appState.set({
      ...previousAppState,
      isEditorFocused: true,
      environment: {
        ...previousAppState.environment,
        assistantHost: "vscode",
        operatingSystem: undefined,
        isRemote: false,
        capabilities: {
          ...previousAppState.environment.capabilities,
          terminalPanel: false,
        },
      },
      workspaces: [{ path: "/workspace", name: "workspace", index: 0 }],
      defaultCwd: "/workspace",
    });
  });

  it("wires the stop button to session cancel and preserves an enqueued prompt", async () => {
    const sessionRepo = makeSessionRepo();

    render(Harness, {
      props: {
        sessionRepo,
        conversationRepo: makeConversationRepo(),
      },
    });

    screen.getByRole("button", { name: "Stop" }).click();

    expect(sessionRepo.clearQueuedPrompt).not.toHaveBeenCalled();
    expect(sessionRepo.cancel).toHaveBeenCalledOnce();
    expect(sessionRepo.cancel).toHaveBeenCalledWith({ sendQueuedPrompt: true });
  }, 10_000);

  const codexQuestion = {
    eventKind: "agent_message",
    messageId: "call_123",
    content: [{ type: "text", text: "Which tests?\n- Focused\n- All" }],
    _meta: { codex: { questions: [{ title: "Which tests?", options: ["Focused", "All"] }] } },
  };
  const codexAnswer = `<send_user_message_question_reply>
[{"answer":"Focused","questionItemId":"[\\"request_user_input_async\\",\\"call_123\\",0]","question":"Which tests?"}]
</send_user_message_question_reply>`;

  it.each([true, false])("answers async Codex questions when prompting is %s", async (active) => {
    const sessionRepo = makeSessionRepo({
      sessionAgentServer: "codex-acp",
      isPrompting: active,
      agents: { supportsSteering: () => true },
      events: [codexQuestion],
    });
    const session = sessionRepo.getSessionByConversationId("conversation-current");
    session.steerPrompt = vi.fn();
    render(Harness, { props: { sessionRepo, conversationRepo: makeConversationRepo() } });
    const submit = await screen.findByRole("button", { name: /Submit answers/ });
    expect(submit).toBeDisabled();
    expect(document.querySelector("[data-agent-message]")).toBeNull();
    await fireEvent.click(screen.getByRole("button", { name: "1. Focused" }));
    await fireEvent.click(submit);
    const send = active ? session.steerPrompt : session.send;
    await waitFor(() => expect(send).toHaveBeenCalledOnce());
    const args = send.mock.calls[0];
    expect(args[0]).toBe("Focused");
    const content = args.at(-1);
    expect(content).toHaveLength(1);
    const body = (text: string) => JSON.parse(text.split("\n")[1]);
    expect(body(content[0].text)).toEqual(body(codexAnswer));
    expect(active ? session.send : session.steerPrompt).not.toHaveBeenCalled();
  });

  it("shows a Codex question answered from iOS as transcript history", async () => {
    const sessionRepo = makeSessionRepo({
      sessionAgentServer: "codex-acp",
      events: [
        codexQuestion,
        {
          eventKind: "user_message",
          messageId: "u",
          content: [{ type: "text", text: codexAnswer }],
        },
      ],
    });
    const { container } = render(Harness, {
      props: { sessionRepo, conversationRepo: makeConversationRepo() },
    });
    await waitFor(() =>
      expect(container.querySelector("[data-user-message]")).toHaveTextContent("Focused"),
    );
    expect(container).not.toHaveTextContent("send_user_message_question_reply");
    expect(screen.queryByRole("button", { name: /Submit answers/ })).toBeNull();
    expect(container.querySelector("[data-agent-message]")).toHaveTextContent("Which tests?");
  });

  it("gives blocking forms priority and queues the async reply when steering is unavailable", async () => {
    const sessionRepo = makeSessionRepo({
      sessionAgentServer: "codex-acp",
      events: [codexQuestion],
    });
    const { component } = render(Harness, {
      props: { sessionRepo, conversationRepo: makeConversationRepo() },
    });
    const draft = await screen.findByPlaceholderText("Or type your own answer...");
    await fireEvent.input(draft, { target: { value: "Unit tests" } });
    void component.elicitation.register({
      elicitationId: "blocking",
      mode: "form",
      message: "Continue?",
    });
    await screen.findByText("Continue?");
    expect(screen.queryByRole("button", { name: /Submit answers/ })).toBeNull();
    component.elicitation.decline("blocking");
    const input = await screen.findByPlaceholderText("Or type your own answer...");
    expect(input).toHaveValue("Unit tests");
    await fireEvent.click(screen.getByRole("button", { name: /Submit answers/ }));
    await waitFor(() =>
      expect(sessionRepo.enqueuePrompt).toHaveBeenCalledWith(
        expect.objectContaining({
          text: "Unit tests",
          content: [{ type: "text", text: expect.stringContaining("call_123") }],
        }),
      ),
    );
  });

  it("does not unwrap an example Codex reply pasted into another provider's chat", async () => {
    const sessionRepo = makeSessionRepo({
      sessionAgentServer: "claude-acp",
      events: [
        {
          eventKind: "user_message",
          messageId: "u",
          content: [{ type: "text", text: codexAnswer }],
        },
      ],
    });
    const { container } = render(Harness, {
      props: { sessionRepo, conversationRepo: makeConversationRepo() },
    });
    await waitFor(() =>
      expect(container.querySelector("[data-user-message]")).toHaveTextContent(
        "send_user_message_question_reply",
      ),
    );
  });

  it("dismisses a message question without sending an answer", async () => {
    const sessionRepo = makeSessionRepo({
      sessionAgentServer: "codex-acp",
      isPrompting: false,
      events: [codexQuestion],
    });
    const { container } = render(Harness, {
      props: { sessionRepo, conversationRepo: makeConversationRepo() },
    });
    await fireEvent.click(await screen.findByRole("button", { name: /Dismiss/ }));
    expect(screen.queryByRole("button", { name: /Submit answers/ })).toBeNull();
    expect(container.querySelector("[data-agent-message]")).toHaveTextContent("Which tests?");
    expect(
      sessionRepo.getSessionByConversationId("conversation-current").send,
    ).not.toHaveBeenCalled();
  });

  it("claims the active conversation as visible and releases it on unmount", async () => {
    const release = vi.fn();
    const sessionRepo = makeSessionRepo({
      claimVisibleConversation: vi.fn(() => release),
    });

    const { unmount } = render(Harness, {
      props: {
        sessionRepo,
        conversationRepo: makeConversationRepo(),
      },
    });

    expect(sessionRepo.claimVisibleConversation).toHaveBeenCalledWith("conversation-current");
    expect(release).not.toHaveBeenCalled();
    unmount();
    expect(release).toHaveBeenCalledTimes(1);
  });

  it("unmounts the transcript renderer while hidden and remounts it when visible", async () => {
    const sessionRepo = makeSessionRepo({
      events: [
        {
          eventKind: "user_message",
          messageId: null,
          content: [{ type: "text", text: "hello transcript" }],
        },
      ],
    });

    const rendered = render(Harness, {
      props: {
        sessionRepo,
        conversationRepo: makeConversationRepo(),
        markReadWhenVisible: false,
      },
    });

    // Hidden: the pane shell renders, but the transcript body does not.
    expect(rendered.container.querySelector("[data-user-message]")).not.toBeInTheDocument();

    await rendered.rerender({ markReadWhenVisible: true });

    // Visible again: the transcript remounts from the still-current session state.
    expect(rendered.container.querySelector("[data-user-message]")).toBeInTheDocument();
  });

  it("keeps a live desktop transcript mounted when switching to another tab and back", async () => {
    const previous = get(appState);
    appState.update((state) => ({
      ...state,
      environment: { ...state.environment, assistantHost: "desktop" },
    }));
    try {
      const rendered = render(Harness, {
        props: {
          sessionRepo: makeSessionRepo({
            events: [
              {
                eventKind: "user_message",
                messageId: null,
                content: [{ type: "text", text: "Retain this row" }],
              },
            ],
          }),
          conversationRepo: makeConversationRepo(),
        },
      });
      const row = rendered.container.querySelector("[data-user-message]");
      expect(row).toBeInTheDocument();

      await rendered.rerender({ markReadWhenVisible: false });
      expect(rendered.container.querySelector("[data-user-message]")).toBe(row);

      await rendered.rerender({ markReadWhenVisible: true });
      expect(rendered.container.querySelector("[data-user-message]")).toBe(row);
      expect(rendered.container.querySelector("[data-viewport-preview]")).toBeNull();
    } finally {
      appState.set(previous);
    }
  });

  it("renders and clears an enqueued prompt above the prompt", async () => {
    const sessionRepo = makeSessionRepo({
      queuedPrompts: [
        {
          id: "queued-1",
          text: "queued follow-up",
          content: [{ type: "text", text: "queued follow-up" }],
          cwd: "/workspace",
        },
      ],
    });

    render(Harness, {
      props: {
        sessionRepo,
        conversationRepo: makeConversationRepo(),
      },
    });

    expect(await screen.findByText("queued follow-up")).toBeInTheDocument();
    await fireEvent.click(screen.getByRole("button", { name: "Cancel prompt" }));

    expect(sessionRepo.clearQueuedPrompt).toHaveBeenCalledWith("queued-1");
  });

  it("renders and independently controls multiple enqueued prompts", async () => {
    const sessionRepo = makeSessionRepo({
      queuedPrompts: [
        {
          id: "queued-1",
          text: "first follow-up",
          content: [{ type: "text", text: "first follow-up" }],
          cwd: "/workspace",
        },
        {
          id: "queued-2",
          text: "second follow-up",
          content: [{ type: "text", text: "second follow-up" }],
          cwd: "/workspace",
        },
      ],
    });

    render(Harness, {
      props: {
        sessionRepo,
        conversationRepo: makeConversationRepo(),
      },
    });

    expect(await screen.findByText("first follow-up")).toBeInTheDocument();
    expect(screen.getByText("second follow-up")).toBeInTheDocument();
    expect(screen.getByText("Next after current turn")).toBeInTheDocument();
    expect(screen.getByText("Queued 2 of 2")).toBeInTheDocument();

    const queuedCards = screen.getAllByRole("button", { name: "Cancel prompt" });
    await fireEvent.click(queuedCards[1]);
    expect(sessionRepo.clearQueuedPrompt).toHaveBeenCalledWith("queued-2");
  });

  it("sends an enqueued prompt immediately", async () => {
    const sessionRepo = makeSessionRepo({
      queuedPrompts: [
        {
          id: "queued-1",
          text: "queued follow-up",
          content: [{ type: "text", text: "queued follow-up" }],
          cwd: "/workspace",
        },
      ],
    });

    render(Harness, {
      props: {
        sessionRepo,
        conversationRepo: makeConversationRepo(),
      },
    });

    await fireEvent.click(await screen.findByRole("button", { name: "Interrupt & Send Now" }));

    expect(sessionRepo.clearQueuedPrompt).not.toHaveBeenCalled();
    expect(sessionRepo.prioritizeQueuedPrompt).toHaveBeenCalledWith("queued-1");
    expect(sessionRepo.cancel).toHaveBeenCalledOnce();
    expect(sessionRepo.cancel).toHaveBeenCalledWith({ sendQueuedPrompt: true });
  });

  it("sends a held queued prompt directly once the steered turn is idle", async () => {
    const sessionRepo = makeSessionRepo({
      isPrompting: false,
      queuedPrompts: [
        {
          id: "queued-1",
          text: "queued follow-up",
          content: [{ type: "text", text: "queued follow-up" }],
          cwd: "/workspace",
        },
      ],
    });

    render(Harness, {
      props: {
        sessionRepo,
        conversationRepo: makeConversationRepo(),
      },
    });

    expect(await screen.findByText("Queued 1 of 1")).toBeInTheDocument();
    await fireEvent.click(screen.getByRole("button", { name: "Send Now" }));

    expect(sessionRepo.sendQueuedPrompt).toHaveBeenCalledWith("queued-1");
    expect(sessionRepo.cancel).not.toHaveBeenCalled();
  });

  it("steers with an enqueued prompt when the agent supports it", async () => {
    const sessionRepo = makeSessionRepo({
      queuedPrompts: [
        {
          id: "queued-1",
          text: "queued follow-up",
          content: [{ type: "text", text: "queued follow-up" }],
          cwd: "/workspace",
        },
      ],
      agents: {
        supportsSteering: vi.fn(() => true),
      },
    });

    render(Harness, {
      props: {
        sessionRepo,
        conversationRepo: makeConversationRepo(),
      },
    });

    await fireEvent.click(await screen.findByRole("button", { name: "Steer" }));

    expect(sessionRepo.steerQueuedPrompt).toHaveBeenCalledWith("queued-1");
    expect(sessionRepo.cancel).not.toHaveBeenCalled();
  });

  it("renders an enqueued prompt above the session plan and git changes summary", async () => {
    gitStatusMock.mockResolvedValue(
      gitStatus({
        staged: [{ path: "changed.ts", status: "modified" }],
        additions: 2,
        deletions: 1,
      }),
    );

    render(Harness, {
      props: {
        sessionRepo: makeSessionRepo({
          isPrompting: false,
          queuedPrompts: [
            {
              id: "queued-1",
              text: "queued follow-up",
              content: [{ type: "text", text: "queued follow-up" }],
              cwd: "/workspace",
            },
          ],
          plan: {
            entries: [
              { content: "alpha", priority: "medium", status: "completed" },
              { content: "beta", priority: "medium", status: "pending" },
            ],
          },
        }),
        conversationRepo: makeConversationRepo(),
      },
    });

    const enqueued = await screen.findByText("queued follow-up");
    const plan = screen.getByText("Completed 1 of 2 steps");
    const changesSummary = await screen.findByTestId("desktop-git-changes-summary");
    const overlays = enqueued.closest("[data-conversation-overlays]");
    expect(overlays).not.toBeNull();
    expect(overlays).toContainElement(plan);
    expect(overlays).toContainElement(changesSummary);
    expect(enqueued.compareDocumentPosition(plan)).toBe(Node.DOCUMENT_POSITION_FOLLOWING);
    expect(enqueued.compareDocumentPosition(changesSummary)).toBe(Node.DOCUMENT_POSITION_FOLLOWING);
  });

  it("shows questions above the desktop git bar and keeps the bar above the composer", async () => {
    const previous = get(appState);
    appState.set({
      ...previous,
      environment: { ...previous.environment, assistantHost: "desktop" },
    });
    const { component } = render(Harness, {
      props: {
        sessionRepo: makeSessionRepo({
          plan: { entries: [{ content: "Pick a branch", priority: "medium", status: "pending" }] },
        }),
        conversationRepo: makeConversationRepo(),
      },
    });
    const plan = await screen.findByRole("button", { name: "Dismiss todo list" });
    const overlays = plan.closest("[data-conversation-overlays]");
    expect(overlays).toContainElement(await screen.findByTestId("desktop-git-changes-summary"));
    void component.elicitation.register({
      elicitationId: "question",
      mode: "form",
      message: "Which branch?",
      requestedSchema: { type: "object", properties: { branch: { type: "string" } } },
    });

    const answer = await screen.findByPlaceholderText("Type your answer...");
    const bar = screen.getByTestId("desktop-git-changes-summary");
    const composer = screen.getByTestId("prompt-interaction-container");
    expect(overlays).not.toContainElement(answer);
    expect(overlays).not.toContainElement(bar);
    expect(answer.compareDocumentPosition(bar)).toBe(Node.DOCUMENT_POSITION_FOLLOWING);
    expect(bar.compareDocumentPosition(composer)).toBe(Node.DOCUMENT_POSITION_FOLLOWING);

    component.elicitation.decline("question");
    await tick();
    expect(overlays).toContainElement(screen.getByTestId("desktop-git-changes-summary"));
  });

  it("layers prompt menus above the desktop todo and review stack", async () => {
    const previous = get(appState);
    appState.set({
      ...previous,
      environment: { ...previous.environment, assistantHost: "desktop" },
    });
    gitStatusMock.mockResolvedValue(
      gitStatus({
        staged: [{ path: "changed.ts", status: "modified" }],
        additions: 2,
        deletions: 1,
      }),
    );

    render(Harness, {
      props: {
        sessionRepo: makeSessionRepo({
          isPrompting: false,
          events: [
            {
              eventKind: "agent_message",
              messageId: "message-with-changes",
              content: [{ type: "text", text: "Done" }],
            },
          ],
          plan: {
            entries: [{ content: "alpha", priority: "medium", status: "pending" }],
          },
        }),
        conversationRepo: makeConversationRepo(),
      },
    });

    const reviewStack = await screen.findByTestId("desktop-git-changes-summary");
    const overlays = reviewStack.closest("[data-conversation-overlays]");
    expect(overlays).toContainElement(screen.getByText("Completed 0 of 1 step"));
    expect(overlays).toHaveClass("z-10");
    expect(screen.getByTestId("prompt-interaction-container")).toHaveClass("relative", "z-20");
  });

  it("shows the review bar on the Visual Studio host and opens native source control", async () => {
    const previous = get(appState);
    appState.set({
      ...previous,
      environment: { ...previous.environment, assistantHost: "vs" },
    });
    gitStatusMock.mockResolvedValue(
      gitStatus({
        staged: [{ path: "changed.ts", status: "modified" }],
        additions: 2,
        deletions: 1,
      }),
    );

    render(Harness, {
      props: {
        sessionRepo: makeSessionRepo({
          events: [
            {
              eventKind: "agent_message",
              messageId: "message-with-changes",
              content: [{ type: "text", text: "Done" }],
            },
          ],
        }),
        conversationRepo: makeConversationRepo(),
      },
    });

    await screen.findByTestId("desktop-git-changes-summary");
    await fireEvent.click(screen.getByTitle("Stage and Commit..."));

    expect(hostMessageSender).toHaveBeenCalledWith("revealSourceControl", []);
  });

  it("hides the branch bar on the new conversation page", async () => {
    render(Harness, {
      props: {
        sessionRepo: makeSessionRepo({
          sessionId: null,
          sessionInfo: null,
          isPrompting: false,
          events: [],
        }),
        conversationRepo: makeConversationRepo(),
      },
    });

    await waitFor(() => expect(gitStatusMock).toHaveBeenCalled());
    expect(screen.queryByTestId("desktop-git-changes-summary")).not.toBeInTheDocument();
  });

  it("shows the branch bar for a clean repo once the conversation has started", async () => {
    render(Harness, {
      props: {
        sessionRepo: makeSessionRepo({
          isPrompting: false,
          events: [
            {
              eventKind: "agent_message",
              messageId: "clean-repo-message",
              content: [{ type: "text", text: "Ready" }],
            },
          ],
        }),
        conversationRepo: makeConversationRepo(),
      },
    });

    const summary = await screen.findByTestId("desktop-git-changes-summary");
    expect(within(summary).getByTitle("Stage and Commit...")).toHaveTextContent("main");
    expect(within(summary).queryByTitle("Review Diff...")).toBeNull();
  });

  it("hides the branch bar when the conversation directory is not a git repo", async () => {
    gitStatusMock.mockResolvedValue(gitStatus({ isRepo: false, branch: "" }));

    render(Harness, {
      props: {
        sessionRepo: makeSessionRepo({
          sessionId: null,
          sessionInfo: null,
          isPrompting: false,
          events: [],
        }),
        conversationRepo: makeConversationRepo(),
      },
    });

    await waitFor(() => expect(gitStatusMock).toHaveBeenCalled());
    expect(screen.queryByTestId("desktop-git-changes-summary")).not.toBeInTheDocument();
  });

  it("renders injected prompt snippets inside the prompt", async () => {
    render(Harness, {
      props: {
        sessionRepo: makeSessionRepo(),
        conversationRepo: makeConversationRepo(),
        promptBannerText: "Injected prompt banner",
        promptCommandItemText: "Injected command item",
      },
    });

    expect(
      within(screen.getByTestId("prompt-mock-root")).getByTestId("injected-prompt-banner"),
    ).toHaveTextContent("Injected prompt banner");
    expect(
      within(screen.getByTestId("prompt-mock-root")).getByTestId("injected-command-item"),
    ).toHaveTextContent("Injected command item");
  });

  it("keys prompt drafts by active session", async () => {
    render(Harness, {
      props: {
        sessionRepo: makeSessionRepo({ conversationId: "conversation-current" }),
        conversationRepo: makeConversationRepo(),
      },
    });

    expect(await screen.findByTestId("prompt-session-key")).toHaveTextContent(
      "conversation-current",
    );
  });

  it("keys prompt drafts by pending conversation before a session exists", async () => {
    const sessionRepo = makeSessionRepo({
      sessionId: null,
      conversationId: "conversation-1",
      hasSession: false,
      pendingConversationId: "conversation-1",
      pendingSessionCwd: "/tmp/project",
    });

    render(Harness, {
      props: {
        sessionRepo,
        conversationRepo: makeConversationRepo(),
        activeConversationId: "conversation-1",
      },
    });

    expect(await screen.findByTestId("prompt-session-key")).toHaveTextContent("conversation-1");
  });

  it("keeps the empty state visible while config is loading", async () => {
    const sessionRepo = makeSessionRepo({
      sessionId: null,
      conversationId: "conversation-loading",
      isPrompting: false,
      events: [],
      isConfigCacheLoading: true,
    });

    render(Harness, {
      props: {
        sessionRepo,
        conversationRepo: makeConversationRepo(),
        activeConversationId: "conversation-loading",
      },
    });

    expect(screen.getByText("Start a new conversation")).toBeInTheDocument();
    expect(screen.queryByTestId("acp-session-config-loading")).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Submit" })).toBeDisabled();
    expect(sessionRepo.createSession).not.toHaveBeenCalled();
  });

  // PE-2460: a conversation the agent restored without any history used to
  // render the new-conversation hero, so the sidebar listed a chat whose pane
  // claimed nothing had ever happened in it.
  it("explains an empty transcript the agent could not restore", async () => {
    const sessionRepo = makeSessionRepo({
      conversationId: "conversation-lost",
      isPrompting: false,
      events: [],
      restoredWithoutHistory: true,
    });

    render(Harness, {
      props: {
        sessionRepo,
        conversationRepo: makeConversationRepo(),
        activeConversationId: "conversation-lost",
      },
    });

    expect(screen.getByTestId("history-unavailable-notice")).toBeInTheDocument();
    expect(screen.queryByText("Start a new conversation")).not.toBeInTheDocument();
    // The composer stays usable, and the copy says so: the next prompt starts
    // a fresh session.
    expect(screen.getByTestId("history-unavailable-notice")).toHaveTextContent(
      "You can keep prompting here",
    );
    expect(screen.getByRole("button", { name: "Submit" })).toBeEnabled();

    await fireEvent.click(screen.getByRole("button", { name: "Try again" }));
    expect(sessionRepo.reloadLiveSession).toHaveBeenCalledWith("s-current", "poolside");
    expect(sessionRepo.retryAfterError).not.toHaveBeenCalled();
  });

  // A refused live attach (the helper could not snapshot a running turn)
  // reloads silently when the turn ends: no banner, and not the new
  // conversation layout while no live update has arrived yet.
  it("shows no notice while a running conversation's history reload is pending", () => {
    const sessionRepo = makeSessionRepo({
      conversationId: "conversation-running",
      isPrompting: true,
      events: [],
      historyReloadPending: true,
    });

    render(Harness, {
      props: {
        sessionRepo,
        conversationRepo: makeConversationRepo(),
        activeConversationId: "conversation-running",
      },
    });

    expect(screen.getByTestId("history-reload-pending")).toBeEmptyDOMElement();
    expect(screen.queryByRole("status", { name: /history/i })).not.toBeInTheDocument();
    expect(screen.queryByText(/earlier history/i)).not.toBeInTheDocument();
    expect(screen.queryByText("Start a new conversation")).not.toBeInTheDocument();
    expect(screen.queryByTestId("history-unavailable-notice")).not.toBeInTheDocument();
  });

  // The "keep prompting here" promise must not sit above an editor that
  // cannot be typed into (agent needs authentication → composer is inert).
  it("does not promise prompting over an inert composer", async () => {
    const sessionRepo = makeSessionRepo({
      conversationId: "conversation-lost",
      isPrompting: false,
      events: [],
      restoredWithoutHistory: true,
      agents: {
        authRequiredForAgent: vi.fn(() => true),
      },
    });

    render(Harness, {
      props: {
        sessionRepo,
        conversationRepo: makeConversationRepo(),
        activeConversationId: "conversation-lost",
      },
    });

    const notice = screen.getByTestId("history-unavailable-notice");
    expect(notice).toHaveTextContent("The agent couldn't restore this conversation's history.");
    expect(notice).not.toHaveTextContent("You can keep prompting here");
  });

  // A read-only preview cannot act on the session, so the notice must not
  // offer retry or promise prompting.
  it("suppresses the history-unavailable retry in a read-only preview", async () => {
    const sessionRepo = makeSessionRepo({
      conversationId: "conversation-lost",
      isPrompting: false,
      events: [],
      restoredWithoutHistory: true,
    });

    render(Harness, {
      props: {
        sessionRepo,
        conversationRepo: makeConversationRepo(),
        activeConversationId: "conversation-lost",
        readOnlyPreview: true,
      },
    });

    const notice = screen.getByTestId("history-unavailable-notice");
    expect(notice).not.toHaveTextContent("You can keep prompting here");
    expect(screen.queryByTestId("history-retry-button")).not.toBeInTheDocument();
  });

  it("disables sending while ACP agent server config is loading", async () => {
    const sessionRepo = makeSessionRepo({
      sessionId: null,
      conversationId: "conversation-loading",
      isPrompting: false,
      events: [],
    });

    render(Harness, {
      props: {
        sessionRepo,
        conversationRepo: makeConversationRepo(),
        activeConversationId: "conversation-loading",
        agentServersState: { status: "loading" },
      },
    });

    expect(screen.getByText("Start a new conversation")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Submit" })).toBeDisabled();
    expect(sessionRepo.createSession).not.toHaveBeenCalled();
  });

  it("previews and changes the checkout before starting a transfer", async () => {
    const { props, api, federation } = federatedChatFixture();
    api.listAgents.mockResolvedValue({ agents: [{ id: "codex", name: "Codex" }] });
    api.transfer.mockResolvedValue({ workspacePath: "/worktrees/new", workspaceId: "new" });
    const workspace = federation.projects[0].workspaces[0];
    const draftId = federation.unboundDraftId;
    federation.draftTargets.set(draftId, { hostId: workspace.host.id, workspace });
    render(Harness, { props });
    await fireEvent.click(screen.getByRole("button", { name: /^Host: / }));
    await fireEvent.click(screen.getByRole("menuitem", { name: "Other Mac" }));
    const listFolders = vi.fn(async (_host: string, root: string) =>
      root === "/home/a" ? [{ name: "src/", path: "/home/a/src/" }] : [],
    );
    listFolders.mockRejectedValueOnce(new Error("Folder does not exist"));
    federation.api.listFolders = listFolders;
    federation.catalogs = federation.catalogs.map((catalog) => ({
      ...catalog,
      host: { ...catalog.host, icon: catalog.host.id === "other" ? "server" : "laptop" },
      state: { ...catalog.state!, homeDirectory: "/home/a" },
    }));
    const card = await screen.findByRole("group", { name: "Push workspace to Other Mac" });
    expect(card.querySelector('[data-icon="server"]')).toBeInTheDocument();
    const link = await screen.findByRole("button", { name: "~/projects/Remote project" });
    expect(screen.getByTestId("prompt-input")).toHaveAttribute("contenteditable", "false");
    expect(screen.getByTestId("prompt-interaction-container")).toHaveProperty("inert", true);
    expect(screen.getByTestId("prompt-interaction-container")).not.toContainElement(link);
    expect(screen.queryByRole("button", { name: "Change…" })).toBeNull();
    await fireEvent.click(link);
    expect(
      await screen.findByRole("dialog", { name: "Choose location on Other Mac" }),
    ).toBeVisible();
    expect(listFolders).toHaveBeenCalledWith("other", "/home/a/projects");
    expect(await screen.findByText("Folder does not exist")).toBeVisible();
    await fireEvent.click(screen.getByRole("button", { name: "Parent folder" }));
    await fireEvent.click(await screen.findByRole("button", { name: "src" }));
    expect(listFolders).toHaveBeenCalledWith("other", "/home/a/src");
    const input = screen.getByRole("textbox", { name: "Checkout path on Other Mac" });
    expect(screen.getByRole("button", { name: "Submit" })).toBeDisabled();
    expect(input).toHaveValue("~/src/Remote project");
    await fireEvent.input(input, { target: { value: "~/../oops" } });
    expect(screen.getByRole("button", { name: "Done" })).toBeDisabled();
    await fireEvent.input(input, { target: { value: "~/src/my-project" } });
    await fireEvent.click(screen.getByRole("button", { name: "Done" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    await fireEvent.click(await screen.findByRole("button", { name: "~/src/my-project" }));
    await fireEvent.click(screen.getByRole("button", { name: "Home" }));
    await fireEvent.click(screen.getByRole("button", { name: "Cancel" }));
    const submit = screen.getByRole("button", { name: "Submit" });
    expect(submit).toBeDisabled();
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(screen.getByRole("button", { name: "~/src/my-project" })).toBeVisible();
    expect(screen.queryByRole("heading", { name: /Set up Remote project/ })).toBeNull();
    expect(screen.queryByRole("button", { name: "Cancel" })).toBeNull();
    expect(api.transfer).not.toHaveBeenCalled();
    api.list.mockResolvedValue({
      projects: [
        { ...workspace.project, path: "/src/my-project", workspaceId: "main" },
        {
          ...workspace.project,
          name: "topic",
          path: "/worktrees/new",
          workspaceId: "new",
          isWorktree: true,
          parentPath: "/src/my-project",
        },
      ],
      conversations: [],
    });
    await fireEvent.click(screen.getByRole("button", { name: "Push" }));
    await waitFor(() =>
      expect(api.transfer).toHaveBeenCalledWith(
        expect.objectContaining({ checkoutPath: "~/src/my-project", destinationHostId: "other" }),
        expect.any(Function),
        expect.any(AbortSignal),
      ),
    );
    await screen.findByText("Workspace ready.");
    expect(card).toHaveTextContent("Pushed to ~/src/my-project");
    expect(screen.getByTestId("prompt-interaction-container")).toHaveProperty("inert", false);
    expect(screen.getByTestId("prompt-input")).toHaveAttribute("contenteditable", "true");
    expect(screen.queryByRole("button", { name: "Push" })).toBeNull();
    expect(api.open).not.toHaveBeenCalled();
    expect(federation.draftTargets.get(draftId)?.workspace?.project.path).toBe("/worktrees/new");
    await waitFor(() => expect(screen.getByRole("button", { name: "Submit" })).toBeEnabled());
    await fireEvent.click(screen.getByRole("button", { name: "Submit" }));
    await waitFor(() =>
      expect(api.open).toHaveBeenCalledWith(
        "other",
        expect.objectContaining({
          conversationId: draftId,
          workspacePath: "/worktrees/new",
          firstPrompt: expect.objectContaining({ text: "hello" }),
        }),
      ),
    );
    expect(api.transfer).toHaveBeenCalledOnce();
  });

  it("sends Chat on a host without projects and shows the prompt inline during delivery", async () => {
    const { props, api } = federatedChatFixture();
    api.listAgents.mockResolvedValue({ agents: [{ id: "drift", name: "Drift" }] });
    api.list.mockResolvedValue({ projects: [], conversations: [] });
    let finish!: () => void;
    api.open.mockImplementationOnce(() => new Promise<void>((resolve) => (finish = resolve)));
    render(Harness, { props });
    await fireEvent.click(screen.getByRole("button", { name: /^Host: / }));
    await fireEvent.click(screen.getByRole("menuitem", { name: "Other Mac" }));
    await screen.findByRole("button", { name: "Agent" });
    await fireEvent.click(screen.getByRole("button", { name: "Submit" }));
    await waitFor(() =>
      expect(api.open).toHaveBeenCalledWith(
        "other",
        expect.objectContaining({
          workspacePath: "CHAT",
          firstPrompt: expect.objectContaining({ text: "hello", agentServer: "drift" }),
        }),
      ),
    );
    expect(screen.getByText("hello")).toBeVisible();
    expect(screen.getByRole("status", { name: "Working..." })).toBeVisible();
    expect(api.transfer).not.toHaveBeenCalled();
    expect(props.workspaceComposer.submitLocal).not.toHaveBeenCalled();
    finish();
  });

  it("refreshes the host agent catalog after settings and restores the selected agent", async () => {
    const { props, api, federation } = federatedChatFixture();
    let finishRefresh!: (catalog: RemoteAgentCatalog) => void;
    api.listAgents
      .mockResolvedValueOnce({
        agents: [
          { id: "drift", name: "Drift" },
          { id: "remote-codex", name: "Remote Codex", authenticated: false },
        ],
        defaultAgentServer: "drift",
      })
      .mockImplementationOnce(
        () =>
          new Promise((resolve) => {
            finishRefresh = resolve;
          }),
      );
    const draft = render(Harness, { props });
    await fireEvent.click(screen.getByRole("button", { name: /^Host: / }));
    await fireEvent.click(screen.getByRole("menuitem", { name: "Vakna" }));
    const agentPicker = await screen.findByRole("button", { name: "Agent" });
    expect(agentPicker).toHaveTextContent(/^Drift$/);
    expect(screen.queryByRole("button", { name: /Manage agents on/ })).toBeNull();
    expect(
      screen.getByRole("button", { name: /Change chat, project, or workspace/ }),
    ).toHaveTextContent("Chat");
    expect(screen.getByRole("button", { name: "Submit" })).toBeEnabled();
    expect(screen.getByRole("textbox", { name: "Prompt" })).toHaveAttribute(
      "contenteditable",
      "true",
    );

    await fireEvent.click(
      screen.getByRole("button", { name: /Change chat, project, or workspace/ }),
    );
    await fireEvent.click(screen.getByRole("menuitem", { name: "Main checkout" }));
    expect(screen.getByRole("button", { name: "Submit" })).toBeEnabled();
    await fireEvent.click(agentPicker);
    await fireEvent.click(screen.getByRole("menuitem", { name: /^Agent\b/ }));
    await fireEvent.click(screen.getByRole("menuitem", { name: "Remote Codex" }));
    expect(agentPicker).toHaveTextContent(/^Remote Codex$/);
    expect(screen.getByRole("button", { name: "Submit" })).toBeDisabled();
    expect(signIn).toHaveBeenCalledExactlyOnceWith(
      "remote-codex",
      expect.any(Function),
      expect.any(Function),
    );
    expect(props.onShowAgentSettings).not.toHaveBeenCalled();
    draft.unmount();

    render(Harness, { props });
    expect(screen.getByRole("button", { name: /^Host: / })).toHaveTextContent("Vakna");
    expect(screen.getByTestId("prompt-session-key")).toHaveTextContent(federation.unboundDraftId);
    expect(await screen.findByRole("button", { name: "Agent" })).toHaveTextContent(
      /^Remote Codex$/,
    );
    expect(screen.getByText(/requires authentication before it can start/)).toBeVisible();
    expect(screen.getByRole("button", { name: "Submit" })).toBeDisabled();
    expect(screen.getByText("Getting sign-in options…")).toBeVisible();
    const heading = screen.getByRole("heading", { name: /requires authentication/ });
    const card = heading.closest("section");
    const onState = signIn.mock.lastCall![1];
    onState(false);
    await tick();
    expect(screen.queryByText("Getting sign-in options…")).toBeNull();
    expect(screen.getByRole("heading", { name: /requires authentication/ })).toBe(heading);
    expect(heading.closest("section")).toBe(card);
    finishRefresh({ agents: [{ id: "remote-codex", name: "Remote Codex", authenticated: true }] });
    await waitFor(() => expect(screen.getByRole("button", { name: "Submit" })).toBeEnabled());
    expect(api.listAgents.mock.calls).toEqual([["vakna"], ["vakna"]]);
    expect(api.list.mock.calls).toEqual([["vakna"]]);
    expect(props.sessionRepo.createSession).not.toHaveBeenCalled();
  });

  it("ignores an old host response and keeps send blocked through catalog failure and empty retry", async () => {
    const { props, api, federation } = federatedChatFixture();
    let resolveOld!: (catalog: RemoteAgentCatalog) => void;
    api.listAgents
      .mockImplementationOnce(() => new Promise((resolve) => (resolveOld = resolve)))
      .mockRejectedValueOnce(new Error("connection lost"))
      .mockResolvedValueOnce({ agents: [] });
    const workspace = federation.projects.flatMap(({ workspaces }) => workspaces)[0];
    federation.draftTargets.set(federation.unboundDraftId, { hostId: "vakna", workspace });
    render(Harness, { props });
    expect(screen.queryByText("Loading agents…")).toBeNull();
    expect(screen.queryByText("using")).toBeNull();
    expect(screen.getByRole("button", { name: "Submit" })).toBeDisabled();

    await fireEvent.click(screen.getByRole("button", { name: /^Host: / }));
    await fireEvent.click(screen.getByRole("menuitem", { name: "Other Mac" }));
    expect(await screen.findByText("Couldn’t load agents")).toBeVisible();
    resolveOld({ agents: [{ id: "old", name: "Old agent" }] });
    await tick();
    expect(screen.queryByRole("button", { name: "Agent" })).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Submit" })).toBeDisabled();
    await fireEvent.click(screen.getByRole("button", { name: "Try again" }));
    const setup = await screen.findByRole("button", { name: "Set up an agent" });
    expect(screen.queryByTestId("prompt-interaction-container")).not.toBeInTheDocument();
    expect(screen.queryByText("using")).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: /^Host: / })).toHaveTextContent("Other Mac");
    await fireEvent.click(setup);
    expect(props.onShowAgentSettings).toHaveBeenCalledExactlyOnceWith("other");
    expect(api.listAgents.mock.calls).toEqual([["vakna"], ["other"], ["other"]]);
  });

  it("opens inline sign-in after a fresh remote rejection and keeps the draft for resubmission", async () => {
    const { props, api, federation } = federatedChatFixture();
    api.listAgents.mockResolvedValue({ agents: [{ id: "drift", name: "Drift" }] });
    api.verifyAgent.mockRejectedValueOnce({ data: { reason: "authenticationRequired" } });
    signIn.mockClear();
    const id = federation.unboundDraftId;
    const workspace = federation.projects.flatMap(({ workspaces }) => workspaces)[0];
    federation.draftTargets.set(id, { hostId: "vakna", workspace });
    render(Harness, { props });
    await screen.findByRole("button", { name: "Agent" });
    const submit = screen.getByRole("button", { name: "Submit" });
    await fireEvent.click(submit);
    await waitFor(() =>
      expect(signIn).toHaveBeenCalledExactlyOnceWith(
        "drift",
        expect.any(Function),
        expect.any(Function),
      ),
    );
    expect(submit).toBeDisabled();
    expect(api.transfer).not.toHaveBeenCalled();
    expect(api.open).not.toHaveBeenCalled();
    expect(props.onShowAgentSettings).not.toHaveBeenCalled();
    signIn.mock.lastCall![2]();
    await waitFor(() => expect(submit).toBeEnabled());
    expect(screen.getByTestId("prompt-session-key")).toHaveTextContent(id);
    expect(api.open).not.toHaveBeenCalled();
    await fireEvent.click(submit);
    await waitFor(() => expect(api.open).toHaveBeenCalledOnce());
  });

  it("verifies the selected remote agent only on submit and stops if the draft was closed", async () => {
    const { props, api, federation } = federatedChatFixture();
    let finishVerification!: () => void;
    api.verifyAgent.mockReturnValueOnce(
      new Promise<void>((resolve) => {
        finishVerification = resolve;
      }),
    );
    api.listAgents.mockResolvedValueOnce({ agents: [{ id: "drift", name: "Drift" }] });
    const id = federation.unboundDraftId;
    const workspace = federation.projects.flatMap(({ workspaces }) => workspaces)[0];
    federation.draftTargets.set(id, { hostId: "vakna", workspace });
    const draft = render(Harness, { props });

    await screen.findByRole("button", { name: "Agent" });
    expect(api.verifyAgent).not.toHaveBeenCalled();
    await fireEvent.click(screen.getByRole("button", { name: "Submit" }));
    expect(api.verifyAgent).toHaveBeenCalledExactlyOnceWith("vakna", "drift");
    expect(await screen.findByText("hello")).toBeVisible();
    expect(screen.getByRole("status", { name: "Working..." })).toBeVisible();
    expect(screen.queryByTestId("empty-state-container")).toBeNull();
    expect(screen.getByRole("button", { name: "Submit" })).toBeDisabled();

    draft.unmount();
    finishVerification();
    await waitFor(() => expect(federation.submittingDrafts.has(id)).toBe(false));
    expect(api.open).not.toHaveBeenCalled();
    expect(api.transfer).not.toHaveBeenCalled();
    expect(federation.draftTargets.get(id)?.hostId).toBe("vakna");
  });

  it("shows the first prompt inline until delivery and restores the composer on failure", async () => {
    const { props, api, federation } = federatedChatFixture();
    api.listAgents.mockResolvedValue({ agents: [{ id: "drift", name: "Drift" }] });
    let fail!: (error: Error) => void;
    api.open.mockImplementationOnce(() => new Promise<void>((_, reject) => (fail = reject)));
    const workspace = federation.projects[0].workspaces[0];
    federation.draftTargets.set(federation.unboundDraftId, { hostId: "vakna", workspace });
    const { container } = render(Harness, { props });
    await screen.findByRole("button", { name: "Agent" });
    await fireEvent.click(screen.getByRole("button", { name: "Submit" }));
    await waitFor(() => expect(api.open).toHaveBeenCalledOnce());
    const transcript = within(
      container.querySelector<HTMLElement>("[data-chat-transcript-content]")!,
    );
    expect(transcript.getByText("hello")).toBeVisible();
    expect(transcript.getByRole("status", { name: "Working..." })).toBeVisible();
    expect(screen.queryByRole("status", { name: "Loading conversation" })).toBeNull();
    expect(screen.getByTestId("prompt-config-controls-visibility")).toHaveTextContent("visible");
    fail(new Error("Connection lost"));
    expect(await screen.findByTestId("empty-state-container")).toBeVisible();
    expect(screen.queryByText("hello")).toBeNull();
    expect(screen.queryByRole("status", { name: "Working..." })).toBeNull();
    expect(screen.getByRole("button", { name: "Submit" })).toBeEnabled();
  });

  it("keeps the empty-state heading but disables the prompt when the selected agent requires auth", () => {
    const sessionRepo = makeSessionRepo({
      isPrompting: false,
      events: [],
      agents: {
        authRequiredForAgent: vi.fn(() => true),
      },
    });

    render(Harness, {
      props: {
        sessionRepo,
        conversationRepo: makeConversationRepo(),
      },
    });

    // The heading (with its agent picker) stays visible so the user can
    // switch to an agent they are logged in to; only the composer is disabled.
    expect(screen.getByTestId("empty-state-container")).toBeInTheDocument();
    expect(screen.getByText("Start a new conversation")).toBeInTheDocument();
    expect(screen.getByTestId("prompt-input")).toHaveAttribute("aria-disabled", "true");
    expect(screen.getByTestId("prompt-input")).toHaveAttribute("contenteditable", "false");
    expect(screen.getByRole("button", { name: "Submit" })).toBeDisabled();
  });

  it("keeps the prompt banners interactive when the selected agent requires auth", () => {
    const sessionRepo = makeSessionRepo({
      isPrompting: false,
      events: [],
      agents: {
        authRequiredForAgent: vi.fn(() => true),
      },
    });

    render(Harness, {
      props: {
        sessionRepo,
        conversationRepo: makeConversationRepo(),
        promptBannerText: "Injected prompt banner",
      },
    });

    // PE-2466: the agent update banner lives in this container. Marking the
    // whole container inert made its buttons unclickable with no visible cue,
    // and an out-of-date agent is a common reason authentication fails in the
    // first place, so the banners must stay reachable while the composer is not.
    const banner = screen.getByTestId("injected-prompt-banner");
    expect(banner.closest("[inert]")).toBeNull();
    expect(screen.getByTestId("prompt-interaction-container")).not.toHaveAttribute("inert");
    // The composer it sits above stays blocked.
    expect(screen.getByTestId("prompt-input")).toHaveAttribute("aria-disabled", "true");
    expect(screen.getByRole("button", { name: "Submit" })).toBeDisabled();
  });

  it("keeps the empty-state heading and prompt enabled when the selected agent is authenticated", () => {
    const sessionRepo = makeSessionRepo({
      isPrompting: false,
      events: [],
      agents: {
        authRequiredForAgent: vi.fn(() => false),
      },
    });

    render(Harness, {
      props: {
        sessionRepo,
        conversationRepo: makeConversationRepo(),
      },
    });

    expect(screen.getByTestId("empty-state-container")).toHaveTextContent(
      "Start a new conversation using",
    );
    expect(screen.getByTestId("prompt-input")).toHaveAttribute("aria-disabled", "false");
    expect(screen.getByTestId("prompt-input")).toHaveAttribute("contenteditable", "true");
    expect(screen.getByRole("button", { name: "Submit" })).not.toBeDisabled();
  });

  it("does not render the page-level agent control or error in the empty state", () => {
    const sessionRepo = makeSessionRepo({
      sessionId: null,
      conversationId: "conversation-error",
      isPrompting: false,
      events: [],
      agents: {
        restart: vi.fn().mockResolvedValue(undefined),
        nonSessionErrorFor: vi.fn(
          () =>
            new ACPError({
              code: -32603,
              message: "ACP agent server exited",
              data: { error: "credential expired: Failed to authenticate" },
            }),
        ),
      },
    });

    render(Harness, {
      props: {
        sessionRepo,
        conversationRepo: makeConversationRepo(),
        activeConversationId: "conversation-error",
      },
    });

    expect(screen.getByText("Start a new conversation")).toBeInTheDocument();
    expect(screen.queryByText("Agent:")).not.toBeInTheDocument();
    expect(screen.queryByTestId("acp-empty-agent-error")).not.toBeInTheDocument();
    expect(sessionRepo.agents.restart).not.toHaveBeenCalled();
  });

  it("keeps an editable composer mounted while history is loading", async () => {
    const history = writable({ loading: true });
    const state = fromStore(history);
    const sessionRepo = makeSessionRepo({ events: [], isPrompting: false });
    Object.defineProperty(sessionRepo, "sessionLoadState", {
      get: () => ({ status: state.current.loading ? "loading" : "success" }),
    });
    render(Harness, { props: { sessionRepo, conversationRepo: makeConversationRepo() } });
    const editor = screen.getByRole("textbox", { name: "Prompt" });
    expect(editor).toHaveAttribute("contenteditable", "true");
    expect(screen.getByRole("button", { name: "Submit" })).toBeDisabled();
    expect(screen.getByRole("status", { name: "Loading conversation" })).toBeInTheDocument();
    expect(screen.queryByText("Start a new conversation")).not.toBeInTheDocument();
    editor.textContent = "A draft composed during loading";
    editor.focus();
    history.set({ loading: false });
    await tick();
    expect(screen.queryByRole("status", { name: "Loading conversation" })).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Submit" })).toBeEnabled();
    expect(screen.getByRole("textbox", { name: "Prompt" })).toBe(editor);
    expect(editor).toHaveTextContent("A draft composed during loading");
    expect(editor).toHaveFocus();
  });

  it("offers local recovery when the initial navigation snapshot fails", async () => {
    appState.update((state) => ({
      ...state,
      environment: { ...state.environment, assistantHost: "desktop" },
    }));
    const conversations = makeConversationRepo({
      refreshState: { status: "failure", error: new Error("offline") },
    });
    render(Harness, {
      props: { sessionRepo: makeSessionRepo({ events: [] }), conversationRepo: conversations },
    });
    expect(screen.getByRole("status", { name: "Conversation unavailable" })).toHaveTextContent(
      "Couldn’t load your conversations.",
    );
    await fireEvent.click(screen.getByRole("button", { name: "Try again" }));
    await waitFor(() => expect(conversations.refresh).toHaveBeenCalled());
  });

  it("keeps sending blocked when configured agents could not be loaded", () => {
    appState.update((state) => ({
      ...state,
      environment: { ...state.environment, assistantHost: "desktop" },
    }));
    render(Harness, {
      props: {
        sessionRepo: makeSessionRepo({ events: [], isPrompting: false }),
        conversationRepo: makeConversationRepo(),
        agentServersState: { status: "failure" },
      },
    });
    expect(screen.getByRole("status", { name: "Conversation unavailable" })).toHaveTextContent(
      "Couldn’t load your agents.",
    );
    expect(screen.getByRole("button", { name: "Submit" })).toBeDisabled();
  });

  it("keys an unresolved conversation draft by the selected conversation", async () => {
    const sessionRepo = makeSessionRepo();
    sessionRepo.getSessionByConversationId = vi.fn(() => null);
    render(Harness, {
      props: {
        sessionRepo,
        conversationRepo: makeConversationRepo(),
        activeConversationId: "conversation-unresolved",
      },
    });
    expect(screen.getByTestId("prompt-session-key")).toHaveTextContent("conversation-unresolved");
    expect(screen.getByRole("button", { name: "Submit" })).toBeDisabled();
  });

  it.each([
    { isRemote: false, status: "completed" },
    { isRemote: true, status: "cancelled" },
    { isRemote: true, status: "failed" },
  ])(
    "keeps Working mounted from submit through a $status turn (remote=$isRemote)",
    async ({ isRemote, status }) => {
      appState.update((state) => ({
        ...state,
        environment: { ...state.environment, assistantHost: "desktop", isRemote },
      }));
      const f = ownedSessionFixture();
      f.append("sessionBound", f.binding);
      f.message("previous", "Earlier prompt", "prior");
      try {
        const session = (await f.open())!;
        render(Harness, {
          props: {
            sessionRepo: f.repo,
            activeConversationId: "a",
            conversationRepo: makeConversationRepo(),
          },
        });
        const working = () => screen.queryByRole("status", { name: "Working..." });
        await waitFor(() => expect(screen.getByText("Earlier prompt")).toBeVisible());
        expect(working()).toBeNull();
        // Acknowledge the command, but hold its log rows until after the optimistic render.
        f.methods.sendBlocks.mockImplementationOnce(async ({ commandId }) => ({
          commandId,
          seq: session.stream.cursor + 2,
        }));
        const sent = f.scope.send("hello", undefined);
        await tick();
        const indicator = screen.getByRole("status", { name: "Working..." });
        await vi.waitFor(() => expect(f.methods.sendBlocks).toHaveBeenCalledOnce());
        const { commandId } = f.methods.sendBlocks.mock.calls[0]![0];
        const applied = async (seq: number) => {
          await session.stream.waitFor(() => session.stream.cursor >= seq);
          await tick();
          expect(working()).toBe(indicator);
        };
        await applied(f.append("turnStarted", { turnId: "turn" }));
        await applied(f.message(commandId, "hello"));
        await applied(
          f.append("acp", {
            method: "session/update",
            params: {
              sessionId: session.sessionId,
              update: {
                sessionUpdate: "agent_message_chunk",
                content: { type: "text", text: "reply" },
              },
            },
          }),
        );
        f.append("turnEnded", { turnId: "turn", status });
        await sent;
        await tick();
        expect(working()).toBeNull();
      } finally {
        f.repo.dispose();
      }
    },
  );

  it("keeps the transcript visible while a first-send session is being created", async () => {
    const sessionRepo = makeSessionRepo({
      sessionId: null,
      conversationId: "conversation-new",
      isPrompting: false,
      isSending: true,
      setupStatus: "Creating session...",
      sessionLoadState: { status: "loading" },
      sessionLoadIntent: "new",
      events: [
        {
          eventKind: "user_message",
          messageId: null,
          content: [{ type: "text", text: "hello" }],
        },
      ],
    });

    const rendered = render(Harness, {
      props: {
        sessionRepo,
        conversationRepo: makeConversationRepo(),
        activeConversationId: "conversation-new",
      },
    });

    expect(rendered.container.querySelector("[data-user-message]")).toBeInTheDocument();
    expect(screen.getByText("Creating session...")).toBeInTheDocument();
    expect(screen.queryByText("Start a new conversation")).not.toBeInTheDocument();
  });

  it("shows read-only feedback and disables sending for read-only sessions", async () => {
    render(Harness, {
      props: {
        sessionRepo: makeSessionRepo({ isReadOnly: true }),
        conversationRepo: makeConversationRepo(),
      },
    });

    expect(await screen.findByText("Read-only conversation")).toBeVisible();
    expect(screen.getByRole("textbox", { name: "Prompt" })).toHaveAttribute(
      "contenteditable",
      "false",
    );
    expect(screen.getByRole("textbox", { name: "Prompt" })).toHaveAttribute(
      "aria-disabled",
      "true",
    );
    expect(screen.getByRole("button", { name: "Submit" })).toBeDisabled();

    await fireEvent.click(screen.getByRole("button", { name: "Dismiss read-only notice" }));

    expect(screen.queryByText("Read-only conversation")).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Submit" })).toBeDisabled();
  });

  it("reuses the compact config picker without the empty-state option card", async () => {
    const sessionRepo = makeSessionRepo({
      sessionId: "s-empty",
      isPrompting: false,
      events: [],
      configOptions: [
        {
          type: "select",
          id: "model",
          name: "Model",
          category: "model",
          currentValue: "sonnet",
          options: [
            { value: "sonnet", name: "Sonnet" },
            { value: "opus", name: "Opus" },
          ],
        },
        {
          type: "select",
          id: "mode",
          name: "Mode",
          category: "mode",
          currentValue: "plan",
          options: [
            { value: "plan", name: "Plan" },
            { value: "code", name: "Code" },
          ],
        },
      ],
    });

    const rendered = render(Harness, {
      props: {
        sessionRepo,
        conversationRepo: makeConversationRepo(),
      },
    });

    const emptyStateHeader = screen.getByTestId("empty-state-container");
    expect(within(emptyStateHeader).getByText("Start a new conversation")).toBeInTheDocument();
    expect(within(emptyStateHeader).getByText("using")).toBeInTheDocument();
    expect(
      within(emptyStateHeader).queryByText("Start a new conversation in"),
    ).not.toBeInTheDocument();
    expect(emptyStateHeader).toHaveTextContent("Start a new conversation using");
    expect(within(emptyStateHeader).getByText("Start a new conversation").nextElementSibling).toBe(
      within(emptyStateHeader).getByText("using"),
    );
    expect(screen.queryByText("Agent:")).not.toBeInTheDocument();
    expect(screen.queryByText("Model:")).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Sonnet" })).not.toBeInTheDocument();
    expect(screen.queryByText("Mode:")).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Plan" })).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Agent, model and options" })).toBeInTheDocument();

    const newConversationView = rendered.container.querySelector(
      "[data-new-conversation-view-centered]",
    );
    const emptyState = rendered.container.querySelector("[data-centered-layout]");
    const composer = rendered.container.querySelector("[data-acp-composer]");
    expect(newConversationView).toHaveAttribute("data-new-conversation-view-centered", "true");
    expect(emptyState).toHaveAttribute("data-centered-layout", "true");
    expect(composer).toHaveAttribute("data-new-conversation-centered", "true");
    expect(screen.getByTestId("prompt-config-controls-visibility")).toHaveTextContent("hidden");

    await fireEvent.click(screen.getByRole("button", { name: "Submit" }));

    expect(newConversationView).toHaveAttribute("data-new-conversation-view-centered", "false");
    expect(emptyState).toHaveAttribute("data-centered-layout", "false");
    expect(composer).toHaveAttribute("data-new-conversation-centered", "false");
    expect(screen.getByTestId("prompt-config-controls-visibility")).toHaveTextContent("visible");
  });

  it("renders the ACP plan-mode banner and toggles it off", async () => {
    const sessionRepo = makeSessionRepo({
      isPlanModeActive: true,
      canTogglePlanMode: true,
    });

    render(Harness, {
      props: {
        sessionRepo,
        conversationRepo: makeConversationRepo(),
      },
    });

    expect(screen.getByText("Plan mode")).toBeInTheDocument();
    await fireEvent.click(screen.getByRole("button", { name: "Disable Plan Mode" }));

    expect(sessionRepo.togglePlanMode).toHaveBeenCalledTimes(1);
  });

  it("suppresses the plan-mode banner for collaboration plan mode", async () => {
    const sessionRepo = makeSessionRepo({
      isPlanModeActive: true,
      canTogglePlanMode: true,
      planModeViaCollaboration: true,
      collaborationModeSurface: "plan-toggle",
    });

    render(Harness, {
      props: {
        sessionRepo,
        conversationRepo: makeConversationRepo(),
      },
    });

    // Collaboration agents surface plan state as the compact chip beside the
    // mode control (see PlanModeIndicator.test.ts), not the full-width banner.
    expect(screen.queryByText("Plan mode")).not.toBeInTheDocument();
  });

  it("renders the session plan only when it has entries", async () => {
    const sessionRepo = makeSessionRepo({
      isPrompting: false,
      plan: {
        entries: [
          { content: "alpha", priority: "medium", status: "completed" },
          { content: "beta", priority: "medium", status: "pending" },
        ],
      },
    });

    const { unmount } = render(Harness, {
      props: {
        sessionRepo,
        conversationRepo: makeConversationRepo(),
      },
    });

    expect(screen.getByText("Completed 1 of 2 steps")).toBeInTheDocument();
    unmount();

    render(Harness, {
      props: {
        sessionRepo: makeSessionRepo({
          isPrompting: false,
          plan: { entries: [] },
        }),
        conversationRepo: makeConversationRepo(),
      },
    });

    expect(screen.queryByText("Completed 0 of 0 steps")).not.toBeInTheDocument();
    expect(screen.queryByText("alpha")).not.toBeInTheDocument();
    expect(screen.queryByText("beta")).not.toBeInTheDocument();
  });

  it("dismisses the current session plan", async () => {
    const sessionRepo = makeSessionRepo({
      isPrompting: false,
      plan: {
        entries: [
          { content: "alpha", priority: "medium", status: "completed" },
          { content: "beta", priority: "medium", status: "pending" },
        ],
      },
    });

    render(Harness, {
      props: {
        sessionRepo,
        conversationRepo: makeConversationRepo(),
      },
    });

    await fireEvent.click(screen.getByRole("button", { name: "Dismiss todo list" }));

    expect(screen.queryByText("Completed 1 of 2 steps")).not.toBeInTheDocument();
    expect(screen.queryByText("alpha")).not.toBeInTheDocument();
    expect(screen.queryByText("beta")).not.toBeInTheDocument();
  });

  it("renders ACP image content inline from agent messages", async () => {
    const sessionRepo = makeSessionRepo({
      isPrompting: false,
      events: [
        {
          eventKind: "agent_message",
          messageId: "m-image",
          content: [
            {
              type: "image",
              mimeType: "image/png",
              data: imageData,
              uri: "/workspace/screenshot.png",
            },
          ],
        },
      ],
    });

    render(Harness, {
      props: {
        sessionRepo,
        conversationRepo: makeConversationRepo(),
      },
    });

    const image = screen.getByAltText("Image");
    expect(image).toHaveAttribute("src", `data:image/png;base64,${imageData}`);
    expect(image).toHaveAttribute("data-camber-image-path", "/workspace/screenshot.png");
    expect(image).toHaveAttribute("data-camber-image-name", "/workspace/screenshot.png");
    expect(screen.queryByRole("region", { name: "Image preview" })).not.toBeInTheDocument();
  });

  it("routes transcript image context menus through the desktop image handler", async () => {
    hostMessageSender.mockImplementation((method: string) => {
      if (method === "getDesktopSettings") {
        return Promise.resolve({
          fileOpeners: [
            { id: "poolside", label: "In-app viewer", kind: "inApp" },
            { id: "default", label: "Default macOS app", kind: "default" },
          ],
        });
      }
      return Promise.resolve(undefined);
    });

    render(Harness, {
      props: {
        sessionRepo: makeSessionRepo({
          isPrompting: false,
          events: [
            {
              eventKind: "agent_message",
              messageId: "m-image-menu",
              content: [
                {
                  type: "image",
                  mimeType: "image/png",
                  data: imageData,
                  uri: "/workspace/screenshot.png",
                },
              ],
            },
          ],
        }),
        conversationRepo: makeConversationRepo(),
      },
    });

    const image = screen.getByAltText("Image");
    const previousAppState = get(appState);
    appState.set({
      ...previousAppState,
      environment: { ...previousAppState.environment, assistantHost: "desktop" },
    });
    await tick();
    expect(get(appState).environment.assistantHost).toBe("desktop");

    const event = new MouseEvent("contextmenu", {
      bubbles: true,
      cancelable: true,
      clientX: 24,
      clientY: 36,
    });
    image.dispatchEvent(event);

    await waitFor(() => {
      expect(hostMessageSender).toHaveBeenCalledWith("getDesktopSettings", []);
    });
  });

  it.each(["git status --porcelain", null])(
    "shows Codex access and uses the parent command only when the requested command is absent (%s)",
    (command) => {
      const sessionRepo = makeSessionRepo({
        events: [
          {
            eventKind: "tool_call",
            toolCallId: "tool-1",
            title: "make check",
            kind: "execute",
            status: "in_progress",
            rawInput: { command: "make check" },
            content: [],
          },
        ],
        pendingPermissionRequests: [
          {
            id: "permission-1",
            agentServer: "codex-acp",
            sessionId: "s-current",
            toolCall: {
              toolCallId: "tool-1",
              kind: "execute",
              status: "pending",
              title: `${command ?? "Run command"} — Check state`,
              rawInput: {
                threadId: "native",
                turnId: "turn",
                itemId: "tool-1",
                approvalId: "child",
                command,
                cwd: "/tmp/work",
                reason: "Check state",
                additionalPermissions: {
                  fileSystem: { write: ["/tmp/extra"] },
                  network: { enabled: true },
                },
                networkApprovalContext: { host: "example.org", protocol: "https" },
              },
            },
            options: [
              { optionId: "allow-once", kind: "allow_once", name: "Allow once" },
              { optionId: "reject", kind: "reject_once", name: "Deny" },
            ],
          },
        ],
      });
      render(Harness, { props: { sessionRepo, conversationRepo: makeConversationRepo() } });
      const el = screen.getByTestId("acp-permission-request");
      if (command) expect(el).not.toHaveTextContent("make check");
      expect(el).toHaveTextContent("Check state");
      expect(el).toHaveTextContent("/tmp/work");
      expect(el).toHaveTextContent(command ?? "make check");
      expect(el).toHaveTextContent("/tmp/extra");
      expect(el).toHaveTextContent("https://example.org");
    },
  );

  it("renders pending ACP permission requests and submits the selected option", async () => {
    const toolCallContext = {
      eventKind: "tool_call",
      toolCallId: "tool-1",
      title: 'Greet from the workspace: cd ./ && echo "hello"',
      kind: "execute",
      status: "pending",
      rawInput: undefined,
      content: [],
    };
    const sessionRepo = makeSessionRepo({
      events: [toolCallContext],
      plan: {
        entries: [
          { content: "Inspect permission layout", priority: "high", status: "completed" },
          { content: "TODO: follow up after approval", priority: "medium", status: "pending" },
        ],
      },
      pendingPermissionRequests: [
        {
          id: "permission-1",
          agentServer: "poolside",
          sessionId: "s-current",
          toolCall: {
            toolCallId: "tool-1",
            title: 'Greet from the workspace: cd ./ && echo "hello"',
            kind: "execute",
            _meta: { "camber/permission_command_heads": ["cd", "echo"] },
            rawInput: { cmd: 'cd ./ && echo "hello"' },
          },
          options: [
            { optionId: "allow-once", kind: "allow_once", name: "Allow once" },
            {
              optionId: "allow-always",
              kind: "allow_always",
              name: "Always allow: gh pr checks 123 *",
              _meta: { "camber/permission_suggested_rules": ["gh pr checks 123 *"] },
            },
            { optionId: "reject-once", kind: "reject_once", name: "Deny" },
          ],
        },
      ],
    });

    render(Harness, {
      props: {
        sessionRepo,
        conversationRepo: makeConversationRepo(),
      },
    });

    const permissionRequest = screen.getByTestId("acp-permission-request");
    expect(permissionRequest).toBeInTheDocument();
    expect(screen.queryByText("TODO: follow up after approval")).not.toBeInTheDocument();
    expect(screen.getByText("poolside wants to")).toBeInTheDocument();
    expect(screen.getByText("execute")).toBeInTheDocument();
    expect(screen.getByText("cd, echo")).toBeInTheDocument();
    expect(screen.getByText("$")).toBeInTheDocument();
    expect(within(permissionRequest).getByText("Greet from the workspace")).toBeInTheDocument();
    expect(screen.getByText("Allow Once")).toBeInTheDocument();
    expect(screen.getByText("Deny")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Pick a broader allow rule" })).toBeInTheDocument();

    await fireEvent.click(screen.getByRole("button", { name: "Allow once" }));

    expect(sessionRepo.selectPermissionOption).toHaveBeenCalledWith("permission-1", "allow-once");
  });

  it("renders ACP permission tool call content before raw input", async () => {
    const sessionRepo = makeSessionRepo({
      pendingPermissionRequests: [
        {
          id: "permission-plan",
          agentServer: "poolside",
          sessionId: "s-current",
          toolCall: {
            toolCallId: "tool-plan",
            title: "Ready to code?",
            kind: "switch_mode",
            rawInput: { plan: "# Raw plan should not be the primary display" },
            content: [
              {
                type: "content",
                content: {
                  type: "text",
                  text: "## Implementation Plan\n\n- Add one README note",
                },
              },
            ],
          },
          options: [
            { optionId: "allow-once", kind: "allow_once", name: "Allow once" },
            { optionId: "reject-once", kind: "reject_once", name: "Deny" },
          ],
        },
      ],
    });

    render(Harness, {
      props: {
        sessionRepo,
        conversationRepo: makeConversationRepo(),
      },
    });

    expect(await screen.findByText("Implementation Plan")).toBeInTheDocument();
    expect(await screen.findByText("Add one README note")).toBeInTheDocument();
    expect(screen.queryByText(/Raw plan should not be the primary display/)).toBeNull();
  });

  it("renders multiline ACP execute permission titles from the command head", async () => {
    const command = `git commit -m "$(cat <<'EOF'
feat: improve ACP tool rendering

Co-Authored-By: Claude Opus 4.6 <noreply@anthropic.com>
EOF
)"`;
    const sessionRepo = makeSessionRepo({
      pendingPermissionRequests: [
        {
          id: "permission-commit",
          agentServer: "codex",
          sessionId: "s-current",
          toolCall: {
            toolCallId: "tool-commit",
            title: command,
            kind: "execute",
            rawInput: {
              command: ["/bin/zsh", "-lc", command],
              parsed_cmd: [{ cmd: command, type: "unknown" }],
            },
            content: [
              {
                type: "content",
                content: {
                  type: "text",
                  text: `Do you want to run this command?\nProposed Amendment: /bin/zsh\n-lc\n${command}`,
                },
              },
            ],
          },
          options: [
            { optionId: "allow-once", kind: "allow_once", name: "Allow once" },
            { optionId: "reject-once", kind: "reject_once", name: "Deny" },
          ],
        },
      ],
    });

    render(Harness, {
      props: {
        sessionRepo,
        conversationRepo: makeConversationRepo(),
      },
    });

    const permissionRequest = screen.getByTestId("acp-permission-request");
    const header = permissionRequest.querySelector(".group\\/header");
    expect(header).not.toBeNull();
    expect(within(header as HTMLElement).getByText("codex wants to")).toBeInTheDocument();
    expect(within(header as HTMLElement).getByText("execute")).toBeInTheDocument();
    expect(within(header as HTMLElement).getByText("git")).toBeInTheDocument();
    expect(within(header as HTMLElement).queryByText("Claude")).not.toBeInTheDocument();
    const commandBlock = within(permissionRequest).getByTestId("acp-permission-command");
    expect(commandBlock).toHaveClass("max-h-56", "overflow-auto", "overscroll-contain");
    expect(commandBlock.querySelector("pre")).toHaveClass("whitespace-pre-wrap", "break-all");
    expect(commandBlock.querySelector("span.select-none")).toHaveClass(
      "text-psx-foreground-secondary",
    );
    expect(permissionRequest).toHaveTextContent("git commit -m");
    expect(permissionRequest).toHaveTextContent("feat: improve ACP tool rendering");
    expect(permissionRequest).toHaveTextContent("Co-Authored-By: Claude Opus 4.6");
  });

  it("renders ACP permission diff content without requiring a tool context", async () => {
    const sessionRepo = makeSessionRepo({
      pendingPermissionRequests: [
        {
          id: "permission-edit",
          agentServer: "poolside",
          sessionId: "s-current",
          toolCall: {
            toolCallId: "tool-edit",
            title: "Update README.md",
            kind: "edit",
            content: [
              {
                type: "diff",
                path: "/workspace/README.md",
                oldText: "Before\n",
                newText: "After\n",
              },
            ],
          },
          options: [
            { optionId: "allow-once", kind: "allow_once", name: "Allow once" },
            { optionId: "reject-once", kind: "reject_once", name: "Deny" },
          ],
        },
      ],
    });

    render(Harness, {
      props: {
        sessionRepo,
        conversationRepo: makeConversationRepo(),
      },
    });

    const permissionRequest = screen.getByTestId("acp-permission-request");
    expect(permissionRequest).toBeInTheDocument();
    expect(screen.getByText("After")).toBeInTheDocument();
    expect(
      within(permissionRequest).getByRole("button", { name: "copy to clipboard" }),
    ).toBeInTheDocument();
  });

  it("submits ACP permission override rules from the broader allow dropdown", async () => {
    const sessionRepo = makeSessionRepo({
      pendingPermissionRequests: [
        {
          id: "permission-1",
          agentServer: "poolside",
          sessionId: "s-current",
          toolCall: {
            toolCallId: "tool-1",
            title: "Run gh command",
            kind: "execute",
            rawInput: { cmd: "gh pr checks 123" },
          },
          options: [
            { optionId: "allow-once", kind: "allow_once", name: "Allow once" },
            {
              optionId: "allow-always",
              kind: "allow_always",
              name: "Always allow: gh pr checks 123 *",
              _meta: { "camber/permission_suggested_rules": ["gh pr checks 123 *"] },
            },
            { optionId: "reject-once", kind: "reject_once", name: "Deny" },
          ],
        },
      ],
    });

    render(Harness, {
      props: {
        sessionRepo,
        conversationRepo: makeConversationRepo(),
      },
    });

    await fireEvent.click(screen.getByRole("button", { name: "Pick a broader allow rule" }));
    await fireEvent.click(screen.getByRole("button", { name: "gh pr *" }));

    expect(sessionRepo.selectPermissionOption).toHaveBeenCalledWith(
      "permission-1",
      "allow-always",
      ["gh pr *"],
    );
  });

  it("renders the full initialize stderr in the transcript after a command rejection", async () => {
    const message = "acpproxy: initialize: " + "agent stderr ".repeat(60) + "CODEX_HOME is missing";
    const sessionRepo = makeSessionRepo({
      promptError: {
        error: new ACPError({ code: -32040, message, data: { reason: "AGENT_REJECTED" } }),
      },
    });
    render(Harness, { props: { sessionRepo, conversationRepo: makeConversationRepo() } });
    expect(await screen.findByTestId("error-message")).toHaveTextContent(message);
  });

  it("renders prompt errors below the transcript and retries the failed prompt", async () => {
    const sessionRepo = makeSessionRepo({
      isPrompting: false,
      promptError: {
        error: new ACPError({
          code: -32603,
          message: "Internal error",
          data: { details: "prompt rejected" },
        }),
      },
    });

    render(Harness, {
      props: {
        sessionRepo,
        conversationRepo: makeConversationRepo(),
      },
    });

    expect(await screen.findByTestId("error-message")).toHaveTextContent(
      "Could not send prompt: prompt rejected",
    );
    await fireEvent.click(screen.getByRole("button", { name: "Retry" }));

    expect(sessionRepo.retryLastPrompt).toHaveBeenCalledTimes(1);
  });

  it.each([false, true])(
    "keeps unexpected exits inline after the latest message on desktop (remote=%s)",
    async (isRemote) => {
      appState.update((state) => ({
        ...state,
        environment: { ...state.environment, assistantHost: "desktop", isRemote },
      }));
      const f = ownedSessionFixture();
      f.append("sessionBound", f.binding);
      f.message("previous", "Earlier prompt", "prior");
      try {
        await f.open();
        const { container } = render(Harness, {
          props: {
            sessionRepo: f.repo,
            activeConversationId: "a",
            conversationRepo: makeConversationRepo(),
          },
        });
        const message = await screen.findByText("Earlier prompt");
        f.repo.handleAgentServerDidExit("codex");
        await tick();
        expect(screen.queryByRole("button", { name: "Reconnect" })).toBeNull();
        f.repo.handleAgentServerDidExit("codex", "exit status 17");
        const reconnect = await screen.findByRole("button", { name: "Reconnect" });
        expect(container.querySelector("[data-chat-transcript-content]")).toContainElement(
          reconnect,
        );
        expect(
          message.compareDocumentPosition(reconnect) & Node.DOCUMENT_POSITION_FOLLOWING,
        ).toBeTruthy();
      } finally {
        f.repo.dispose();
      }
    },
  );
  it.each([true, false])(
    "keeps desktop reconnect in the transcript (loaded rows %s)",
    async (loaded) => {
      appState.update((state) => ({
        ...state,
        environment: { ...state.environment, assistantHost: "desktop" },
      }));
      const sessionRepo = makeSessionRepo({
        isPrompting: false,
        ...(!loaded && { events: [] }),
        sessionLoadState: {
          status: "failure",
          error: new ACPError({ code: -32040, message: "FORBIDDEN" }),
        },
      });
      const { container } = render(Harness, {
        props: {
          sessionRepo,
          activeConversationId: sessionRepo.conversationId,
          conversationRepo: makeConversationRepo({
            sessions: [
              { id: sessionRepo.conversationId, sessionId: "s-current", cwd: "/workspace" },
            ],
          }),
        },
      });
      const transcript = container.querySelector("[data-chat-transcript-content]");
      expect(transcript).toContainElement(await screen.findByTestId("error-message"));
      expect(transcript).toHaveTextContent("Error: FORBIDDEN");
      expect(screen.queryByTestId("empty-state-container")).toBeNull();
      if (loaded) expect(transcript).toHaveTextContent("hello");
      else expect(container.querySelector("[data-review-slot]")).toBeNull();
      const reconnect = screen.getByRole("button", { name: "Reconnect" });
      expect(transcript).toContainElement(reconnect);
      await fireEvent.click(reconnect);
      expect(sessionRepo.retryAfterError).toHaveBeenCalledTimes(1);
    },
  );

  it("renders server errors below the transcript and reconnects", async () => {
    const sessionRepo = makeSessionRepo({
      isPrompting: false,
      sessionLoadState: {
        status: "failure",
        error: new ACPError({
          code: -32603,
          message: "server exited",
          data: { error: "credential expired" },
        }),
      },
    });

    render(Harness, {
      props: {
        sessionRepo,
        conversationRepo: makeConversationRepo(),
      },
    });

    expect(await screen.findByTestId("error-message")).toHaveTextContent(
      "Error: credential expired",
    );
    await fireEvent.click(screen.getByRole("button", { name: "Reconnect" }));

    expect(sessionRepo.retryAfterError).toHaveBeenCalledTimes(1);
  });

  it("clears unread for the active chat when the host app is focused", async () => {
    const sessionRepo = makeSessionRepo({
      getConversationStatus: vi.fn(() => ({
        working: false,
        waitingForUser: false,
        unread: true,
      })),
    });

    render(Harness, {
      props: {
        sessionRepo,
        conversationRepo: makeConversationRepo(),
      },
    });

    await waitFor(() =>
      expect(sessionRepo.clearUnread).toHaveBeenCalledWith("s-current", "poolside"),
    );
  });

  it("does not clear unread for the active chat while the host app is unfocused", async () => {
    const previousAppState = get(appState);
    appState.set({
      ...previousAppState,
      isEditorFocused: false,
    });
    const sessionRepo = makeSessionRepo({
      getConversationStatus: vi.fn(() => ({
        working: false,
        waitingForUser: false,
        unread: true,
      })),
    });

    render(Harness, {
      props: {
        sessionRepo,
        conversationRepo: makeConversationRepo(),
      },
    });

    await screen.findByTestId("prompt-mock-root");

    expect(sessionRepo.clearUnread).not.toHaveBeenCalled();
  });

  it("jumps to the bottom when an existing ACP session transcript mounts", async () => {
    const scrollToBottom = vi.spyOn(ScrollManager.prototype, "scrollToBottom");
    const sessionRepo = makeSessionRepo({
      isPrompting: false,
      events: [
        {
          eventKind: "user_message",
          messageId: "m1",
          content: [{ type: "text", text: "first" }],
        },
        {
          eventKind: "agent_message",
          messageId: "m2",
          content: [{ type: "text", text: "second" }],
        },
      ],
    });

    render(Harness, {
      props: {
        sessionRepo,
        conversationRepo: makeConversationRepo(),
      },
    });

    await waitFor(() => expect(scrollToBottom).toHaveBeenCalledWith("instant"));
    scrollToBottom.mockRestore();
  });

  it("paints a known worktree footer before the selected conversation publishes its history", async () => {
    const state = get(appState);
    appState.set({ ...state, environment: { ...state.environment, assistantHost: "desktop" } });
    const repo = makeSessionRepo({ events: [], isPrompting: false });
    try {
      gitStatusMock.mockResolvedValue(gitStatus({ branch: "topic" }));
      render(Harness, {
        props: {
          sessionRepo: repo,
          conversationRepo: makeConversationRepo({
            sessions: [{ id: repo.conversationId, cwd: "/workspace", sessionId: "bound" }],
          }),
        },
      });

      expect(await screen.findByTestId("desktop-git-changes-summary")).toHaveTextContent("topic");
    } finally {
      appState.set(state);
    }
  });

  it("reveals late-mounted content while its file-exists request is still pending", async () => {
    appState.update((s) => ({ ...s, environment: { ...s.environment, assistantHost: "desktop" } }));
    const check = stallFileCheck();
    const repo = makeSessionRepo({
      events: [
        {
          eventKind: "agent_message",
          messageId: "file",
          content: [{ type: "text", text: "Read `src/main.ts`" }],
        },
      ],
      isPrompting: false,
    });
    Object.assign(repo.getSessionByConversationId(repo.conversationId), { appliedSeq: 10 });
    const loaded = writable(false);
    const state = fromStore(loaded);
    const conversations = makeConversationRepo();
    Object.defineProperty(conversations, "refreshState", {
      get: () => ({ status: state.current ? "success" : "loading" }),
    });
    try {
      const { container } = render(Harness, {
        props: { sessionRepo: repo, conversationRepo: conversations },
      });
      expect(container.querySelector("[data-chat-transcript-content]")).toBeNull();
      await new Promise(requestAnimationFrame);
      loaded.set(true);
      await waitFor(() => expect(check).toHaveBeenCalled());
      await waitFor(
        () => expect(container.querySelector(".markdown[data-markdown-pending]")).toBeVisible(),
        { timeout: 2000 },
      );
    } finally {
      check.mockRestore();
    }
  });

  it("keeps the first row in place while the earlier-page spinner appears", async () => {
    const repo = makeSessionRepo({ isPrompting: false });
    const busy = writable(false);
    const state = fromStore(busy);
    Object.defineProperty(repo.getSessionByConversationId(repo.conversationId), "loadingOlder", {
      get: () => state.current,
    });
    const { container } = render(Harness, {
      props: { sessionRepo: repo, conversationRepo: makeConversationRepo() },
    });
    const content = container.querySelector<HTMLElement>("[data-chat-transcript-content]")!;
    const row = content.querySelector(".virtual-list__row")!;
    const before = row.getBoundingClientRect().top;
    busy.set(true);
    await tick();
    expect(content.querySelector(".spinner")).toBeVisible();
    expect(row.getBoundingClientRect().top).toBe(before);
    busy.set(false);
    await tick();
    expect(content.querySelector(".spinner")).toBeNull();
    expect(row.getBoundingClientRect().top).toBe(before);
  });
  it("paces failed earlier-page reads during a wheel gesture", async () => {
    const repo = makeSessionRepo();
    const session = repo.getSessionByConversationId(repo.conversationId);
    const loadOlder = vi.fn().mockRejectedValue(new Error("disconnected"));
    Object.assign(session, { loadOlder, hasOlder: true, historyStart: 50, appliedSeq: 100 });
    const warn = vi.spyOn(console, "warn").mockImplementation(() => {});
    try {
      const { container } = render(Harness, {
        props: { sessionRepo: repo, conversationRepo: makeConversationRepo() },
      });
      const host = container.querySelector("[data-chat-transcript-scroller]")!;
      await fireEvent.wheel(host, { deltaY: -20 });
      await tick();
      await fireEvent.wheel(host, { deltaY: -20 });
      expect(loadOlder).toHaveBeenCalledTimes(1);
    } finally {
      warn.mockRestore();
    }
  });
  it("windows around a bare scroll after the initial pinned reveal", async () => {
    appState.update((s) => ({ ...s, environment: { ...s.environment, assistantHost: "desktop" } }));
    const events = Array.from({ length: 160 }, (_, i) => ({
      eventKind: "user_message",
      messageId: "m" + i,
      content: [{ type: "text", text: "Row " + i }],
    }));
    const repo = makeSessionRepo({
      events,
      isPrompting: false,
      sessionLoadState: { status: "success" },
    });
    Object.assign(repo.getSessionByConversationId(repo.conversationId), { appliedSeq: 10 });
    const { container } = render(Harness, {
      props: { sessionRepo: repo, conversationRepo: makeConversationRepo() },
    });
    const host = container.querySelector<HTMLElement>("[data-chat-transcript-scroller]")!;
    Object.defineProperties(host, {
      scrollHeight: { value: 32000, configurable: true },
      clientHeight: { value: 500, configurable: true },
    });
    await waitFor(() => expect(host.querySelector('[data-vkey="event-159"]')).toBeVisible());
    // Let the initial scroll-to-bottom and ResizeObserver delivery complete
    // before moving the reader away from that pinned position.
    await new Promise(requestAnimationFrame);
    await new Promise(requestAnimationFrame);
    // jsdom's scrollTo does not move scrollTop; land the pin as a browser would.
    host.scrollTop = 31500;
    await fireEvent.scroll(host);
    host.scrollTop = 16000;
    await fireEvent.scroll(host);
    await waitFor(() => expect(host.querySelector('[data-vkey="event-80"]')).not.toBeNull());
  });
  it("keeps following the tail when a pin's scroll event lands after more growth", async () => {
    // Pinned at the bottom, the tail-anchored window reaches one row (event-145)
    // further up than a window computed from scrollTop would.
    const { host, setScrollHeight } = await renderPinnedLongTranscript();

    // A pin moved scrollTop down, but more rows grew the tail before its
    // scroll event arrived, so the event lands short of the new bottom.
    setScrollHeight(32300);
    host.scrollTop = 31600;
    await fireEvent.scroll(host);
    await new Promise(requestAnimationFrame);
    await new Promise(requestAnimationFrame);
    await tick();
    expect(host.querySelector('[data-vkey="event-145"]')).not.toBeNull();
  });
  it("returns to the tail window when a resize reaches the bottom without a scroll event", async () => {
    const { host, setScrollHeight } = await renderPinnedLongTranscript();
    host.scrollTop = 16000;
    await fireEvent.scroll(host);
    await waitFor(() => expect(host.querySelector('[data-vkey="event-145"]')).toBeNull());

    // A pin puts the reader back at the (grown) bottom; no scroll event lands
    // there, only the resize. A window computed from this scrollTop would
    // start one row below the tail window, so event-145 tells them apart.
    setScrollHeight(32100);
    host.scrollTop = 31600;
    for (const callback of resizeObserverCallbacks) callback([], {} as ResizeObserver);
    await waitFor(() => expect(host.querySelector('[data-vkey="event-145"]')).not.toBeNull());
  });
  it("windows around the reader when a resize finds them past the overscan", async () => {
    const { host } = await renderPinnedLongTranscript();
    expect(host.querySelector('[data-vkey="event-130"]')).toBeNull();

    // A pin paused by wheel intent over a nested scroller: the gap grows past
    // the overscan, and no scroll event reports it.
    host.scrollTop = 28000;
    for (const callback of resizeObserverCallbacks) callback([], {} as ResizeObserver);
    await waitFor(() => expect(host.querySelector('[data-vkey="event-130"]')).not.toBeNull());
  });
  it("captures the departure scroll when the destination already has a preview", async () => {
    appState.update((s) => ({ ...s, environment: { ...s.environment, assistantHost: "desktop" } }));
    const repo = makeSessionRepo({ isPrompting: false, sessionLoadState: { status: "success" } });
    const next = makeSessionRepo({
      conversationId: "next",
      events: [],
      sessionLoadState: { status: "loading" },
    });
    const nextView = retainPreview(next);
    const current = repo.getSessionByConversationId(repo.conversationId);
    const identity = {
      ...nextView,
      conversation: repo.conversationId,
      binding: JSON.stringify([current.agentServer, current.sessionId, "leg"]),
    };
    Object.assign(current, { appliedSeq: identity.seq, appliedAt: identity.at, appliedLeg: "leg" });
    const revision = writable(1);
    const overview = fromStore(revision);
    repo.previewIdentity = (id: string) => {
      void overview.current;
      return { ...(id === identity.conversation ? identity : nextView) };
    };
    repo.getSessionByConversationId = (id: string) =>
      id === identity.conversation ? current : next.getSessionByConversationId(id);
    const { container, component } = render(Harness, {
      props: { sessionRepo: repo, conversationRepo: makeConversationRepo() },
    });
    const host = container.querySelector<HTMLElement>("[data-chat-transcript-scroller]")!;
    const row = await waitFor(() => {
      const row = host.querySelector<HTMLElement>(".virtual-list__row");
      expect(row).toBeVisible();
      return row!;
    });
    host.getBoundingClientRect = () => new DOMRect(0, 0, 800, 500);
    const measure = vi
      .spyOn(row, "getBoundingClientRect")
      .mockReturnValue(new DOMRect(0, 0, 800, 200));
    await fireEvent.scroll(host);
    await waitFor(() => expect(measure).toHaveBeenCalled());
    measure.mockClear();
    revision.set(2);
    await new Promise((resolve) => setTimeout(resolve, 300));
    expect(measure).not.toHaveBeenCalled();
    Object.defineProperty(host, "scrollTop", { configurable: true, writable: true, value: 123 });
    await fireEvent.scroll(host);
    component.selectConversation(next.conversationId);
    await tick();
    expect(container.querySelector("[data-viewport-preview]")).toHaveTextContent("Retained");
    expect((await readViewport(identity))?.scrollTop).toBe(123);
    forgetViewport(identity.store, identity.conversation);
    forgetViewport(nextView.store, nextView.conversation);
  });
  it("replaces an inert transcript with live rows even when WebKit suspends frames", async () => {
    appState.update((s) => ({ ...s, environment: { ...s.environment, assistantHost: "desktop" } }));
    const repo = makeSessionRepo({ isPrompting: false, sessionLoadState: { status: "success" } });
    const view = retainPreview(repo);
    Object.assign(repo.getSessionByConversationId(view.conversation), { appliedSeq: view.seq });
    const frames = vi.spyOn(window, "requestAnimationFrame").mockReturnValue(0);
    try {
      const { container } = render(Harness, {
        props: { sessionRepo: repo, conversationRepo: makeConversationRepo() },
      });
      expect(container.querySelector("[data-viewport-preview]")).toBeTruthy();
      await waitFor(
        () => {
          expect(container.querySelector("[data-viewport-preview]")).toBeNull();
          expect(
            container.querySelector("[data-chat-transcript-scroller] .virtual-list__row"),
          ).toBeTruthy();
        },
        { timeout: 3500 },
      );
    } finally {
      frames.mockRestore();
      forgetViewport(view.store, view.conversation);
    }
  });

  it("restores Jump to bottom when switching between detached conversations", async () => {
    appState.update((s) => ({ ...s, environment: { ...s.environment, assistantHost: "desktop" } }));
    const repo = makeSessionRepo({ sessionLoadState: { status: "success" }, isPrompting: false });
    const next = makeSessionRepo({
      conversationId: "detached-next",
      sessionLoadState: { status: "success" },
      isPrompting: false,
    });
    const view = retainPreview(next, false);
    const first = repo.getSessionByConversationId(repo.conversationId);
    const second = next.getSessionByConversationId(next.conversationId);
    Object.assign(second, { appliedSeq: view.seq });
    repo.getSessionByConversationId = (id: string) => (id === view.conversation ? second : first);
    repo.previewIdentity = (id: string) => (id === view.conversation ? view : undefined);
    try {
      const { container, component } = render(Harness, {
        props: { sessionRepo: repo, conversationRepo: makeConversationRepo() },
      });
      const host = container.querySelector<HTMLElement>("[data-chat-transcript-scroller]")!;
      Object.defineProperties(host, {
        scrollHeight: { value: 1200, configurable: true },
        clientHeight: { value: 500, configurable: true },
      });
      host.scrollTo = (options?: ScrollToOptions | number) => {
        if (typeof options === "object") host.scrollTop = Math.min(700, options.top ?? 0);
      };
      await waitFor(() => expect(host.querySelector(".virtual-list__row")).toBeTruthy());
      host.scrollTop = 700;
      await fireEvent.scroll(host);
      await fireEvent.wheel(host, { deltaY: -100 });
      host.scrollTop = 600;
      await fireEvent.scroll(host);
      expect(screen.getByLabelText("Jump to bottom")).toBeVisible();
      component.selectConversation(view.conversation);
      await tick();
      expect(container.querySelector("[data-viewport-preview]")).toBeTruthy();
      await waitFor(() => expect(container.querySelector("[data-viewport-preview]")).toBeNull(), {
        timeout: 2500,
      });
      expect(screen.getByLabelText("Jump to bottom")).toBeVisible();
    } finally {
      forgetViewport(view.store, view.conversation);
    }
  });
  it("restores an initially unmounted row in a windowed transcript", async () => {
    appState.update((s) => ({ ...s, environment: { ...s.environment, assistantHost: "desktop" } }));
    const events = Array.from({ length: 160 }, (_, i) => ({
      eventKind: "user_message",
      messageId: "m" + i,
      content: [{ type: "text", text: "Row " + i }],
    }));
    const repo = makeSessionRepo({
      events,
      isPrompting: false,
      sessionLoadState: { status: "success" },
    });
    const view = retainPreview(repo, false, false, "event-80");
    const seq = writable(0);
    const cursor = fromStore(seq);
    Object.defineProperty(repo.getSessionByConversationId(view.conversation), "appliedSeq", {
      get: () => cursor.current,
    });
    try {
      const { container } = render(Harness, {
        props: { sessionRepo: repo, conversationRepo: makeConversationRepo() },
      });
      const host = container.querySelector<HTMLElement>("[data-chat-transcript-scroller]")!;
      Object.defineProperties(host, {
        scrollHeight: { value: 32000, configurable: true },
        clientHeight: { value: 500, configurable: true },
      });
      await waitFor(() => expect(host.querySelector(".virtual-list--windowed")).not.toBeNull());
      expect(host.querySelector('[data-vkey="event-80"]')).toBeNull();
      seq.set(view.seq);
      await waitFor(() => expect(host).toHaveProperty("inert", false), { timeout: 2500 });
      expect(host.querySelector('[data-vkey="event-80"]')).toHaveTextContent("Row 80");
    } finally {
      forgetViewport(view.store, view.conversation);
    }
  });
  it("keeps the loading indicator visible for an anchor-only revisit", async () => {
    appState.update((s) => ({ ...s, environment: { ...s.environment, assistantHost: "desktop" } }));
    const repo = makeSessionRepo({ events: [], sessionLoadState: { status: "loading" } });
    const view = retainPreview(repo, false, true);
    try {
      const { container } = render(Harness, {
        props: { sessionRepo: repo, conversationRepo: makeConversationRepo() },
      });
      expect(container.querySelector("[data-viewport-preview]")).toBeNull();
      expect(screen.getByRole("status", { name: "Loading conversation" })).toBeVisible();
    } finally {
      forgetViewport(view.store, view.conversation);
    }
  });

  it.each(["ahead", "failure"])(
    "retires the retained preview when the session is %s",
    async (transition) => {
      appState.update((s) => ({
        ...s,
        environment: { ...s.environment, assistantHost: "desktop" },
      }));
      const repo = makeSessionRepo({
        isPrompting: false,
        ...(transition === "failure" && { events: [] }),
      });
      const view = retainPreview(repo, false);
      const bottom = vi.spyOn(ScrollManager.prototype, "scrollToBottom");
      const changed = writable(false);
      const state = fromStore(changed);
      Object.defineProperty(repo.getSessionByConversationId(view.conversation), "appliedSeq", {
        get: () => (state.current && transition === "ahead" ? view.seq + 1 : 0),
      });
      Object.defineProperty(repo, "sessionLoadState", {
        get: () =>
          state.current
            ? transition === "ahead"
              ? { status: "success" }
              : { status: "failure", error: new Error("Activation failed") }
            : { status: "loading" },
      });
      try {
        const { container } = render(Harness, {
          props: { sessionRepo: repo, conversationRepo: makeConversationRepo() },
        });
        const host = container.querySelector<HTMLElement>("[data-chat-transcript-scroller]")!;
        expect(host.previousElementSibling).toHaveTextContent("Retained");
        expect(host).toHaveProperty("inert", true);
        Object.defineProperties(host, {
          scrollHeight: { value: 900, configurable: true },
          clientHeight: { value: 400, configurable: true },
        });
        Object.defineProperty(host, "scrollTop", {
          configurable: true,
          writable: true,
          value: 250,
        });
        await fireEvent.scroll(host);
        await fireEvent.wheel(host, { deltaY: -120 });
        host.scrollTop = 130;
        await fireEvent.scroll(host);
        bottom.mockClear();
        changed.set(true);
        await waitFor(() => expect(host).toHaveProperty("inert", false));
        expect(container.querySelector("[data-viewport-preview]")).toBeNull();
        if (transition === "failure") {
          const reconnect = screen.getByRole("button", { name: "Reconnect" });
          expect(host.querySelector("[data-chat-transcript-content]")).toContainElement(reconnect);
          await fireEvent.click(reconnect);
          expect(repo.retryAfterError).toHaveBeenCalledOnce();
        } else {
          await waitFor(() => expect(screen.getByText("hello")).toBeVisible());
          expect(bottom).not.toHaveBeenCalled();
        }
      } finally {
        bottom.mockRestore();
        forgetViewport(view.store, view.conversation);
      }
    },
  );

  it("shows the oversized-turn excerpt while the initial replay is still loading", async () => {
    appState.update((s) => ({ ...s, environment: { ...s.environment, assistantHost: "desktop" } }));
    const f = ownedSessionFixture();
    f.port.turnPaging = f.port.boundedTail = true;
    f.append("sessionBound", f.binding);
    const check = stallFileCheck();
    f.message("first", "Full transcript row `src/main.ts`");
    f.message("last", "Tail excerpt");
    const subscribe = f.methods.subscribeV2.getMockImplementation()!;
    let deliverTail!: () => Promise<void>;
    f.methods.subscribeV2.mockImplementationOnce(async (params) => {
      const page = await subscribe(params);
      const [binding, first, last] = page.events;
      f.methods.readTurns = vi.fn(async () => ({ firstSeq: 1, throughSeq: 1, events: [binding!] }));
      deliverTail = async () => {
        for (const listener of f.listeners)
          await listener({ subscriptionId: page.subscriptionId, events: [last!] });
      };
      return {
        ...page,
        firstSeq: 2,
        previousCursor: "older",
        boundary: [binding!],
        events: [first!],
        tailPreview: [last!],
      };
    });
    try {
      const opening = f.open();
      render(Harness, {
        props: {
          sessionRepo: f.repo,
          activeConversationId: "a",
          conversationRepo: makeConversationRepo(),
        },
      });
      expect(await screen.findByText("Tail excerpt")).toBeVisible();
      expect(screen.queryByText("Full transcript row")).toBeNull();
      const host = screen.getByText("Tail excerpt").closest("[data-chat-transcript-scroller]")!;
      const loadOlder = vi.spyOn(f.repo.getSessionByConversationId("a")!, "loadOlder");
      await fireEvent.wheel(host, { deltaY: -50 });
      expect(loadOlder).not.toHaveBeenCalled();
      expect(f.methods.readTurns).not.toHaveBeenCalled();
      // Supply the visible excerpt geometry when the DOM runner has no layout.
      if (!host.getBoundingClientRect().width) {
        host.getBoundingClientRect = () => new DOMRect(0, 0, 800, 500);
        host.querySelector(".virtual-list__row")!.getBoundingClientRect = () =>
          new DOMRect(0, 300, 800, 200);
      }
      await deliverTail();
      await opening;
      await waitFor(() => expect(check).toHaveBeenCalled());
      expect(host.previousElementSibling).toHaveAttribute("data-viewport-preview");
      expect(host.previousElementSibling).toHaveTextContent("Tail excerpt");
      await waitFor(() => expect(screen.getByText("Full transcript row")).toBeVisible(), {
        timeout: 2000,
      });
    } finally {
      check.mockRestore();
      f.repo.dispose();
    }
  });

  it.each([true, false])(
    "reserves the review inset and completes the pinned handoff while git status is pending (repository %s)",
    async (isRepo) => {
      const state = get(appState);
      appState.set({ ...state, environment: { ...state.environment, assistantHost: "desktop" } });
      const repo = makeSessionRepo({ isPrompting: false });
      const id = repo.conversationId;
      const identity = retainPreview(repo);
      const cursor = writable(0);
      const applied = fromStore(cursor);
      Object.defineProperty(repo.getSessionByConversationId(id), "appliedSeq", {
        get: () => applied.current,
      });
      let resolveStatus!: (status: GitStatusOutput) => void;
      gitStatusMock.mockReturnValue(
        new Promise((resolve) => {
          resolveStatus = resolve;
        }),
      );
      try {
        const { container } = render(Harness, {
          props: { sessionRepo: repo, conversationRepo: makeConversationRepo() },
        });
        const host = container.querySelector<HTMLElement>("[data-chat-transcript-scroller]")!;
        Object.defineProperties(host, {
          scrollHeight: { configurable: true, value: 800 },
          clientHeight: { configurable: true, value: 500 },
        });
        host.scrollTo = (options?: ScrollToOptions | number) => {
          if (typeof options === "object")
            host.scrollTop = Math.min(options.top ?? 0, host.scrollHeight - host.clientHeight);
        };
        await waitFor(() => expect(host.querySelector(".virtual-list__row")).not.toBeNull());
        const slot = container.querySelector("[data-review-slot]");
        expect(slot).toBeInTheDocument();
        expect(container.querySelector("[data-viewport-preview]")).toHaveTextContent("Retained");
        expect(host.previousElementSibling).toBe(
          container.querySelector("[data-viewport-preview]"),
        );
        cursor.set(identity.seq);
        expect(repo.previewIdentity).toHaveBeenCalledWith(id);
        expect(gitStatusMock).toHaveBeenCalled();
        await waitFor(() => expect(container.querySelector("[data-viewport-preview]")).toBeNull());
        expect(host.scrollHeight - host.scrollTop).toBe(500);
        expect(host).toBeVisible();
        resolveStatus(gitStatus({ isRepo }));
        await tick();
        if (isRepo) {
          const bar = await screen.findByTestId("desktop-git-changes-summary");
          expect(vi.mocked(Element.prototype.animate).mock.contexts).not.toContain(bar);
          expect(vi.mocked(Element.prototype.animate).mock.contexts).not.toContain(
            bar.parentElement,
          );
        } else expect(screen.queryByTestId("desktop-git-changes-summary")).toBeNull();
        expect(container.querySelector("[data-review-slot]")).toBe(slot);
        expect(host.scrollHeight - host.scrollTop).toBe(500);
      } finally {
        forgetViewport(identity.store, id);
        appState.set(state);
      }
    },
  );

  it("tracks transcript overflow for top and bottom edge fades", async () => {
    const rendered = render(Harness, {
      props: {
        sessionRepo: makeSessionRepo(),
        conversationRepo: makeConversationRepo(),
      },
    });
    const scroller = rendered.container.querySelector<HTMLElement>(
      "[data-chat-transcript-scroller]",
    );
    if (!scroller) throw new Error("Expected the transcript scroller to render");
    Object.defineProperties(scroller, {
      clientHeight: { configurable: true, value: 100 },
      scrollHeight: { configurable: true, value: 300 },
      scrollTop: { configurable: true, value: 0, writable: true },
    });

    await fireEvent.scroll(scroller);
    await waitFor(() => {
      expect(scroller).toHaveAttribute("data-overflow-top", "false");
      expect(scroller).toHaveAttribute("data-overflow-bottom", "true");
    });

    scroller.scrollTop = 50;
    await fireEvent.scroll(scroller);
    await waitFor(() => {
      expect(scroller).toHaveAttribute("data-overflow-top", "true");
      expect(scroller).toHaveAttribute("data-overflow-bottom", "true");
    });

    scroller.scrollTop = 200;
    await fireEvent.scroll(scroller);
    await waitFor(() => {
      expect(scroller).toHaveAttribute("data-overflow-top", "true");
      expect(scroller).toHaveAttribute("data-overflow-bottom", "false");
    });
  });

  it("keeps the bottom edge stationary in the resize delivery that precedes paint", () => {
    const rendered = render(Harness, {
      props: { sessionRepo: makeSessionRepo(), conversationRepo: makeConversationRepo() },
    });
    const host = rendered.container.querySelector<HTMLElement>("[data-chat-transcript-scroller]")!;
    let height = 800;
    Object.defineProperties(host, {
      scrollHeight: { configurable: true, get: () => height },
      clientHeight: { configurable: true, value: 500 },
    });
    host.scrollTo = (options: ScrollToOptions | number = {}, y: number = 0) => {
      host.scrollTop = Math.min(
        typeof options === "number" ? y : (options.top ?? 0),
        host.scrollHeight - host.clientHeight,
      );
    };
    // Initial publish, prepend, then a code block growing after its first layout.
    for (height of [800, 3400, 3660]) {
      for (const callback of resizeObserverCallbacks) callback([], {} as ResizeObserver);
      expect(height - host.scrollTop).toBe(500);
    }
  });

  it("polls terminal auth while keeping the normal action label", async () => {
    let authRequired = true;
    const hostMessageSender = vi.fn((method: string) => {
      if (method === "createAssistantTerminal") {
        return Promise.resolve({
          id: "terminal-1",
          worktreePath: "/workspace",
          createdAt: "2026-05-20T10:00:00Z",
        });
      }
      return Promise.resolve(undefined);
    });
    initializeStatefulModule(hostMessageSender);
    const sessionRepo = makeSessionRepo({
      agents: {
        probeAuthentication: vi.fn().mockImplementation(async () => {
          authRequired = false;
          return "authenticated";
        }),
        authRequiredForAgent: vi.fn(() => authRequired),
        authMethodsForAgent: vi.fn(() => [
          {
            type: "terminal",
            id: "login",
            name: "Login",
            command: "pool",
            args: ["login"],
          },
        ]),
      },
    });

    render(Harness, {
      props: {
        sessionRepo,
        conversationRepo: makeConversationRepo(),
      },
    });

    await fireEvent.click(screen.getByRole("button", { name: "Login" }));

    expect(sessionRepo.agents.authenticate).not.toHaveBeenCalled();
    // Launching the flow swaps the login buttons for the manual confirmation
    // pair: login completes outside the panel (terminal TUI / browser).
    const tryAgainButton = await screen.findByRole("button", { name: "Try again" });
    const confirmButton = screen.getByRole("button", { name: "I'm logged in" });
    expect(screen.queryByRole("button", { name: "Login" })).not.toBeInTheDocument();
    expect(tryAgainButton.nextElementSibling).toBe(confirmButton);
    expect(hostMessageSender).toHaveBeenCalledWith("createAssistantTerminal", [
      "/workspace",
      undefined,
      undefined,
      undefined,
      undefined,
      undefined,
      undefined,
    ]);
    // The confirmation pair appears as soon as the flow launches; the terminal
    // write lands shortly after the terminal is created.
    await waitFor(() => {
      expect(hostMessageSender).toHaveBeenCalledWith("writeAssistantTerminal", [
        "terminal-1",
        "pool login\n",
      ]);
    });

    // "Try again" restores the login buttons; relaunching writes to a fresh
    // terminal and restarts the background poll.
    await fireEvent.click(tryAgainButton);
    await fireEvent.click(await screen.findByRole("button", { name: "Login" }));
    await waitFor(() => {
      expect(
        hostMessageSender.mock.calls.filter(([method]) => method === "writeAssistantTerminal"),
      ).toHaveLength(2);
    });

    await waitFor(
      () =>
        expect(sessionRepo.agents.probeAuthentication).toHaveBeenCalledWith("login", "poolside"),
      { timeout: 2_500 },
    );
    expect(sessionRepo.agents.refreshCachedConfig).toHaveBeenCalledWith(
      "poolside",
      expect.any(String),
    );
  });

  it("re-verifies with a fresh probe when the user confirms an external login", async () => {
    let authRequired = true;
    const hostMessageSender = vi.fn((method: string) => {
      if (method === "createAssistantTerminal") {
        return Promise.resolve({
          id: "terminal-1",
          worktreePath: "/workspace",
          createdAt: "2026-05-20T10:00:00Z",
        });
      }
      return Promise.resolve(undefined);
    });
    initializeStatefulModule(hostMessageSender);
    const sessionRepo = makeSessionRepo({
      agents: {
        // The adapter rejects programmatic authentication (e.g. Claude), so
        // polling never resolves; only the manual confirmation can.
        probeAuthentication: vi.fn().mockResolvedValue("failed"),
        refreshCachedConfig: vi.fn().mockImplementation(async () => {
          authRequired = false;
        }),
        authRequiredForAgent: vi.fn(() => authRequired),
        authMethodsForAgent: vi.fn(() => [
          {
            type: "terminal",
            id: "login",
            name: "Login",
            command: "claude",
            args: ["/login"],
          },
        ]),
      },
    });

    render(Harness, {
      props: {
        sessionRepo,
        conversationRepo: makeConversationRepo(),
      },
    });

    await fireEvent.click(screen.getByRole("button", { name: "Login" }));
    await fireEvent.click(await screen.findByRole("button", { name: "I'm logged in" }));

    await waitFor(() => {
      expect(sessionRepo.agents.refreshCachedConfig).toHaveBeenCalledWith(
        "poolside",
        expect.any(String),
        { fresh: true },
      );
    });
    // The probe cleared auth-required, so the confirmation state resolves.
    // (The mocked authRequiredForAgent is not reactive, so the panel itself
    // stays mounted in this harness; the attempted state clearing — login
    // buttons returning — is the observable part of the dismissal.)
    await waitFor(() => {
      expect(screen.queryByRole("button", { name: "I'm logged in" })).not.toBeInTheDocument();
    });
    expect(screen.getByRole("button", { name: "Login" })).toBeInTheDocument();
  });

  it("reopens the browser auth URL when retrying authentication", async () => {
    const authUri = "https://auth.poolside.ai/device?code=example";
    const sessionRepo = makeSessionRepo({
      agents: {
        authRequiredForAgent: vi.fn(() => true),
        authInProgressForAgent: vi.fn(() => true),
        authMethodsForAgent: vi.fn(() => [
          {
            type: "agent",
            id: "browser-login",
            name: "Continue in browser",
          },
        ]),
        authUriForAgent: vi.fn(() => authUri),
      },
    });

    render(Harness, {
      props: {
        sessionRepo,
        conversationRepo: makeConversationRepo(),
      },
    });

    const action = screen.getByRole("button", { name: "Continue in browser" });
    expect(action).toBeDisabled();
    await fireEvent.click(screen.getByRole("button", { name: "Retry" }));

    expect(hostMessageSender).toHaveBeenCalledWith("openExternalURL", [authUri]);
    expect(sessionRepo.agents.authenticate).not.toHaveBeenCalled();
  });

  it.each(["camber-claude-account", "camber-codex-device"])(
    "opens %s in an initiating-window login PTY and verifies completion",
    async (id) => {
      appState.update((s) => ({ ...s, environment: { ...s.environment, isRemote: true } }));
      hostMessageSender.mockImplementation(async (method: string) =>
        method === "createAssistantTerminal"
          ? { id: "login-tab", worktreePath: "/workspace", createdAt: "now" }
          : undefined,
      );
      const sessionRepo = makeSessionRepo({
        agents: {
          authRequiredForAgent: vi.fn(() => true),
          authMethodsForAgent: vi.fn(() => [{ type: "terminal", id, name: "Provider sign-in" }]),
        },
      });
      render(Harness, { props: { sessionRepo, conversationRepo: makeConversationRepo() } });
      await fireEvent.click(screen.getByRole("button", { name: "Provider sign-in" }));
      await waitFor(() =>
        expect(hostMessageSender).toHaveBeenCalledWith("createAssistantTerminal", [
          "/workspace",
          "poolside",
          undefined,
          "agentLogin",
          undefined,
          undefined,
          undefined,
        ]),
      );
      await fireEvent.click(await screen.findByRole("button", { name: "I'm logged in" }));
      expect(sessionRepo.agents.refreshCachedConfig).toHaveBeenCalledWith(
        "poolside",
        expect.any(String),
        { fresh: true },
      );
      expect(screen.getByRole("button", { name: "I'm logged in" })).toBeVisible();
      expect(screen.queryByRole("button", { name: "Check login" })).toBeNull();
      expect(sessionRepo.agents.authenticate).not.toHaveBeenCalled();
    },
  );
  it("routes the raw ChatGPT method into device login and keeps the sign-in button on launch failure", async () => {
    appState.update((s) => ({ ...s, environment: { ...s.environment, isRemote: true } }));
    hostMessageSender.mockImplementation(async (method: string) => {
      if (method === "createAssistantTerminal") throw new Error("login executable unavailable");
    });
    const sessionRepo = makeSessionRepo({
      sessionAgentServer: "codex-acp",
      agents: {
        defaultAgentServer: "codex-acp",
        authRequiredForAgent: vi.fn(() => true),
        authMethodsForAgent: vi.fn(() => [{ type: "agent", id: "chat-gpt", name: "ChatGPT" }]),
      },
    });
    render(Harness, { props: { sessionRepo, conversationRepo: makeConversationRepo() } });
    await fireEvent.click(screen.getByRole("button", { name: "ChatGPT" }));
    await waitFor(() =>
      expect(hostMessageSender).toHaveBeenCalledWith("showInfoMessage", [
        "login executable unavailable",
        expect.anything(),
      ]),
    );
    expect(screen.getByRole("button", { name: "ChatGPT" })).toBeVisible();
    expect(screen.queryByRole("button", { name: "I'm logged in" })).toBeNull();
    expect(sessionRepo.agents.authenticate).not.toHaveBeenCalled();
  });

  it("keeps the editor usable and disables remote submission while disconnected", async () => {
    appState.update((s) => ({ ...s, environment: { ...s.environment, isRemote: true } }));
    render(Harness, {
      props: {
        sessionRepo: makeSessionRepo({ disconnected: true }),
        conversationRepo: makeConversationRepo(),
      },
    });
    expect(screen.getByRole("textbox", { name: "Prompt" })).toHaveAttribute(
      "contenteditable",
      "true",
    );
    expect(screen.getByRole("button", { name: "Submit" })).toBeDisabled();
    expect(screen.getByTestId("prompt-interaction-container")).toHaveAttribute(
      "title",
      expect.stringMatching(/disconnected/i),
    );
  });

  it.each(
    [
      {
        provider: "codex",
        id: "camber-codex-device",
        args: ["login", "--device-auth"],
        profileVariable: "CODEX_HOME",
      },
      {
        provider: "claude",
        id: "camber-claude-account",
        args: ["auth", "login"],
        profileVariable: "CLAUDE_CONFIG_DIR",
      },
    ].flatMap((entry) => [false, true].map((merged) => ({ ...entry, merged }))),
  )(
    "logs in through the resolved native $provider CLI with the configured profile (merged=$merged)",
    async ({ provider, id, args, profileVariable, merged }) => {
      const env = { [profileVariable]: "/custom/profile" };
      const agent = provider + "-native";
      appState.update((s) => ({
        ...s,
        userSettings: {
          ...s.userSettings,
          acpAgentServers: {
            [merged ? provider + "-acp" : agent]: {
              type: "native",
              command: provider,
              env,
              native_preview_alias: merged,
            },
          },
        },
      }));
      hostMessageSender.mockImplementation(async (method: string) =>
        method === "createAssistantTerminal"
          ? { id: "login-tab", worktreePath: "/workspace", createdAt: "now" }
          : undefined,
      );
      const sessionRepo = makeSessionRepo({
        sessionAgentServer: agent,
        agents: {
          defaultAgentServer: agent,
          authRequiredForAgent: vi.fn(() => true),
          authMethodsForAgent: vi.fn(() => [
            {
              type: "terminal",
              id,
              name: "Provider sign-in",
              command: "/custom path/" + provider,
              args,
            },
          ]),
        },
      });
      render(Harness, { props: { sessionRepo, conversationRepo: makeConversationRepo() } });
      expect(screen.getByRole("heading", { name: /requires authentication/ })).toHaveTextContent(
        provider === "claude" ? "Claude Code requires" : "Codex requires",
      );
      await fireEvent.click(screen.getByRole("button", { name: "Provider sign-in" }));
      await waitFor(() =>
        expect(hostMessageSender).toHaveBeenCalledWith("writeAssistantTerminal", [
          "login-tab",
          "'/custom path/" + provider + "' " + args.join(" ") + "\n",
        ]),
      );
      expect(hostMessageSender).toHaveBeenCalledWith("createAssistantTerminal", [
        "/workspace",
        undefined,
        env,
        undefined,
        undefined,
        undefined,
        undefined,
      ]);
    },
  );

  it("runs terminal auth through the configured agent command when available", async () => {
    const previousAppState = get(appState);
    appState.set({
      ...previousAppState,
      userSettings: {
        ...previousAppState.userSettings,
        acpAgentServers: {
          "claude-acp": {
            command: "npx",
            args: ["-y", "@agentclientprotocol/claude-agent-acp@0.49.0"],
          },
        },
      },
    });
    const hostMessageSender = vi.fn((method: string) => {
      if (method === "createAssistantTerminal") {
        return Promise.resolve({
          id: "terminal-1",
          worktreePath: "/workspace",
          createdAt: "2026-05-20T10:00:00Z",
        });
      }
      return Promise.resolve(undefined);
    });
    initializeStatefulModule(hostMessageSender);
    const sessionRepo = makeSessionRepo({
      sessionAgentServer: "claude-acp",
      agents: {
        defaultAgentServer: "claude-acp",
        authRequiredForAgent: vi.fn(() => true),
        authMethodsForAgent: vi.fn(() => [
          {
            type: "terminal",
            id: "claude-subscription",
            name: "Claude Subscription",
            command: "/Users/poolie/.asdf/installs/nodejs/24.7.0/bin/node",
            args: ["--cli", "auth", "login", "--claudeai"],
          },
        ]),
      },
    });

    render(Harness, {
      props: {
        sessionRepo,
        conversationRepo: makeConversationRepo(),
      },
    });

    await fireEvent.click(screen.getByRole("button", { name: "Claude Subscription" }));

    await waitFor(() =>
      expect(hostMessageSender).toHaveBeenCalledWith("writeAssistantTerminal", [
        "terminal-1",
        "npx -y '@agentclientprotocol/claude-agent-acp@0.49.0' --cli auth login --claudeai\n",
      ]),
    );
  });

  it("switches a pending draft's project/worktree from the empty state on desktop", async () => {
    const previous = get(appState);
    appState.set({
      ...previous,
      environment: { ...previous.environment, assistantHost: "desktop" },
    });

    const sessionRepo = makeSessionRepo({
      sessionId: null,
      sessionAgentServer: null,
      conversationId: "pending-conversation",
      hasSession: false,
      isPrompting: false,
      events: [],
      pendingSessionCwd: "/tmp/project-a",
      pendingConversationId: "pending-conversation",
      configOptions: [
        {
          type: "select",
          id: "model",
          name: "Model",
          category: "model",
          currentValue: "sonnet",
          options: [{ value: "sonnet", name: "Sonnet" }],
        },
      ],
    });

    const navProject = (path: string, name: string, extra: Record<string, unknown> = {}) => ({
      path,
      name,
      isWorktree: false,
      collapsed: false,
      displayOrder: 0,
      createdAt: "2026-06-01T00:00:00Z",
      updatedAt: "2026-06-01T00:00:00Z",
      ...extra,
    });

    render(Harness, {
      props: {
        sessionRepo,
        conversationRepo: makeConversationRepo({
          projects: [
            navProject("/tmp/project-a", "project-a"),
            navProject("/tmp/project-a/worktree", "worktree", {
              isWorktree: true,
              parentPath: "/tmp/project-a",
            }),
          ],
        }),
        activeConversationId: "pending-conversation",
      },
    });

    const emptyStateHeader = screen.getByTestId("empty-state-container");
    expect(emptyStateHeader).toHaveClass(
      "items-baseline",
      "justify-center",
      "gap-[3px]",
      "flex-wrap",
    );
    const composer = screen.getByTestId("empty-state-container").parentElement;
    expect(composer).toHaveAttribute("data-acp-composer");
    expect(composer).toHaveClass("gap-5");
    expect(within(emptyStateHeader).getByText("Start a new conversation in")).toBeInTheDocument();

    const projectPicker = screen.getByRole("button", { name: /Change chat, project/ });
    const usingLabel = within(emptyStateHeader).getByText("using");
    const compositePicker = within(emptyStateHeader).getByRole("button", {
      name: "Agent, model and options",
    });
    const projectPickerOffset = projectPicker.parentElement?.parentElement;
    const compositePickerOffset = compositePicker.parentElement?.parentElement;
    expect(projectPicker.parentElement).toHaveClass("desktop-empty-state-control-wrap");
    expect(compositePicker.parentElement).toHaveClass("desktop-empty-state-control-wrap");
    expect(projectPickerOffset?.nextElementSibling).toBe(usingLabel);
    expect(usingLabel.nextElementSibling).toBe(compositePickerOffset);
    // The desktop empty state renders pill triggers without the dotted
    // underline used by other hosts.
    expect(projectPicker).toHaveClass("desktop-empty-state-control");
    expect(compositePicker).toHaveClass("desktop-empty-state-control");
    expect(projectPicker).not.toHaveClass("bg-psx-chrome", "rounded-xl", "shadow-low");
    expect(within(projectPicker).getByText("project-a")).not.toHaveClass("underline");
    expect(within(compositePicker).getByText("Sonnet")).not.toHaveClass("underline");
    const projectIcon = projectPicker.querySelector('[data-type="product"]');
    expect(projectIcon).toHaveClass("translate-y-px");

    await fireEvent.click(compositePicker);
    const compositeMenu = screen.getByRole("menu", { name: "Agent, model and options" });
    expect(compositeMenu).toHaveAttribute("data-placement", "bottom");
    await fireEvent.click(compositePicker);

    await fireEvent.click(projectPicker);
    await fireEvent.click(screen.getByRole("menuitem", { name: /worktree/ }));

    expect(sessionRepo.createSession).toHaveBeenCalledWith(
      "/tmp/project-a/worktree",
      "poolside",
      "pending-conversation",
      { isChat: false, moveDraft: true },
    );
  });

  it("clears chat scope when a pending chat moves to a project", async () => {
    const previous = get(appState);
    appState.set({
      ...previous,
      environment: { ...previous.environment, assistantHost: "desktop" },
    });

    const sessionRepo = makeSessionRepo({
      sessionId: null,
      sessionAgentServer: null,
      conversationId: "pending-chat",
      hasSession: false,
      isChat: true,
      isPrompting: false,
      events: [],
      pendingSessionCwd: "/state/camber/chats/pending-chat",
      pendingConversationId: "pending-chat",
    });

    render(Harness, {
      props: {
        sessionRepo,
        conversationRepo: makeConversationRepo({
          projects: [
            {
              path: "/tmp/project-a",
              name: "project-a",
              isWorktree: false,
              collapsed: false,
              displayOrder: 0,
              createdAt: "2026-06-01T00:00:00Z",
              updatedAt: "2026-06-01T00:00:00Z",
            },
          ],
        }),
        activeConversationId: "pending-chat",
      },
    });

    const projectPicker = screen.getByRole("button", {
      name: /Change chat, project, or workspace — current: Chat/,
    });
    await fireEvent.click(projectPicker);
    await fireEvent.click(screen.getByRole("menuitem", { name: "Main checkout" }));

    expect(sessionRepo.createSession).toHaveBeenCalledWith(
      "/tmp/project-a",
      "poolside",
      "pending-chat",
      { isChat: false, moveDraft: true },
    );
    expect(sessionRepo.isChat).toBe(false);
  });

  it("keeps agent names unchanged before a draft has an active session", async () => {
    const sessionRepo = makeSessionRepo({
      sessionId: null,
      sessionAgentServer: null,
      sessionInfo: null,
      conversationId: "pending-conversation",
      hasSession: false,
      isPrompting: false,
      events: [],
      pendingSessionCwd: "/workspace",
      pendingConversationId: "pending-conversation",
      agents: {
        agentServerNames: ["poolside", "codex-acp"],
      },
    });

    render(Harness, {
      props: {
        sessionRepo,
        conversationRepo: makeConversationRepo(),
      },
    });

    await fireEvent.click(screen.getByRole("button", { name: "Agent, model and options" }));
    await fireEvent.click(
      within(screen.getByRole("menu", { name: "Agent, model and options" })).getByRole("menuitem", {
        name: /^Agent/,
      }),
    );

    const agentMenu = screen.getByRole("menu", { name: "agent options" });
    expect(agentMenu).not.toHaveTextContent("(handoff)");
    expect(within(agentMenu).getByText("Codex")).toBeInTheDocument();
  });

  it("confirms an active-session handoff selected from the prompt config picker", async () => {
    let rejectHandoff: (error: unknown) => void = () => {};
    const handoffSession = vi.fn(
      () =>
        new Promise<void>((_resolve, reject) => {
          rejectHandoff = reject;
        }),
    );
    const sessionRepo = makeSessionRepo({
      isPrompting: false,
      handoffSession,
      agents: {
        agentServerNames: ["poolside", "codex-acp"],
      },
    });

    render(Harness, {
      props: {
        sessionRepo,
        conversationRepo: makeConversationRepo(),
      },
    });

    const picker = screen.getByRole("button", { name: "Agent, model and options" });
    await fireEvent.click(picker);
    await fireEvent.click(
      within(screen.getByRole("menu", { name: "Agent, model and options" })).getByRole("menuitem", {
        name: /^Agent/,
      }),
    );
    const agentMenu = screen.getByRole("menu", { name: "agent options" });
    expect(within(agentMenu).getByText("poolside")).toBeInTheDocument();
    expect(within(agentMenu).queryByText("poolside (handoff)")).toBeNull();
    expect(within(agentMenu).getByText("Codex (handoff)")).toBeInTheDocument();
    await fireEvent.click(
      within(agentMenu).getByRole("menuitem", {
        name: /Codex/,
      }),
    );

    let dialog = screen.getByRole("dialog", { name: "Hand off to Codex?" });
    expect(dialog).toHaveTextContent("Codex will take over when you send your next message.");
    expect(handoffSession).not.toHaveBeenCalled();

    await fireEvent.click(within(dialog).getByRole("button", { name: "Cancel" }));
    await waitFor(() =>
      expect(screen.queryByRole("dialog", { name: "Hand off to Codex?" })).toBeNull(),
    );

    await fireEvent.click(picker);
    await fireEvent.click(
      within(screen.getByRole("menu", { name: "Agent, model and options" })).getByRole("menuitem", {
        name: /^Agent/,
      }),
    );
    await fireEvent.click(
      within(screen.getByRole("menu", { name: "agent options" })).getByRole("menuitem", {
        name: /Codex/,
      }),
    );
    dialog = screen.getByRole("dialog", { name: "Hand off to Codex?" });
    await fireEvent.click(within(dialog).getByRole("button", { name: "Hand Off" }));

    await waitFor(() =>
      expect(screen.queryByRole("dialog", { name: "Hand off to Codex?" })).toBeNull(),
    );
    expect(handoffSession).toHaveBeenCalledWith("conversation-current", "codex-acp");

    rejectHandoff({ message: "target agent unavailable" });
    await waitFor(() =>
      expect(hostMessageSender).toHaveBeenCalledWith("showInfoMessage", [
        "target agent unavailable",
        InfoMessageType.error,
      ]),
    );
  });

  it("routes a staged handoff agent change through handoff replacement", async () => {
    const handoffSession = vi.fn().mockResolvedValue(undefined);
    const sessionRepo = makeSessionRepo({
      conversationId: "conversation-staged",
      sessionId: null,
      sessionAgentServer: "codex-acp",
      sessionInfo: null,
      pendingSessionCwd: "/workspace",
      pendingConversationId: "conversation-staged",
      pendingHandoff: { handoffId: "handoff-staged" },
      isPrompting: false,
      handoffSession,
      agents: {
        agentServerNames: ["poolside", "codex-acp"],
      },
    });

    render(Harness, {
      props: {
        sessionRepo,
        conversationRepo: makeConversationRepo(),
      },
    });

    const picker = screen.getByRole("button", { name: "Agent, model and options" });
    await fireEvent.click(picker);
    await fireEvent.click(
      within(screen.getByRole("menu", { name: "Agent, model and options" })).getByRole("menuitem", {
        name: /^Agent/,
      }),
    );
    await fireEvent.click(
      within(screen.getByRole("menu", { name: "agent options" })).getByRole("menuitem", {
        name: "poolside",
      }),
    );

    const dialog = screen.getByRole("dialog", { name: "Hand off to poolside?" });
    await fireEvent.click(within(dialog).getByRole("button", { name: "Hand Off" }));

    expect(handoffSession).toHaveBeenCalledWith("conversation-staged", "poolside");
    expect(sessionRepo.createSession).not.toHaveBeenCalled();
  });
});

const imageData =
  "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAusB9s8vH4QAAAAASUVORK5CYII=";

function gitStatus(overrides: Partial<GitStatusOutput> = {}): GitStatusOutput {
  return {
    isRepo: true,
    branch: "main",
    detached: false,
    ahead: 0,
    behind: 0,
    staged: [],
    unstaged: [],
    untracked: [],
    stashCount: 0,
    additions: 0,
    deletions: 0,
    ...overrides,
  };
}

function stallFileCheck() {
  return vi
    .spyOn(
      markdownHost as Required<Pick<typeof markdownHost, "checkFileExists">>,
      "checkFileExists",
    )
    .mockReturnValue(new Promise<boolean>(() => {}));
}

function retainPreview(
  repo: ReturnType<typeof makeSessionRepo>,
  bottom = true,
  anchorOnly = false,
  rowKey = "event-0",
) {
  const id = repo.conversationId;
  const identity = {
    store: "preview-handoff",
    conversation: id,
    seq: 8,
    at: "head",
    binding: "leg",
  };
  repo.previewIdentity = vi.fn(() => identity);
  saveViewport({
    ...identity,
    width: 0,
    height: 500,
    bottom,
    anchorOnly,
    historyStart: 1,
    scrollTop: 300,
    scrollHeight: 800,
    rows: [
      {
        key: rowKey,
        top: 400,
        left: 0,
        width: 200,
        height: 100,
        html: '<div class="virtual-list__row">Retained</div>',
      },
    ],
  });
  return identity;
}

/** A 160-row desktop transcript, revealed and pinned at its bottom (31500). */
async function renderPinnedLongTranscript(): Promise<{
  host: HTMLElement;
  setScrollHeight: (value: number) => void;
}> {
  appState.update((s) => ({ ...s, environment: { ...s.environment, assistantHost: "desktop" } }));
  const events = Array.from({ length: 160 }, (_, i) => ({
    eventKind: "user_message",
    messageId: "m" + i,
    content: [{ type: "text", text: "Row " + i }],
  }));
  const repo = makeSessionRepo({
    events,
    isPrompting: false,
    sessionLoadState: { status: "success" },
  });
  Object.assign(repo.getSessionByConversationId(repo.conversationId), { appliedSeq: 10 });
  const { container } = render(Harness, {
    props: { sessionRepo: repo, conversationRepo: makeConversationRepo() },
  });
  const host = container.querySelector<HTMLElement>("[data-chat-transcript-scroller]")!;
  let scrollHeight = 32000;
  Object.defineProperties(host, {
    scrollHeight: { get: () => scrollHeight, configurable: true },
    clientHeight: { value: 500, configurable: true },
  });
  await waitFor(() => expect(host.querySelector('[data-vkey="event-159"]')).toBeVisible());
  await new Promise(requestAnimationFrame);
  await new Promise(requestAnimationFrame);
  // jsdom's scrollTo does not move scrollTop; land the pin as a browser would.
  host.scrollTop = 31500;
  await fireEvent.scroll(host);
  await waitFor(() => expect(host.querySelector('[data-vkey="event-145"]')).not.toBeNull());
  return { host, setScrollHeight: (value) => (scrollHeight = value) };
}

function makeSessionRepo(overrides: Record<string, any> = {}): any {
  const { agents: agentOverrides, ...repoOverrides } = overrides;
  const repo: any = {
    conversationId: "conversation-current",
    sessionId: "s-current",
    sessionAgentServer: "poolside",
    sessionInfo: {
      sessionId: "s-current",
      cwd: "/workspace",
      title: "Current session",
      updatedAt: null,
      source: "native_session",
      readOnly: false,
      conversationId: "conversation-current",
      conversationKind: null,
      _meta: {},
    },
    sessionLoadState: { status: "waiting" },
    sessionLoadIntent: null,
    agents: {
      defaultAgentServer: "poolside",
      agentServerNames: ["poolside"],
      isConfigCacheLoadingFor: vi.fn(() => repo.isConfigCacheLoading),
      authRequiredForAgent: vi.fn(() => false),
      authInProgressForAgent: vi.fn(() => false),
      authMethodsForAgent: vi.fn(() => []),
      authUriForAgent: vi.fn(() => null),
      authenticate: vi.fn().mockResolvedValue(undefined),
      probeAuthentication: vi.fn().mockResolvedValue("pending"),
      refreshCachedConfig: vi.fn().mockResolvedValue(undefined),
      clearNonSessionError: vi.fn(),
      getInitializeResponse: vi.fn(),
      capabilitiesFor: vi.fn(() => null),
      promptCapabilitiesFor: vi.fn(() => null),
      supportsSteering: vi.fn(() => false),
      nonSessionErrorFor: vi.fn(() => null),
      defaultAgentServerPinned: false,
      defaultConfigOptionsFor: vi.fn(() => ({})),
      isPinnedConfigOption: vi.fn(() => false),
      setPinnedDefaultConfigOption: vi.fn().mockResolvedValue(undefined),
      unpinDefaultConfigOption: vi.fn().mockResolvedValue(undefined),
    },
    pendingSessionCwd: null,
    pendingConversationId: null,
    emitter: new EventTarget(),
    configOptions: [],
    availableCommands: [],
    availableModes: [],
    isSending: false,
    isPrompting: true,
    handoffTargetAgentServer: null,
    queuedPrompt: null,
    queuedPrompts: [],
    pendingHandoff: null,
    setupStatus: null,
    promptError: null,
    events: [
      {
        eventKind: "user_message",
        messageId: "m1",
        content: [{ type: "text", text: "hello" }],
      },
    ],
    turns: [],
    pendingPermissionRequests: [],
    plan: null,
    compacting: false,
    isChat: false,
    isReadOnly: false,
    isConfigCacheLoading: false,
    currentModeId: null,
    isPlanModeActive: false,
    canTogglePlanMode: false,
    planModeViaCollaboration: false,
    collaborationModeSurface: "none",
    createSession: vi.fn(
      (
        cwd: string,
        agentServer = "poolside",
        conversationId: string | null = null,
        options: { isChat?: boolean } = {},
      ) => {
        Object.assign(repo, {
          conversationId: conversationId ?? "conversation:local",
          sessionId: null,
          sessionAgentServer: agentServer,
          sessionInfo: null,
          pendingSessionCwd: cwd,
          pendingConversationId: conversationId ?? "conversation:local",
          ...(options.isChat === undefined ? {} : { isChat: options.isChat }),
        });
        return { conversationId: repo.conversationId };
      },
    ),
    getConversationStatus: vi.fn(() => ({ working: false, waitingForUser: false, unread: false })),
    clearUnread: vi.fn(),
    clearDescendantUnread: vi.fn(),
    claimVisibleConversation: vi.fn(() => () => {}),
    retryLastPrompt: vi.fn().mockResolvedValue(undefined),
    retryAfterError: vi.fn().mockResolvedValue(undefined),
    reloadLiveSession: vi.fn().mockResolvedValue(true),
    cancel: vi.fn().mockResolvedValue(undefined),
    enqueuePrompt: vi.fn(),
    clearQueuedPrompt: vi.fn(),
    prioritizeQueuedPrompt: vi.fn(),
    sendQueuedPrompt: vi.fn(),
    steerQueuedPrompt: vi.fn().mockResolvedValue(undefined),
    pendingConfigOption: vi.fn(() => null),
    setConfigOption: vi.fn(),
    togglePlanMode: vi.fn().mockResolvedValue(undefined),
    handoffSession: vi.fn().mockResolvedValue(undefined),
    selectPermissionOption: vi.fn(),
    unboundPermissionRequestsFor: vi.fn(() => []),
    pendingApprovals: [],
    ...repoOverrides,
  };
  Object.assign(repo.agents, agentOverrides);

  const session = {
    get sessionId() {
      return repo.sessionId;
    },
    get agentServer() {
      return repo.sessionAgentServer ?? repo.agents.defaultAgentServer;
    },
    get cwd() {
      return repo.pendingSessionCwd ?? repo.sessionInfo?.cwd ?? "/workspace";
    },
    get conversationId() {
      return repo.conversationId;
    },
    get pendingCwd() {
      return repo.sessionId === null ? repo.pendingSessionCwd : null;
    },
    get pendingConversationId() {
      return repo.sessionId === null ? repo.pendingConversationId : null;
    },
    get isChat() {
      return repo.isChat;
    },
    get sessionInfo() {
      return repo.sessionInfo ? { ...repo.sessionInfo, readOnly: repo.isReadOnly } : null;
    },
    get loadState() {
      return repo.sessionLoadState;
    },
    get loadIntent() {
      return repo.sessionLoadIntent;
    },
    get setupStatus() {
      return repo.setupStatus;
    },
    get isPrompting() {
      return repo.isPrompting;
    },
    get isPromptActive() {
      return repo.isPrompting;
    },
    get canEnqueuePrompt() {
      return repo.isPrompting && !repo.isReadOnly;
    },
    get canSteerPrompt() {
      return repo.isPrompting && !repo.isReadOnly && repo.agents.supportsSteering();
    },
    get isSending() {
      return repo.isSending;
    },
    get restoredWithoutHistory() {
      return repo.restoredWithoutHistory ?? false;
    },
    get historyReloadPending() {
      return repo.historyReloadPending ?? false;
    },
    get handoffTargetAgentServer() {
      return repo.handoffTargetAgentServer;
    },
    get queuedPrompt() {
      return repo.queuedPrompts[0] ?? null;
    },
    get queuedPrompts() {
      return repo.queuedPrompts;
    },
    get pendingHandoff() {
      return repo.pendingHandoff;
    },
    get events() {
      return repo.events;
    },
    get turns() {
      return repo.turns;
    },
    get plan() {
      return repo.plan;
    },
    get compacting() {
      return repo.compacting;
    },
    get promptError() {
      return repo.promptError;
    },
    get pendingPermissionRequests() {
      return repo.pendingPermissionRequests;
    },
    get configOptions() {
      return repo.configOptions;
    },
    get availableCommands() {
      return repo.availableCommands;
    },
    get availableModes() {
      return repo.availableModes;
    },
    get isPlanModeActive() {
      return repo.isPlanModeActive;
    },
    get canTogglePlanMode() {
      return repo.canTogglePlanMode;
    },
    get planModeViaCollaboration() {
      return repo.planModeViaCollaboration;
    },
    get collaborationModeSurface() {
      return repo.collaborationModeSurface;
    },
    pendingConfigOption: (configId: string) => repo.pendingConfigOption(configId),
    enqueuePrompt: (prompt: any) => repo.enqueuePrompt(prompt),
    clearQueuedPrompt: (id?: string) => repo.clearQueuedPrompt(id),
    prioritizeQueuedPrompt: (id?: string) => repo.prioritizeQueuedPrompt(id),
    sendQueuedPrompt: (id?: string) => repo.sendQueuedPrompt(id),
    steerQueuedPrompt: (id?: string) => repo.steerQueuedPrompt(id),
    cancel: (options?: any) => repo.cancel(options),
    retryLastPrompt: () => repo.retryLastPrompt(),
    retryAfterError: () => repo.retryAfterError(),
    setConfigOption: (configId: string, value: string) => repo.setConfigOption(configId, value),
    togglePlanMode: () => repo.togglePlanMode(),
    send: vi.fn().mockResolvedValue(null),
  };

  repo.getSessionByConversationId = vi.fn((conversationId: string | null | undefined) =>
    conversationId ? session : null,
  );

  return repo;
}

function federatedChatFixture() {
  appState.update((state) => ({
    ...state,
    environment: { ...state.environment, assistantHost: "desktop", operatingSystem: "win32" },
  }));
  const project: ACPNavProject = {
    path: "/remote/project",
    name: "Remote project",
    workspaceId: "remote-workspace",
    projectId: "remote-project",
    isWorktree: false,
    collapsed: false,
    displayOrder: 0,
    createdAt: "",
    updatedAt: "",
  };
  const profiles = {
    list: vi.fn(),
    forget: vi.fn(),
    update: vi.fn(),
    setup: { listSshHosts: vi.fn(), start: vi.fn(), cancel: vi.fn(), subscribe: vi.fn() },
  };
  const api = {
    list: vi.fn(async () => ({ projects: [project], conversations: [] })),
    listAgents: vi.fn<(id: string) => Promise<RemoteAgentCatalog>>(),
    verifyAgent: vi.fn(),
    transfer: vi.fn(),
    open: vi.fn(),
  };
  const federation = new FederatedWorkspaces(profiles, api, () => []);
  federation.catalogs = [
    { id: "vakna", name: "Vakna" },
    { id: "other", name: "Other Mac" },
  ].map((host) => ({
    host: { ...host, transport: "ssh", url: `https://${host.id}.test` },
    online: true,
    state: { projects: host.id === "vakna" ? [project] : [], conversations: [] },
  }));
  const props = {
    activeConversationId: null,
    onShowAgentSettings: vi.fn(),
    sessionRepo: makeSessionRepo({ agents: { agentServerNames: [] } }),
    conversationRepo: makeConversationRepo(),
    workspaceComposer: { federation, onAddHost: vi.fn(), submitLocal: vi.fn() },
  };
  return { props, api, federation };
}

function makeConversationRepo(overrides: Record<string, any> = {}): any {
  const sessions = overrides.sessions ?? [];
  return {
    projects: [],
    sessions,
    refreshState: { status: "success", value: sessions },
    emitter: new EventTarget(),
    refresh: vi.fn().mockResolvedValue(undefined),
    upsertProject: vi.fn().mockResolvedValue(undefined),
    createPendingConversation: vi.fn(),
    getSession: vi.fn(),
    getWorktreeBusy: vi.fn(),
    setWorktreeBusy: vi.fn(),
    clearWorktreeBusy: vi.fn(),
    requestDelete: vi.fn(),
    isDeleteRequested: vi.fn(() => false),
    removeWorktree: vi.fn().mockResolvedValue(undefined),
    ...overrides,
  };
}
