import { expect, it, vi } from "vitest";
import { ownedSessionFixture } from "../features/testSupport/ownedSession";

it("waits for the target's config and prompt capabilities before staging a handoff", async () => {
  const f = ownedSessionFixture();
  try {
    await f.open();
    let ready!: () => void;
    const probe = new Promise<void>((resolve) => {
      ready = resolve;
    });
    const prepare = vi.spyOn(f.repo.agents, "ensureCachedConfig").mockReturnValue(probe);
    const stage = vi.spyOn(f.methods, "stageHandoff").mockImplementation(async (p) => ({
      commandId: p.commandId,
      seq: f.append("handoffChanged", {
        phase: "staged",
        handoffId: "first-handoff",
        sourceLeg: f.binding.legId,
        targetAgentServer: p.targetAgentServer,
        sourceHeadSeq: p.sourceHeadSeq,
      }),
    }));
    const handoff = f.repo.handoffSession("a", "next-agent");
    await vi.waitFor(() => expect(prepare).toHaveBeenCalledWith("next-agent", "/repo"));
    expect(stage).not.toHaveBeenCalled();
    vi.spyOn(f.repo.agents, "promptCapabilitiesFor").mockReturnValue({ embeddedContext: true });
    ready();
    await handoff;
    expect(stage).toHaveBeenCalledWith(
      expect.objectContaining({
        targetAgentServer: "next-agent",
        snapshot: expect.objectContaining({
          context: expect.objectContaining({ type: "resource" }),
        }),
      }),
    );
  } finally {
    f.repo.dispose();
  }
});
