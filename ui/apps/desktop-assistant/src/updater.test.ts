import { get } from "svelte/store";
import { afterEach, describe, expect, it, vi } from "vitest";
import { checkDesktopUpdate, downloadDesktopUpdate } from "./rpc/host";
import { checkForUpdate, downloadAvailableUpdate, updaterStatus } from "./updater";

vi.mock("./rpc/host", () => ({
  checkDesktopUpdate: vi.fn(),
  downloadDesktopUpdate: vi.fn(),
}));

afterEach(() => {
  updaterStatus.set({ kind: "idle" });
  vi.resetAllMocks();
  vi.unstubAllEnvs();
});

describe("desktop update downloads", () => {
  it("offers a release without downloading it until requested", async () => {
    vi.stubEnv("DEV", false);
    vi.mocked(checkDesktopUpdate).mockResolvedValue({
      version: "2.0.0",
      notes: "Release notes",
      downloaded: false,
    });
    vi.mocked(downloadDesktopUpdate).mockResolvedValue("downloaded");

    await checkForUpdate();

    expect(get(updaterStatus)).toMatchObject({ kind: "available", version: "2.0.0" });
    expect(downloadDesktopUpdate).not.toHaveBeenCalled();

    await downloadAvailableUpdate();

    expect(downloadDesktopUpdate).toHaveBeenCalledExactlyOnceWith("2.0.0");
    expect(get(updaterStatus)).toMatchObject({
      kind: "downloaded",
      version: "2.0.0",
      notes: "Release notes",
    });
  });

  it("shows a verified cached download as ready to restart", async () => {
    vi.mocked(checkDesktopUpdate).mockResolvedValue({ version: "2.0.0", downloaded: true });

    await checkForUpdate();

    expect(get(updaterStatus)).toMatchObject({ kind: "downloaded", version: "2.0.0" });
    expect(downloadDesktopUpdate).not.toHaveBeenCalled();
  });

  it("checks the new offer when the requested release is invalidated", async () => {
    vi.stubEnv("DEV", false);
    updaterStatus.set({ kind: "available", version: "2.0.0" });
    vi.mocked(downloadDesktopUpdate).mockResolvedValue("offerChanged");
    vi.mocked(checkDesktopUpdate).mockResolvedValue({ version: "2.1.0", downloaded: false });

    await downloadAvailableUpdate();

    expect(get(updaterStatus)).toMatchObject({ kind: "available", version: "2.1.0" });
    expect(downloadDesktopUpdate).toHaveBeenCalledExactlyOnceWith("2.0.0");
  });

  it("keeps the offer available for retry after a failed download", async () => {
    vi.stubEnv("DEV", false);
    const offer = { kind: "available", version: "2.0.0" } as const;
    updaterStatus.set(offer);
    vi.mocked(downloadDesktopUpdate).mockRejectedValue(new Error("network unavailable"));

    await expect(downloadAvailableUpdate()).rejects.toThrow("network unavailable");

    expect(get(updaterStatus)).toEqual(offer);
  });
});
