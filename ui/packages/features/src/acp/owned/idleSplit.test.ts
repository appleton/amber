import { expect, it, vi } from "vitest";
import { ownedSessionFixture } from "../features/testSupport/ownedSession";

it("reopens a suspended provider once when either split becomes visible again", async () => {
  const f = ownedSessionFixture();
  try {
    const session = await f.open();
    const result = await f.methods.open.mock.results[0]!.value;
    const idle = f.append("sessionState", { ...result.state, loadState: "idle" });
    await vi.waitFor(() => expect(session?.stream.cursor).toBe(idle));
    expect(f.methods.open).toHaveBeenCalledTimes(1);
    const release = f.repo.claimVisibleConversation("a");
    const releaseSecond = f.repo.claimVisibleConversation("a");
    await vi.waitFor(() => expect(f.methods.open).toHaveBeenCalledTimes(2));
    expect(f.methods.open.mock.lastCall?.[0]).toEqual({ conversationId: "a", intent: "view" });
    releaseSecond();
    release();
  } finally {
    f.repo.dispose();
  }
});

it("keeps a suspended archive preview read-only across another split claim", async () => {
  const f = ownedSessionFixture();
  try {
    const inspect = () =>
      f.repo.loadSessionRecord("session-a", "/repo", [], { conversationId: "a" }, "codex", {
        readOnlyInspection: true,
      });
    const preview = await inspect();
    const result = await f.methods.open.mock.results[0]!.value;
    const idle = f.append("sessionState", { ...result.state, loadState: "idle", readOnly: true });
    await vi.waitFor(() => expect(preview?.stream.cursor).toBe(idle));
    const release = f.repo.claimVisibleConversation("a");
    await inspect();
    expect(f.methods.open.mock.calls.map(([p]) => p.intent)).toEqual(["inspect"]);
    expect(preview?.sessionInfo?.readOnly).toBe(true);
    release();
  } finally {
    f.repo.dispose();
  }
});
