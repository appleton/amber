import { afterEach, expect, it, vi } from "vitest";

const { start, complete } = vi.hoisted(() => ({
  start: vi.fn(async ({ onShellInteractive }: { onShellInteractive: () => void }) =>
    onShellInteractive(),
  ),
  complete: vi.fn(),
}));
vi.mock("./main", () => ({ start }));
vi.mock("./startupDiagnostics", () => ({
  completeStartupDiagnostics: complete,
  initStartupDiagnostics: vi.fn(),
  logStartupDiagnostic: vi.fn(),
}));
vi.mock("./DesktopStartupFrame.svelte", () => ({ default: vi.fn() }));
vi.mock("svelte", () => ({ mount: vi.fn(), unmount: vi.fn() }));

afterEach(() => {
  vi.unstubAllEnvs();
  vi.unstubAllGlobals();
  vi.clearAllMocks();
});

it("enters and reveals normal main in production", async () => {
  vi.resetModules();
  vi.stubEnv("DEV", false);
  vi.stubEnv("PROD", true);
  document.body.innerHTML = '<div id="desktop-startup-logo"></div>';
  vi.stubGlobal("matchMedia", () => ({ matches: false }));
  vi.stubGlobal("requestAnimationFrame", (callback: FrameRequestCallback) => callback(0));
  await import("./startup");
  await vi.waitFor(() => expect(complete).toHaveBeenCalledOnce());
  expect(start).toHaveBeenCalledOnce();
});
