import "#tailwind.css";
import type { ACPConversationSummary } from "@camber/features/acp";
import { cleanup, render, waitFor } from "@testing-library/svelte";
import { userEvent } from "@vitest/browser/context";
import { afterEach, expect, it, vi } from "vitest";
// eslint-disable-next-line no-restricted-imports -- Render the internal row without exposing it in the public ACP API.
import ConversationRow from "../src/acp/components/sidebar/ConversationRow.svelte";

vi.mock("../src/acp/components/sidebar/SidebarController.svelte.ts", () => ({
  getAcpSidebarController: () => ({ isRenamingConversation: () => false }),
}));

afterEach(cleanup);

it("keeps a clipped desktop title in place when the first prompt starts working", async () => {
  const title = "Research automatic Tailscale integration for the desktop application";
  const session = {
    id: "one",
    sessionId: null,
    title,
    draftPromptPresent: true,
  } as ACPConversationSummary;
  const { container, getByText, getByLabelText, queryByLabelText, rerender } = render(
    ConversationRow,
    {
      props: { session, desktop: true, agentName: "Amber", onOpen: vi.fn() },
    },
  );
  container.style.width = "240px";
  const titleBounds = () => getByText(title).parentElement!.getBoundingClientRect();
  const draft = titleBounds();
  expect(getByLabelText("Unsent draft")).toBeVisible();

  await rerender({
    session: { ...session, sessionId: "bound", draftPromptPresent: false },
    working: true,
  });
  expect(queryByLabelText("Unsent draft")).toBeNull();
  expect(getByLabelText("Conversation responding")).toBeVisible();
  expect(titleBounds().left).toBe(draft.left);
  expect(titleBounds().right).toBe(draft.right);
});

it.each([
  {},
  { working: true },
  { shortcutHint: "⌘1" },
  { unread: true },
  { waitingForUser: true },
])("reveals the end of a clipped title without moving the archive button (%o)", async (status) => {
  const title = "Research automatic Tailscale integration for the desktop application";
  const session = { id: "one", sessionId: "one", title } as ACPConversationSummary;
  const { container, getByRole, getByText } = render(ConversationRow, {
    props: {
      ...status,
      session,
      desktop: true,
      agentName: "Amber",
      onOpen: vi.fn(),
      onArchive: vi.fn(),
    },
  });
  container.classList.add("group"); // ConversationRowPopover owns the row's hover and focus state.
  container.style.width = "240px";
  const button = getByRole("button", { name: title + " - Amber" });
  const archive = getByRole("button", { name: "Archive " + title });
  const text = getByText(title);
  const bounds = () => text.getBoundingClientRect();
  const start = bounds().left;
  const archiveLeft = archive.getBoundingClientRect().left;
  expect(bounds().right).toBeGreaterThan(archiveLeft);
  const idleRight = button.getBoundingClientRect().right;
  if (Object.keys(status).length) expect(idleRight).toBeLessThan(archiveLeft);
  else expect(idleRight).toBeGreaterThan(archiveLeft);

  await userEvent.hover(button);
  expect(button.getBoundingClientRect().right).toBeLessThan(archiveLeft);
  await waitFor(() => expect(text.getAnimations().length).toBeGreaterThan(0));
  for (const animation of button.getAnimations({ subtree: true })) animation.finish();
  expect(bounds().left).toBeLessThan(start);
  expect(bounds().right).toBeCloseTo(button.getBoundingClientRect().right, 0);
  expect(archive.getBoundingClientRect().left).toBe(archiveLeft);

  await userEvent.unhover(button);
  await waitFor(() => expect(bounds().left).toBe(start));
  expect(button.getBoundingClientRect().right).toBe(idleRight);

  container.style.width = "800px";
  await userEvent.hover(button);
  await waitFor(() => expect(text.getAnimations()).toHaveLength(0));
  expect(bounds().left).toBe(start);
});

it("reveals a title that only overflows when the archive button appears", async () => {
  const title = "Preview the new sidebar";
  const session = { id: "one", sessionId: "one", title } as ACPConversationSummary;
  const { container, getByTestId, getByText } = render(ConversationRow, {
    props: { session, desktop: true, agentName: "Amber", onOpen: vi.fn(), onArchive: vi.fn() },
  });
  container.classList.add("group");
  const button = getByTestId("acp-conversation-row");
  const text = getByText(title);
  const spare = button.getBoundingClientRect().right - text.getBoundingClientRect().right;
  container.style.width = `${container.getBoundingClientRect().width - spare + 8}px`;
  expect(text.getBoundingClientRect().right).toBeLessThan(button.getBoundingClientRect().right);

  await userEvent.hover(button);
  await waitFor(() => expect(text.getAnimations().length).toBeGreaterThan(0));
  await userEvent.unhover(button);
  await waitFor(() => expect(text.getAnimations()).toHaveLength(0));
  expect(text.getBoundingClientRect().right).toBeLessThan(button.getBoundingClientRect().right);
});
