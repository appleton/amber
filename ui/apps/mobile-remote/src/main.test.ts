import type { RemoteHostCallbacks } from "@camber/remote-client";
import { afterEach, expect, it, vi } from "vitest";

const { mount, negotiate, panel, hostOptions } = vi.hoisted(() => ({
  mount: vi.fn(),
  negotiate: vi.fn(),
  panel: vi.fn(),
  hostOptions: vi.fn(),
}));
vi.mock("svelte", () => ({ mount }));
vi.mock("@camber/assistant", () => ({ init: vi.fn(), MobilePanel: panel }));
vi.mock("@camber/features/acp", () => ({ appState: { update: vi.fn() } }));
vi.mock("@camber/remote-client", () => ({
  adoptHandoffDeviceToken: vi.fn(),
  RemoteHost: class {
    constructor(callbacks: RemoteHostCallbacks) {
      hostOptions(callbacks);
    }
    getConversationCapability = negotiate;
  },
}));
vi.mock("./PairScreen.svelte", () => ({ default: vi.fn() }));
vi.mock("./router", () => ({ createMobileRouter: vi.fn() }));
vi.mock("./theme", () => ({
  applyMobileTheme: vi.fn(),
  mobileColorTheme: vi.fn(),
  onSystemThemeChange: vi.fn(),
}));
vi.mock("./hostStatus.svelte", () => ({ createHostStatus: () => ({}) }));
afterEach(() => {
  vi.unstubAllGlobals();
  vi.clearAllMocks();
});

it.each([
  undefined,
  { protocolVersion: 2, mode: "owned", storeId: "b92732e4-c1af-43b3-9ac8-8eb84fe399ab" },
])(
  "mounts one normal panel only after the paired host selects its driver (%j)",
  async (capability) => {
    vi.resetModules();
    vi.stubGlobal("fetch", async () => Response.json({ deviceId: "phone" }));
    document.body.innerHTML = '<div id="app"></div>';
    let select!: (value: typeof capability) => void;
    negotiate.mockReturnValue(
      new Promise((resolve) => {
        select = resolve;
      }),
    );
    await import("./main");
    await vi.waitFor(() => expect(negotiate).toHaveBeenCalledOnce());
    expect(mount).not.toHaveBeenCalled();
    select(capability);
    await vi.waitFor(() => expect(mount).toHaveBeenCalledOnce());
    const [component, { props }] = mount.mock.calls[0]!;
    expect(component).toBe(panel);
    expect(props.initialState.environment.assistantHost).toBe("mobile");
    if (capability) expect(props.conversationCapability).toEqual(capability);
    else expect(props).not.toHaveProperty("conversationCapability");
  },
);

it("uses the authenticated document's legacy bootstrap on first offline load", async () => {
  vi.resetModules();
  localStorage.clear();
  vi.stubGlobal("fetch", async () => {
    throw new Error("Offline");
  });
  vi.stubGlobal("performance", {
    now: () => Date.now(),
    getEntriesByType: (type: string) =>
      type === "navigation"
        ? [{ serverTiming: [{ name: "camberConversation", description: "legacy" }] }]
        : [],
  });
  document.body.innerHTML = '<div id="app"></div>';
  negotiate.mockResolvedValue(undefined);
  await import("./main");
  await vi.waitFor(() => expect(mount).toHaveBeenCalledOnce());
  expect(hostOptions).toHaveBeenCalledWith(expect.objectContaining({ legacyBootstrap: true }));
  expect(mount.mock.calls[0]![1].props).not.toHaveProperty("conversationCapability");
});
