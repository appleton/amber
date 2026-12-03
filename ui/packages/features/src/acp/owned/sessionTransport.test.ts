import { createHash, webcrypto } from "node:crypto";
import { expect, it, vi } from "vitest";
import { hydratePayload, sessionMethods, type SessionTransport } from "./sessionTransport";

it("resumes an interrupted payload from the last validated page", async () => {
  vi.stubGlobal("crypto", webcrypto);
  try {
    const data = Buffer.from(JSON.stringify("a".repeat(300_000)));
    const ref = { digest: createHash("sha256").update(data).digest("hex"), size: data.length };
    let disconnected = false;
    const read = vi.fn<typeof sessionMethods.readPayload>(async ({ offset, length }) => {
      if (offset > 0 && !disconnected) {
        disconnected = true;
        throw new Error("lost socket");
      }
      return {
        bytes: data.subarray(offset, offset + length).toString("base64"),
        digest: ref.digest,
        total: ref.size,
      };
    });
    const port: SessionTransport = {
      storeId: "store",
      methods: { ...sessionMethods, readPayload: read },
      onAppend: () => () => {},
      onReconnect: () => () => {},
    };
    await expect(hydratePayload(port, "c", 1, ref)).rejects.toThrow("lost socket");
    expect(await hydratePayload(port, "c", 1, ref)).toEqual(JSON.parse(data.toString()));
    expect(read.mock.calls.filter(([p]) => p.offset === 0)).toHaveLength(1);
  } finally {
    vi.unstubAllGlobals();
  }
});
