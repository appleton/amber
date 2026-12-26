import { fireEvent, render, screen, waitFor } from "@testing-library/svelte";
import { expect, it, vi } from "vitest";
import { ACP_SESSION_CLOSE_EVENT } from "../navTypes";
import DesktopArchivedChatsSection from "./DesktopArchivedChatsSection.svelte";

const { emitter, refresh } = vi.hoisted(() => ({
  emitter: new EventTarget(),
  refresh: vi.fn(async (_scope: string) => {}),
}));
vi.mock("../features/ConversationRepository.svelte", () => ({
  getACPConversationRepo: () => ({ emitter, sessions: [] }),
}));
vi.mock("../features/ProjectRepository.svelte", () => ({
  getACPProjectRepo: () => ({ projects: [{ name: "Project", path: "/project" }] }),
}));
vi.mock("../features/LocalHistoryRepository.svelte", () => ({
  getACPLocalHistoryRepo: () => ({
    refresh,
    sessions: [],
    state: { status: "success" },
    listFailures: [],
  }),
}));
vi.mock("./sidebar/SidebarController.svelte", () => ({
  setAcpSidebarController: () => ({}),
  getAcpSidebarController: () => ({}),
}));

it("refreshes the current project on archive commit and stops listening on unmount", async () => {
  const { unmount } = render(DesktopArchivedChatsSection);
  expect(refresh).toHaveBeenCalledWith("/");
  await fireEvent.change(screen.getByLabelText("Filter archive by project"), {
    target: { value: "/project" },
  });
  await waitFor(() => expect(refresh).toHaveBeenLastCalledWith("/project"));
  refresh.mockClear();
  emitter.dispatchEvent(new CustomEvent(ACP_SESSION_CLOSE_EVENT));
  expect(refresh.mock.calls).toEqual([["/project"]]);
  unmount();
  emitter.dispatchEvent(new CustomEvent(ACP_SESSION_CLOSE_EVENT));
  expect(refresh).toHaveBeenCalledTimes(1);
});
