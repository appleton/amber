import { render, waitFor } from "@testing-library/svelte";
import { get } from "svelte/store";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { appState } from "../../hostAdapter";
import SystemSymbol from "./SystemSymbol.svelte";
import { _resetSystemSymbolDataUriCacheForTests, systemSymbolDataUri } from "./systemSymbolDataUri";

const rpc = vi.hoisted(() => ({ systemSymbolDataUri: vi.fn() }));
vi.mock("../../hostRpc", () => ({ rpc }));

const GLOBE = "data:image/png;base64,Z2xvYmU=";

describe("SF Symbols", () => {
  const initialState = get(appState);

  function setHost(assistantHost: string) {
    appState.update((state) => ({
      ...state,
      environment: { ...state.environment, assistantHost },
    }));
  }

  beforeEach(() => {
    _resetSystemSymbolDataUriCacheForTests();
    rpc.systemSymbolDataUri.mockReset().mockResolvedValue(GLOBE);
    setHost("desktop");
  });
  afterEach(() => {
    appState.set(initialState);
  });

  it("asks the desktop host once per symbol", async () => {
    expect(await systemSymbolDataUri("globe")).toBe(GLOBE);
    expect(await systemSymbolDataUri("globe")).toBe(GLOBE);
    expect(rpc.systemSymbolDataUri).toHaveBeenCalledTimes(1);
    expect(rpc.systemSymbolDataUri).toHaveBeenCalledWith("globe");
  });

  it("never asks non-desktop hosts", async () => {
    setHost("vscode");
    expect(await systemSymbolDataUri("globe")).toBeUndefined();
    expect(rpc.systemSymbolDataUri).not.toHaveBeenCalled();
  });

  it("retries a symbol after the host fails", async () => {
    rpc.systemSymbolDataUri.mockRejectedValueOnce(new Error("unavailable"));
    expect(await systemSymbolDataUri("globe")).toBeUndefined();
    expect(await systemSymbolDataUri("globe")).toBe(GLOBE);
    expect(rpc.systemSymbolDataUri).toHaveBeenCalledTimes(2);
  });

  it("swaps the fallback icon for the rendered symbol", async () => {
    const { container } = render(SystemSymbol, { name: "globe", fallback: "globe" });
    await waitFor(() => expect(container.querySelector("[data-symbol=globe]")).not.toBeNull());
    expect(container.querySelector("svg")).toBeNull();
  });

  it("keeps the fallback icon when the OS has no such symbol", async () => {
    rpc.systemSymbolDataUri.mockResolvedValue(null);
    const { container } = render(SystemSymbol, { name: "not.a.symbol", fallback: "globe" });
    await waitFor(() => expect(rpc.systemSymbolDataUri).toHaveBeenCalled());
    expect(container.querySelector("svg")).not.toBeNull();
    expect(container.querySelector("[data-symbol]")).toBeNull();
  });
});
