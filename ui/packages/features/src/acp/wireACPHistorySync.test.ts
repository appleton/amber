import { initializeStatefulModule } from "@camber/helperapi";
import { expect, it, vi } from "vitest";
import { ownedSessionFixture } from "./features/testSupport/ownedSession";

it.each(["live", "replay"])(
  "binds debug capture once on %s delivery, with no duplicate history writes",
  async (delivery) => {
    const debug = {
      prepareConversation: vi.fn(),
      refreshAfterTurn: vi.fn(),
      capture: { bindConversationSession: vi.fn(), resetConversationCollecting: vi.fn() },
    };
    const call = vi.fn();
    initializeStatefulModule({ jsonrpcCall: call, jsonrpcNotify: vi.fn() });
    const f = ownedSessionFixture(debug);
    if (delivery === "replay") f.append("sessionBound", f.binding);
    const session = (await f.open())!;
    if (delivery === "live") f.append("sessionBound", f.binding);
    f.append("turnStarted", { turnId: "t" });
    f.message("command", "First prompt", "t");
    const seq = f.append("summaryChanged", { title: "Generated title", changedFields: ["title"] });
    await session.stream.waitFor(() => session.stream.cursor >= seq);
    expect(session.sessionInfo).toMatchObject({
      cwd: "/repo",
      sessionId: "session-a",
      title: "Generated title",
    });
    expect(debug.capture.bindConversationSession).toHaveBeenCalledExactlyOnceWith(
      "codex",
      "a",
      "session-a",
    );
    expect(call).not.toHaveBeenCalled();
    f.repo.dispose();
    f.append("sessionBound", f.binding);
    await Promise.resolve();
    expect(debug.capture.bindConversationSession).toHaveBeenCalledTimes(1);
  },
);
