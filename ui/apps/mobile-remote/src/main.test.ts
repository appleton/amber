import { afterEach, expect, it, vi } from "vitest";

const { mount, negotiate, panel } = vi.hoisted(() => ({
  mount: vi.fn(),
  negotiate: vi.fn(),
  panel: vi.fn(),
}));
vi.mock("svelte", () => ({ mount }));
vi.mock("@camber/assistant", () => ({ init: vi.fn(), MobilePanel: panel }));
vi.mock("@camber/features/acp", () => ({ appState: { update: vi.fn() } }));
vi.mock("@camber/remote-client", () => ({
  adoptHandoffDeviceToken: vi.fn(),
  RemoteHost: class {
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

const capability = {
  protocolVersion: 2,
  mode: "owned",
  storeId: "b92732e4-c1af-43b3-9ac8-8eb84fe399ab",
};
it.each([true, false])("mounts one paired panel after negotiation (online %s)", async (online) => {
  vi.resetModules();
  vi.stubGlobal("fetch", async () => {
    if (!online) throw new Error("Offline");
    return Response.json({ deviceId: "phone" });
  });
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
  expect(props.conversationCapability).toEqual(capability);
});
