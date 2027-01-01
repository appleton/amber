import { camberAcpQuotaRead } from "@camber/helperapi";
import { fireEvent, render, screen, waitFor } from "@testing-library/svelte";
import { get } from "svelte/store";
import { expect, it, vi } from "vitest";
import { appState } from "../../hostAdapter";
import { rpc } from "../../hostRpc";
import {
  closeDesktopQuotaPopover,
  showDesktopQuotaPopover,
  updateDesktopQuotaPopover,
} from "./desktopQuotaPopover";
import QuotaUsageButton from "./QuotaUsageButton.svelte";
import QuotaUsagePane from "./QuotaUsageButton.test.svelte";

vi.mock("@camber/helperapi", () => ({ camberAcpQuotaRead: vi.fn() }));
vi.mock("../../hostRpc", () => ({ rpc: { openExternalURL: vi.fn() } }));
vi.mock("./desktopQuotaPopover", () => ({
  closeDesktopQuotaPopover: vi.fn().mockResolvedValue(undefined),
  showDesktopQuotaPopover: vi.fn(),
  updateDesktopQuotaPopover: vi.fn().mockResolvedValue(undefined),
}));

it("opens the account usage popover on click and shows each bucket", async () => {
  vi.mocked(camberAcpQuotaRead).mockResolvedValue({
    buckets: [
      { label: "5-hour limit", usedPercent: 0 },
      { label: "Weekly · Fable", usedPercent: 57.5 },
      { label: "Monthly limit", usedPercent: 100 },
    ],
  });
  render(QuotaUsageButton, { agentServer: "claude-acp", hasSession: false, turnActive: false });

  const button = screen.getByRole("button", { name: "Account usage" });
  expect(button).toHaveAttribute("aria-expanded", "false");
  expect(screen.queryByRole("progressbar")).toBeNull();

  await fireEvent.click(button);

  expect(await screen.findByRole("progressbar", { name: "5-hour limit" })).toHaveAttribute(
    "aria-valuenow",
    "100",
  );
  expect(button).toHaveAttribute("aria-expanded", "true");
  expect(screen.getByRole("progressbar", { name: "Weekly · Fable" })).toHaveAttribute(
    "aria-valuenow",
    "42.5",
  );
  expect(screen.getByRole("progressbar", { name: "Monthly limit" })).toHaveAttribute(
    "aria-valuetext",
    "0% remaining",
  );
  expect(camberAcpQuotaRead).toHaveBeenCalledWith({ agentServer: "claude-acp" });

  const dialog = screen.getByRole("dialog", { name: "Account usage" });
  await waitFor(() => expect(dialog).toHaveFocus());
  await fireEvent.keyDown(dialog, { key: "Escape" });

  expect(screen.queryByRole("progressbar")).toBeNull();
  expect(button).toHaveAttribute("aria-expanded", "false");
  await waitFor(() => expect(button).toHaveFocus());
});

it("queues a background refresh when a turn ends during the cooldown", async () => {
  vi.useFakeTimers();
  try {
    vi.mocked(camberAcpQuotaRead).mockClear().mockResolvedValue({ buckets: [] });
    const view = render(QuotaUsageButton, {
      agentServer: "codex-acp",
      hasSession: true,
      turnActive: false,
    });
    await vi.advanceTimersByTimeAsync(0);
    await view.rerender({ turnActive: true });
    await view.rerender({ turnActive: false });

    expect(camberAcpQuotaRead).toHaveBeenCalledTimes(1);
    await vi.advanceTimersByTimeAsync(10_000);
    expect(camberAcpQuotaRead).toHaveBeenCalledTimes(2);
  } finally {
    vi.useRealTimers();
  }
});

function enableNativePopover() {
  const initialState = get(appState);
  appState.set({
    ...initialState,
    environment: {
      ...initialState.environment,
      assistantHost: "desktop",
      operatingSystem: "darwin",
    },
  });
  return () => appState.set(initialState);
}

it("opens natively before a quota read completes and updates the open popover", async () => {
  const restoreEnvironment = enableNativePopover();
  try {
    vi.mocked(rpc.openExternalURL).mockClear();
    const usage = {
      buckets: [{ label: "Weekly limit", usedPercent: 25 }],
      availableResets: 4,
    };
    let completeRead!: (value: typeof usage) => void;
    vi.mocked(camberAcpQuotaRead).mockReturnValueOnce(
      new Promise((resolve) => {
        completeRead = resolve;
      }),
    );
    let closePopover!: (selected: boolean) => void;
    vi.mocked(showDesktopQuotaPopover).mockReturnValueOnce(
      new Promise((resolve) => {
        closePopover = resolve;
      }),
    );
    const view = render(QuotaUsageButton, {
      agentServer: "codex-acp",
      hasSession: false,
      turnActive: false,
    });
    const button = screen.getByRole("button", { name: "Account usage" });
    await fireEvent.click(button);

    const [request] = vi.mocked(showDesktopQuotaPopover).mock.lastCall!;
    expect(request.content).toEqual({
      buckets: [],
      message: "Loading usage…",
      usageLinkLabel: "Manage usage",
    });
    expect(button).toHaveAttribute("aria-expanded", "true");
    expect(updateDesktopQuotaPopover).not.toHaveBeenCalled();

    completeRead(usage);
    await waitFor(() =>
      expect(updateDesktopQuotaPopover).toHaveBeenCalledExactlyOnceWith(
        request.id,
        {
          buckets: [{ label: "Weekly limit", remainingPercent: 75, valueLabel: "75% remaining" }],
          message: undefined,
          usageLinkLabel: "4 resets available",
        },
        rpc,
      ),
    );
    expect(showDesktopQuotaPopover).toHaveBeenCalledTimes(1);
    expect(rpc.openExternalURL).not.toHaveBeenCalled();

    closePopover(true);
    await waitFor(() => expect(button).toHaveAttribute("aria-expanded", "false"));
    expect(rpc.openExternalURL).toHaveBeenCalledExactlyOnceWith(
      "https://chatgpt.com/settings/usage?tab=overview",
    );
    expect(screen.queryByRole("dialog")).toBeNull();
    view.unmount();
  } finally {
    restoreEnvironment();
  }
});

it("retries native presentation after dismissing an HTML fallback", async () => {
  const restoreEnvironment = enableNativePopover();
  try {
    vi.mocked(camberAcpQuotaRead).mockResolvedValue({ buckets: [] });
    const show = vi.mocked(showDesktopQuotaPopover).mockClear();
    show.mockRejectedValueOnce(new Error("The anchor moved")).mockResolvedValueOnce(false);
    render(QuotaUsageButton, { agentServer: "codex-acp", hasSession: false, turnActive: false });

    await fireEvent.click(screen.getByRole("button", { name: "Account usage" }));
    const dialog = await screen.findByRole("dialog", { name: "Account usage" });
    await waitFor(() => expect(dialog).toHaveFocus());
    await fireEvent.keyDown(dialog, { key: "Escape" });

    const button = screen.getByRole("button", { name: "Account usage" });
    await waitFor(() => expect(button).toHaveFocus());
    expect(screen.queryByRole("dialog")).toBeNull();
    await fireEvent.click(button);
    expect(show).toHaveBeenCalledTimes(2);
    expect(screen.queryByRole("dialog")).toBeNull();
  } finally {
    restoreEnvironment();
  }
});

it("closes a pending native popover when its usage button is removed", async () => {
  const restoreEnvironment = enableNativePopover();
  try {
    vi.mocked(camberAcpQuotaRead).mockResolvedValue({ buckets: [] });
    vi.mocked(rpc.openExternalURL).mockClear();
    const close = vi.mocked(closeDesktopQuotaPopover).mockClear();
    let finish!: (selected: boolean) => void;
    const show = vi.mocked(showDesktopQuotaPopover).mockReturnValueOnce(
      new Promise((resolve) => {
        finish = resolve;
      }),
    );
    const view = render(QuotaUsageButton, {
      agentServer: "codex-acp",
      hasSession: false,
      turnActive: false,
    });
    await fireEvent.click(screen.getByRole("button", { name: "Account usage" }));
    const [request] = show.mock.lastCall!;
    view.unmount();
    expect(close).toHaveBeenCalledExactlyOnceWith(request.id, rpc);

    finish(true);
    await Promise.resolve();
    expect(rpc.openExternalURL).not.toHaveBeenCalled();
  } finally {
    restoreEnvironment();
  }
});

it.each([
  ["codex-acp", "https://chatgpt.com/settings/usage?tab=overview", 4, "4 resets available"],
  ["claude-acp", "https://claude.ai/settings/usage", 1, "1 reset available"],
  ["codex-acp", "https://chatgpt.com/settings/usage?tab=overview", 0, "Manage usage"],
  ["codex-acp", "https://chatgpt.com/settings/usage?tab=overview", undefined, "Manage usage"],
  ["claude-acp", "https://claude.ai/settings/usage", undefined, "Manage usage"],
])(
  "opens %s usage settings (%s) for reset count %s via %s",
  async (agentServer, url, availableResets, name) => {
    vi.mocked(rpc.openExternalURL).mockClear();
    vi.mocked(camberAcpQuotaRead).mockResolvedValue({
      buckets: [{ label: "5-hour limit", usedPercent: 10 }],
      availableResets,
    });
    render(QuotaUsageButton, { agentServer, hasSession: false, turnActive: false });

    await fireEvent.click(screen.getByRole("button", { name: "Account usage" }));
    await screen.findByRole("progressbar", { name: "5-hour limit" });
    const usageRow = screen.getByRole("button", { name });
    expect(screen.getByRole("separator")).toBeInTheDocument();

    await fireEvent.click(usageRow);
    expect(rpc.openExternalURL).toHaveBeenCalledExactlyOnceWith(url);
    expect(screen.queryByRole("dialog")).toBeNull();
  },
);

it("loads a new draft and a switched provider without opening usage", async () => {
  vi.mocked(camberAcpQuotaRead).mockClear().mockResolvedValue({ buckets: [] });
  const view = render(QuotaUsageButton, {
    agentServer: "codex-acp",
    hasSession: false,
    turnActive: false,
  });
  await waitFor(() =>
    expect(camberAcpQuotaRead).toHaveBeenCalledExactlyOnceWith({ agentServer: "codex-acp" }),
  );
  await view.rerender({ agentServer: "claude-acp" });
  await waitFor(() =>
    expect(camberAcpQuotaRead).toHaveBeenLastCalledWith({ agentServer: "claude-acp" }),
  );
  expect(screen.queryByRole("dialog")).toBeNull();
});

it("shows a spinner until the first response arrives", async () => {
  let finish!: (value: { buckets: { label: string; usedPercent: number }[] }) => void;
  vi.mocked(camberAcpQuotaRead).mockReturnValueOnce(
    new Promise((resolve) => {
      finish = resolve;
    }),
  );
  render(QuotaUsageButton, { agentServer: "codex-acp", hasSession: false, turnActive: false });
  expect(screen.getByRole("status", { name: "Loading usage" })).toBeInTheDocument();
  finish({ buckets: [{ label: "Weekly", usedPercent: 100 }] });
  await waitFor(() => expect(screen.queryByRole("status", { name: "Loading usage" })).toBeNull());
});

it("shows an unavailable tooltip when the initial read fails", async () => {
  vi.mocked(camberAcpQuotaRead).mockRejectedValueOnce(new Error("offline"));
  render(QuotaUsageButton, { agentServer: "codex-acp", hasSession: false, turnActive: false });
  expect(await screen.findByTitle("Usage unavailable")).toBeInTheDocument();
  expect(screen.queryByRole("status", { name: "Loading usage" })).toBeNull();
});

it("shares the cooldown across tab selection and window focus without polling", async () => {
  vi.useFakeTimers();
  try {
    vi.mocked(camberAcpQuotaRead).mockClear().mockResolvedValue({ buckets: [] });
    const view = render(QuotaUsagePane, { visible: false });
    await vi.advanceTimersByTimeAsync(0);
    expect(camberAcpQuotaRead).not.toHaveBeenCalled();
    await view.rerender({ visible: true });
    await vi.advanceTimersByTimeAsync(0);
    expect(camberAcpQuotaRead).toHaveBeenCalledTimes(1);
    await vi.advanceTimersByTimeAsync(3_600_000);
    expect(camberAcpQuotaRead).toHaveBeenCalledTimes(1);
    await fireEvent.focus(window);
    await vi.advanceTimersByTimeAsync(0);
    expect(camberAcpQuotaRead).toHaveBeenCalledTimes(2);
    await fireEvent.focus(window);
    expect(camberAcpQuotaRead).toHaveBeenCalledTimes(2);
    await view.rerender({ visible: false });
    await view.rerender({ visible: true });
    await vi.advanceTimersByTimeAsync(9_999);
    expect(camberAcpQuotaRead).toHaveBeenCalledTimes(2);
    await vi.advanceTimersByTimeAsync(1);
    expect(camberAcpQuotaRead).toHaveBeenCalledTimes(3);
    await view.rerender({ visible: false });
    await vi.advanceTimersByTimeAsync(10_000);
    await fireEvent.focus(window);
    expect(camberAcpQuotaRead).toHaveBeenCalledTimes(3);
    await view.rerender({ visible: true });
    await vi.advanceTimersByTimeAsync(0);
    expect(camberAcpQuotaRead).toHaveBeenCalledTimes(4);
    view.unmount();
  } finally {
    vi.useRealTimers();
  }
});

it("opens cached usage immediately and keeps it with an update time if refresh fails", async () => {
  vi.useFakeTimers();
  try {
    const read = vi.mocked(camberAcpQuotaRead).mockClear();
    read.mockResolvedValueOnce({
      buckets: [{ label: "Weekly", usedPercent: 25 }],
      availableResets: 2,
    });
    let fail!: (error: Error) => void;
    read.mockReturnValueOnce(
      new Promise((_, reject) => {
        fail = reject;
      }),
    );
    const view = render(QuotaUsageButton, {
      agentServer: "codex-acp",
      hasSession: false,
      turnActive: false,
    });
    await vi.advanceTimersByTimeAsync(0);
    await vi.advanceTimersByTimeAsync(10_000);
    await fireEvent.click(screen.getByRole("button", { name: "Account usage" }));
    expect(screen.queryByRole("status", { name: "Loading usage" })).toBeNull();
    expect(screen.getByRole("dialog", { name: "Account usage" })).toBeInTheDocument();
    expect(screen.getByRole("progressbar", { name: "Weekly" })).toHaveAttribute(
      "aria-valuenow",
      "75",
    );
    fail(new Error("offline"));
    await vi.advanceTimersByTimeAsync(0);
    expect(screen.getByRole("progressbar", { name: "Weekly" })).toHaveAttribute(
      "aria-valuenow",
      "75",
    );
    expect(screen.getByRole("status")).toHaveTextContent("Couldn’t refresh usage. Updated");
    expect(screen.getByRole("button", { name: "2 resets available" })).toBeInTheDocument();
    view.unmount();
  } finally {
    vi.useRealTimers();
  }
});

it("refreshes on becoming visible without reading in a hidden window", async () => {
  vi.useFakeTimers();
  const visibility = vi.spyOn(document, "visibilityState", "get").mockReturnValue("hidden");
  try {
    vi.mocked(camberAcpQuotaRead).mockClear().mockResolvedValue({ buckets: [] });
    const view = render(QuotaUsagePane);
    await vi.advanceTimersByTimeAsync(0);
    await fireEvent.focus(window);
    expect(camberAcpQuotaRead).not.toHaveBeenCalled();
    visibility.mockReturnValue("visible");
    await fireEvent(document, new Event("visibilitychange"));
    await vi.advanceTimersByTimeAsync(0);
    expect(camberAcpQuotaRead).toHaveBeenCalledTimes(1);
    await vi.advanceTimersByTimeAsync(10_000);
    await fireEvent(document, new Event("visibilitychange"));
    await vi.advanceTimersByTimeAsync(0);
    expect(camberAcpQuotaRead).toHaveBeenCalledTimes(2);
    view.unmount();
  } finally {
    visibility.mockRestore();
    vi.useRealTimers();
  }
});
