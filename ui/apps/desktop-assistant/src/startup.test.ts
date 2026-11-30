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

it.each(["0", "1"])(
  "enters and reveals normal main in production even with compiled flag %s",
  async (flag) => {
    vi.resetModules();
    vi.stubEnv("DEV", false);
    vi.stubEnv("PROD", true);
    vi.stubEnv("VITE_CAMBER_SERVER_OWNED", flag);
    document.body.innerHTML = '<div id="desktop-startup-logo"></div>';
    vi.stubGlobal("matchMedia", () => ({ matches: false }));
    vi.stubGlobal("requestAnimationFrame", (callback: FrameRequestCallback) => callback(0));
    await import("./startup");
    await vi.waitFor(() => expect(complete).toHaveBeenCalledOnce());
    expect(start).toHaveBeenCalledOnce();
  },
);
