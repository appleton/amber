import { ACP_WORKTREE_RENAMED_EVENT } from "@camber/features/acp/nav";
import { render } from "@testing-library/svelte";
import { expect, it, vi } from "vitest";
import type { Repositories } from "./Repositories.svelte";
import Harness from "./Repositories.test.svelte";
it.each([false, true])(
  "routes worktree changes while mounted and releases the listener (owned=%s)",
  async (owned) => {
    let repos!: Repositories;
    const view = render(Harness, {
      props: {
        owned,
        created: (r) => {
          repos = r;
        },
        sender: vi.fn(async () => ({ revision: 1, pending: [], summaries: [], agentStates: [] })),
      },
    });
    const refresh = vi.spyOn(repos.acpGithubRepo, "refresh").mockResolvedValue(undefined);
    const event = () =>
      repos.acpProjectRepo.emitter.dispatchEvent(new Event(ACP_WORKTREE_RENAMED_EVENT));
    event();
    expect(refresh).toHaveBeenCalledExactlyOnceWith(undefined, { force: true });
    await view.unmount();
    event();
    expect(refresh).toHaveBeenCalledTimes(1);
  },
);
