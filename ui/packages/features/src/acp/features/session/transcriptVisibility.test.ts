import { afterEach, describe, expect, it, vi } from "vitest";
import { transcriptFixture } from "../testSupport/ownedSession";
import { enableAcpTranscriptBatching } from "./transcriptBatching";

function stubAnimationFrames(): Array<(t: number) => void> {
  const rafQueue: Array<(t: number) => void> = [];
  let nextHandle = 1;
  vi.stubGlobal("requestAnimationFrame", (cb: (t: number) => void) => {
    rafQueue.push(cb);
    return nextHandle++;
  });
  vi.stubGlobal("cancelAnimationFrame", (handle: number) => {
    const idx = handle - 1;
    if (idx >= 0 && idx < rafQueue.length) {
      rafQueue.splice(idx, 1);
    }
  });
  return rafQueue;
}

afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
  vi.clearAllMocks();
});

describe("ACP transcript visibility", () => {
  it("moves unclaimed sessions to the slow timer cadence instead of RAF", async () => {
    const rafQueue = stubAnimationFrames();
    enableAcpTranscriptBatching();
    const { repo, session, appendChunk } = await transcriptFixture();

    // Some other conversation is on screen; the loaded session is hidden.
    repo.claimVisibleConversation("some-other-conversation");
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });

    const eventsBefore = session.events;
    await appendChunk("chunk 1");
    await appendChunk(" chunk 2");

    // Hidden sessions schedule no animation frame and stay unpublished ...
    expect(rafQueue).toHaveLength(0);
    expect(session.events).toBe(eventsBefore);

    // ... until the slow hidden-cadence timer fires.
    vi.advanceTimersByTime(1000);
    expect(session.events).toHaveLength(1);
    expect(session.events[0]).toMatchObject({ eventKind: "agent_message" });
  });

  it("flushes a pending hidden update the moment its conversation is claimed", async () => {
    stubAnimationFrames();
    enableAcpTranscriptBatching();
    const { repo, session, appendChunk } = await transcriptFixture();

    repo.claimVisibleConversation("some-other-conversation");
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });

    await appendChunk("while hidden");
    expect(session.events).toHaveLength(0);

    // Opening the conversation publishes synchronously — no timer advance.
    repo.claimVisibleConversation(session.conversationId);
    expect(session.events).toHaveLength(1);
  });

  it("returns a released conversation to the hidden cadence", async () => {
    const rafQueue = stubAnimationFrames();
    enableAcpTranscriptBatching();
    const { repo, session, appendChunk } = await transcriptFixture();
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });

    const release = repo.claimVisibleConversation(session.conversationId);
    await appendChunk("visible");
    expect(rafQueue).toHaveLength(0);
    vi.advanceTimersByTime(32);
    expect(rafQueue).toHaveLength(1);
    rafQueue.splice(0).forEach((cb) => cb(0));

    release();
    await appendChunk(" hidden");
    expect(rafQueue).toHaveLength(0);

    vi.advanceTimersByTime(1000);
    expect(session.events).toHaveLength(1);
  });

  it("reschedules a pending visible update when the surface is hidden", async () => {
    const rafQueue = stubAnimationFrames();
    enableAcpTranscriptBatching();
    const { repo, session, appendChunk } = await transcriptFixture();
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });

    const release = repo.claimVisibleConversation(session.conversationId);
    const eventsBefore = session.events;
    await appendChunk("visible then hidden");
    release();

    vi.advanceTimersByTime(32);
    expect(rafQueue).toHaveLength(0);
    expect(session.events).toBe(eventsBefore);

    vi.advanceTimersByTime(968);
    expect(session.events).toHaveLength(1);
  });

  it("keeps sessions on the visible cadence when no surface has ever claimed", async () => {
    const rafQueue = stubAnimationFrames();
    enableAcpTranscriptBatching();
    const { appendChunk } = await transcriptFixture();
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });

    await appendChunk("chunk");
    expect(rafQueue).toHaveLength(0);
    vi.advanceTimersByTime(32);
    expect(rafQueue).toHaveLength(1);
  });

  it("counts overlapping claims and keeps the pendingApprovals identity stable", async () => {
    const rafQueue = stubAnimationFrames();
    enableAcpTranscriptBatching();
    const { repo, session, appendChunk } = await transcriptFixture();
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });

    const releaseA = repo.claimVisibleConversation(session.conversationId);
    const releaseB = repo.claimVisibleConversation(session.conversationId);
    releaseA();
    releaseA(); // double release is a no-op

    // Still claimed by B: streaming publishes on the visible frame-aligned cadence.
    await appendChunk("chunk");
    expect(rafQueue).toHaveLength(0);
    vi.advanceTimersByTime(32);
    expect(rafQueue).toHaveLength(1);
    releaseB();

    const approvalsBefore = repo.pendingApprovals;
    repo.claimVisibleConversation("other")();
    expect(repo.pendingApprovals).toBe(approvalsBefore);
  });
});
