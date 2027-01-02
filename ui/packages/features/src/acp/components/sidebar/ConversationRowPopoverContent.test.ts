import { fireEvent, render, screen, waitFor } from "@testing-library/svelte";
import { beforeEach, describe, expect, it, vi } from "vitest";
import type { ACPConversationSummary } from "../../navTypes";
import ConversationRowPopoverContent from "./ConversationRowPopoverContent.svelte";

const sidebar = vi.hoisted(() => ({
  liveSessionFor: vi.fn(() => null),
}));

const getPromptContext = vi.hoisted(() => vi.fn(async () => []));

vi.mock("./SidebarController.svelte", () => ({
  getAcpSidebarController: () => sidebar,
}));

vi.mock("../../features/GithubRepository.svelte", () => ({
  getACPGithubRepo: () => ({ branchFor: () => "" }),
}));

vi.mock("../../hostRpc", () => ({
  rpc: { getPromptContext },
}));

const session: ACPConversationSummary = {
  id: "conversation-1",
  sessionId: "session-1",
  agentServer: "poolside",
  workingDirectories: ["/repo"],
  cwd: "/repo",
  title: "Conversation title",
  updatedAt: null,
  source: "native_session",
  readOnly: false,
  errorMessage: null,
  cancellationReason: null,
  conversationId: "conversation-1",
  conversationKind: "agentic",
  agentId: null,
  _meta: {},
};

describe("ConversationRowPopoverContent", () => {
  beforeEach(() => {
    sidebar.liveSessionFor.mockReturnValue(null);
    getPromptContext.mockClear();
  });

  it("never looks up a remote conversation in the local live repository", () => {
    sidebar.liveSessionFor.mockClear();
    render(ConversationRowPopoverContent, {
      props: { session, agentName: "Amber", host: { id: "server", name: "Server", online: true } },
    });
    expect(screen.getByText("Amber · Server")).toBeInTheDocument();
    expect(sidebar.liveSessionFor).not.toHaveBeenCalled();
    expect(getPromptContext).not.toHaveBeenCalled();
  });

  it("breaks long edited file names", async () => {
    const fileName = "amber-whisper-server-aarch64-apple-darwin";

    render(ConversationRowPopoverContent, {
      props: {
        session: {
          ...session,
          metadata: {
            processes: [],
            explored: [],
            edited: [{ fileName, filePath: `src/${fileName}` }],
          },
        },
        agentName: "Amber",
      },
    });

    const fileNameElement = await screen.findByText(fileName);
    expect(fileNameElement).toHaveClass("min-w-0", "break-all");
    expect(fileNameElement).not.toHaveClass("shrink-0");
  });

  it("caps long activity lists", () => {
    render(ConversationRowPopoverContent, {
      props: {
        session: {
          ...session,
          metadata: {
            processes: Array.from({ length: 8 }, (_, index) => `process ${index + 1}`),
            explored: [],
            edited: [],
          },
        },
        agentName: "Amber",
      },
    });

    expect(screen.queryByText("process 1")).not.toBeInTheDocument();
    expect(screen.getByText("process 8")).toBeInTheDocument();
    expect(screen.getByText("3 more")).toBeInTheDocument();
    expect(screen.queryByLabelText("Conversation responding")).toBeNull();
  });

  it("shows progress while the conversation is responding", () => {
    sidebar.liveSessionFor.mockReturnValue({
      configOptions: [],
      usage: { used: 0, max: 0 },
      plan: null,
      metadata: { processes: ["Build"], explored: [], edited: [] },
      isPrompting: true,
    } as never);
    render(ConversationRowPopoverContent, { props: { session, agentName: "Amber" } });
    expect(screen.getByRole("img", { name: "Conversation responding" })).toBeVisible();
  });

  it("fetches the branch only after project details are expanded", async () => {
    sidebar.liveSessionFor.mockReturnValue({
      configOptions: [],
      usage: { used: 0, max: 0 },
      plan: null,
      metadata: { processes: [], explored: [], edited: [] },
      isPrompting: false,
    } as never);

    render(ConversationRowPopoverContent, {
      props: { session, agentName: "Amber" },
    });

    expect(getPromptContext).not.toHaveBeenCalled();

    await fireEvent.click(screen.getByRole("button", { name: "Project details" }));

    await waitFor(() => expect(getPromptContext).toHaveBeenCalledOnce());
  });
});
