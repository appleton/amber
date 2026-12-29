import { describe, expect, it, vi } from "vitest";
import { ProtocolPeer, protocolValue } from "./index.js";

describe("protocol compatibility", () => {
  it("translates reserved names while preserving message text", () => {
    expect(
      protocolValue({
        method: "camber/conversation/didAppend",
        params: { _meta: { "camber/step_id": "step" }, text: "camber/conversation/open" },
      }),
    ).toEqual({
      method: "amber/conversation/didAppend",
      params: { _meta: { "amber/step_id": "step" }, text: "camber/conversation/open" },
    });
  });

  it("uses the namespace selected by the transport handshake", async () => {
    const call = vi.fn().mockResolvedValue({});
    const peer = new ProtocolPeer();
    await peer.call(call, "amber/conversation/open", {});
    peer.legacy = true;
    await peer.call(call, "amber/conversation/sendBlocks", {});
    expect(call.mock.calls.map(([method]) => method)).toEqual([
      "amber/conversation/open",
      "camber/conversation/sendBlocks",
    ]);
  });

  it.each([-32601, -32603, -32000, undefined])(
    "does not retry an ambiguous failure (%s)",
    async (code) => {
      const call = vi.fn().mockRejectedValue({ code });
      await expect(
        new ProtocolPeer().call(call, "amber/conversation/sendBlocks", {}),
      ).rejects.toEqual({ code });
      expect(call).toHaveBeenCalledTimes(1);
    },
  );
});
