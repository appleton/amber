// @vitest-environment jsdom
import { invoke } from "@tauri-apps/api/core";
import { mount, tick, unmount } from "svelte";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import RemoteServers from "./RemoteServers.svelte";

vi.mock("@tauri-apps/api/core", () => ({ invoke: vi.fn() }));

const saved = { id: "profile", name: "Build Mac", url: "https://build.test:8737" };
let view: ReturnType<typeof mount>;
let dialog: HTMLDialogElement;
const button = (text: string) =>
  [...dialog.querySelectorAll("button")].find((button) => button.textContent?.trim() === text)!;

beforeEach(async () => {
  vi.mocked(invoke).mockReset().mockResolvedValue([saved]);
  HTMLDialogElement.prototype.showModal = function () {
    this.open = true;
  };
  HTMLDialogElement.prototype.close = function () {
    this.open = false;
  };
  view = mount(RemoteServers, { target: document.body, props: { onclose: vi.fn() } });
  dialog = document.querySelector("dialog")!;
  await vi.waitFor(() => expect(button("Open")?.disabled).toBe(false));
});
afterEach(async () => {
  await unmount(view);
});

it("opens a saved profile by native ID", async () => {
  button("Open").click();
  await vi.waitFor(() => expect(dialog.open).toBe(false));
  expect(invoke).toHaveBeenCalledWith("open_remote_server", { id: saved.id });
});

it("forgets the chosen credential and refreshes the list", async () => {
  vi.mocked(invoke).mockResolvedValue([]);
  button("Forget").click();
  await vi.waitFor(() => expect(dialog.textContent).not.toContain(saved.name));
  expect(invoke).toHaveBeenCalledWith("remove_remote_server", { id: saved.id });
});

it("finishes Forget when WebKit releases the closed profile window", async () => {
  vi.useFakeTimers();
  try {
    vi.mocked(invoke)
      .mockClear()
      .mockRejectedValueOnce("runtime error: failed to remove data store")
      .mockResolvedValue([]);
    button("Forget").click();
    await tick();
    expect(button("Open").disabled).toBe(true);
    await vi.advanceTimersByTimeAsync(2000);
    expect(vi.mocked(invoke).mock.calls).toEqual([
      ["remove_remote_server", { id: saved.id }],
      ["remove_remote_server", { id: saved.id }],
      ["list_remote_servers"],
    ]);
    expect(dialog.textContent).not.toContain(saved.name);
  } finally {
    vi.useRealTimers();
  }
});

it.each([
  ["runtime error: failed to remove data store", 5],
  ["Cannot remove device credential from Keychain", 1],
])("leaves the profile available after %s", async (reason, attempts) => {
  vi.useFakeTimers();
  try {
    vi.mocked(invoke).mockClear().mockRejectedValue(reason);
    button("Forget").click();
    await vi.advanceTimersByTimeAsync(2000);
    expect(invoke).toHaveBeenCalledTimes(attempts);
    expect(dialog.querySelector("[role=alert]")?.textContent).toBe(reason);
    expect(button("Forget").disabled).toBe(false);
  } finally {
    vi.useRealTimers();
  }
});

it("keeps enrolment errors in the dialog and never opens a failed profile", async () => {
  for (const [index, value] of [saved.url, saved.name, "fixture-code"].entries()) {
    const input = dialog.querySelectorAll("input")[index]!;
    input.value = value;
    input.dispatchEvent(new Event("input", { bubbles: true }));
  }
  await tick();
  vi.mocked(invoke).mockRejectedValueOnce("Server returned HTTP 401");
  dialog
    .querySelector("form")!
    .dispatchEvent(new Event("submit", { bubbles: true, cancelable: true }));
  await vi.waitFor(() =>
    expect(dialog.querySelector("[role=alert]")?.textContent).toContain("401"),
  );
  expect(invoke).toHaveBeenCalledWith("enroll_remote_server", {
    name: saved.name,
    url: saved.url,
    code: "fixture-code",
    caPem: undefined,
  });
  expect(vi.mocked(invoke).mock.calls.some(([method]) => method === "open_remote_server")).toBe(
    false,
  );
  expect(dialog.open).toBe(true);
});
