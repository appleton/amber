import { camberAcpQuotaRead } from "@camber/helperapi";
import { get } from "svelte/store";
import { afterEach, expect, it, vi } from "vitest";
import { createAccountQuota, getAccountQuota } from "./accountQuota";

vi.mock("@camber/helperapi", () => ({ camberAcpQuotaRead: vi.fn() }));

afterEach(() => vi.useRealTimers());

it("shares an in-flight quota read and the result across subscribers", async () => {
  vi.useFakeTimers();
  vi.mocked(camberAcpQuotaRead).mockResolvedValue({ buckets: [], availableResets: 2 });
  const pool = { ensureReady: vi.fn().mockResolvedValue(undefined) };
  const firstQuota = getAccountQuota("codex-acp", pool);
  const secondQuota = getAccountQuota("codex-acp", pool);
  const first = vi.fn();
  const second = vi.fn();
  const unsubscribeFirst = firstQuota.subscribe(first);
  const unsubscribeSecond = secondQuota.subscribe(second);

  firstQuota.refresh();
  secondQuota.refresh();
  await vi.advanceTimersByTimeAsync(0);
  secondQuota.refresh();

  expect(camberAcpQuotaRead).toHaveBeenCalledExactlyOnceWith({ agentServer: "codex-acp" });
  expect(pool.ensureReady).toHaveBeenCalledExactlyOnceWith("codex-acp");
  const result = {
    buckets: [],
    availableResets: 2,
    updatedAt: Date.now(),
    loading: false,
    unavailable: false,
  };
  expect(first).toHaveBeenLastCalledWith(result);
  expect(second).toHaveBeenLastCalledWith(result);
  unsubscribeFirst();
  unsubscribeSecond();
});

it.each(["while reading", "during cooldown"])(
  "coalesces requests received %s into one follow-up",
  async (timing) => {
    vi.useFakeTimers();
    const read = vi
      .fn()
      .mockResolvedValueOnce({ buckets: [], availableResets: 2 })
      .mockResolvedValueOnce({ buckets: [], availableResets: 1 });
    const quota = createAccountQuota(read);

    quota.refresh();
    if (timing === "during cooldown") await vi.advanceTimersByTimeAsync(0);
    quota.refresh();
    quota.refresh();

    await vi.advanceTimersByTimeAsync(9_999);
    expect(read).toHaveBeenCalledTimes(1);
    await vi.advanceTimersByTimeAsync(1);
    expect(read).toHaveBeenCalledTimes(2);
    expect(get(quota).availableResets).toBe(1);
    await vi.advanceTimersByTimeAsync(30_000);
    expect(read).toHaveBeenCalledTimes(2);
  },
);

it("reads quota once per owned host through its ready handle", async () => {
  vi.useFakeTimers();
  vi.mocked(camberAcpQuotaRead).mockClear().mockResolvedValue({ buckets: [], availableResets: 1 });
  const host = { ensureReady: vi.fn(async () => {}) };
  const shared = getAccountQuota("codex-acp", host);
  expect(getAccountQuota("codex-acp", host)).toBe(shared);
  const other = getAccountQuota("codex-acp", { ...host });
  expect(other).not.toBe(shared);
  shared.refresh();
  await vi.advanceTimersByTimeAsync(0);
  expect(host.ensureReady).toHaveBeenCalledExactlyOnceWith("codex-acp");
  expect(camberAcpQuotaRead).toHaveBeenCalledExactlyOnceWith({ agentServer: "codex-acp" });
  expect(get(shared).availableResets).toBe(1);
});

it("retains the last good response and its update time on failure", async () => {
  vi.useFakeTimers();
  const response = { buckets: [{ label: "Weekly", usedPercent: 40 }], availableResets: 2 };
  const read = vi.fn().mockResolvedValueOnce(response).mockRejectedValue(new Error("offline"));
  const quota = createAccountQuota(read);
  quota.refresh();
  await vi.advanceTimersByTimeAsync(0);
  const updatedAt = get(quota).updatedAt;
  await vi.advanceTimersByTimeAsync(10_000);
  quota.refresh();
  await vi.advanceTimersByTimeAsync(0);
  expect(get(quota)).toEqual({ ...response, updatedAt, loading: false, unavailable: true });
});

it("does not refresh idle quota when a provider reset passes", async () => {
  vi.useFakeTimers();
  const resetsAt = new Date(Date.now() + 20_000).toISOString();
  const read = vi.fn().mockResolvedValue({
    buckets: [{ label: "Limit", usedPercent: 50, resetsAt }],
  });
  const quota = createAccountQuota(read);
  const unsubscribe = quota.subscribe(() => {});
  quota.refresh();
  await vi.advanceTimersByTimeAsync(60_000);
  expect(read).toHaveBeenCalledTimes(1);
  unsubscribe();
});
