import "#tailwind.css";
import { cleanup, fireEvent, render, waitFor, within } from "@testing-library/svelte";
import { afterEach, expect, it, vi } from "vitest";
import Harness from "../src/acp/components/chat/ChatPane.test.svelte";
import { ACPConversationRepositoryWriter } from "../src/acp/features/ConversationRepository.svelte";
import { ownedSessionFixture } from "../src/acp/features/testSupport/ownedSession";
import { appState } from "../src/acp/hostAdapter";
import { initializeStatefulModule } from "../src/acp/hostRpc";
import { STANDARD_COMPACTION_NOTIFICATION } from "../src/acp/types";

afterEach(cleanup);

it("shows compaction progress and the completed summary in the transcript", async () => {
  initializeStatefulModule(vi.fn().mockResolvedValue(undefined));
  appState.update((s) => ({ ...s, environment: { ...s.environment, assistantHost: "desktop" } }));
  const f = ownedSessionFixture();
  f.append("sessionBound", f.binding);
  f.message("prompt", "Review the conversation so far.");
  await f.open();
  const conversations = Object.assign(new ACPConversationRepositoryWriter(), { projects: [] });
  conversations.refreshState = { status: "success", value: [] };
  const view = render(Harness, {
    props: {
      sessionRepo: f.repo,
      conversationRepo: conversations.publicAPI(),
      activeConversationId: "a",
    },
  });
  const compact = (status: string, summary?: string) =>
    f.append("acp", {
      method: STANDARD_COMPACTION_NOTIFICATION,
      params: {
        sessionId: f.binding.sessionId,
        update: {
          sessionUpdate: "compaction_update",
          compactionId: "compact-1",
          status,
          summary: summary ? [{ type: "text", text: summary }] : undefined,
        },
      },
    });

  try {
    await view.findByText("Review the conversation so far.");
    const transcript = within(view.container.querySelector("[data-chat-transcript-scroller]")!);
    compact("in_progress");
    await waitFor(() => expect(transcript.getByText("Compacting conversation…")).toBeVisible());

    const summary = "The conversation was summarized.";
    compact("completed", summary);
    const completed = await transcript.findByRole("button", { name: "Context compacted" });
    await waitFor(() => expect(view.queryByText("Compacting conversation…")).toBeNull());
    expect(completed).toHaveAttribute("aria-expanded", "false");
    await fireEvent.click(completed);
    expect(await transcript.findByText(summary)).toBeVisible();
  } finally {
    view.unmount();
    f.repo.dispose();
  }
});
