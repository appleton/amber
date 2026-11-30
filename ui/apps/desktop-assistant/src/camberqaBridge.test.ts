import { afterEach, expect, it, vi } from "vitest";
import { startCamberQABridge } from "./camberqaBridge";

vi.mock("@camber/features/acp", () => ({ appState: {} }));

afterEach(() => {
  vi.unstubAllGlobals();
  vi.unstubAllEnvs();
  vi.restoreAllMocks();
});

it("runs dump, load and restart commands against the mounted debug API", async () => {
  vi.stubEnv("VITE_CAMBERQA_BRIDGE_URL", "https://qa.test");
  vi.stubEnv("VITE_CAMBERQA_BRIDGE_TOKEN", "fixture");
  const commands = [
    { id: "1", command: "getACPDump", args: [] },
    { id: "2", command: "loadACPDump", args: ["fixture dump"] },
    { id: "3", command: "restartACPServer", args: ["fixture-agent"] },
  ];
  const results = new Map<string, unknown>();
  vi.stubGlobal("fetch", async (url: string, init: RequestInit) => {
    if (url.endsWith("/next")) {
      const item = commands.shift();
      return item ? Response.json(item) : new Promise<Response>(() => {});
    }
    const { id, ...result } = JSON.parse(String(init.body));
    results.set(id, result);
    return Response.json({});
  });
  for (const level of ["debug", "info", "log", "warn", "error"] as const) vi.spyOn(console, level);
  const debug = {
    dumpJSON: vi.fn(() => "captured"),
    load: vi.fn(),
    restartServer: vi.fn(),
  };
  const onACPDebugReady = startCamberQABridge();
  onACPDebugReady(debug);
  await vi.waitFor(() => expect(results.size).toBe(3));
  expect(results.get("1")).toEqual({ ok: true, body: "captured" });
  expect(results.get("2")).toEqual({ ok: true, body: "ACP dump loaded" });
  expect(results.get("3")).toEqual({ ok: true, body: "ACP server restarted: fixture-agent" });
  expect(debug.load).toHaveBeenCalledWith("fixture dump");
  expect(debug.restartServer).toHaveBeenCalledWith("fixture-agent");
});
