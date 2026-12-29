import { expect, it, vi } from "vitest";
import { removeStoredItem, storedItem } from "./index.js";

it("reads legacy preferences and gives an explicit Amber value priority", () => {
  const values = new Map([["camber.desktop.sidebarWidth", "240"]]);
  const storage = { getItem: (key: string) => values.get(key) ?? null };
  expect(storedItem(storage, "amber.desktop.sidebarWidth")).toBe("240");
  values.set("amber.desktop.sidebarWidth", "0");
  expect(storedItem(storage, "amber.desktop.sidebarWidth")).toBe("0");
  values.set("amber.desktop.sidebarWidth", "");
  expect(storedItem(storage, "amber.desktop.sidebarWidth")).toBe("");
});

it("supports hosts without browser storage", () => {
  expect(storedItem(undefined, "amber.desktop.sidebarWidth")).toBeNull();
  expect(() => removeStoredItem(undefined, "amber.desktop.sidebarWidth")).not.toThrow();
});

it("clears both spellings on sign-out", () => {
  const storage = { removeItem: vi.fn() };
  removeStoredItem(storage, "amber-remote-device-token");
  expect(storage.removeItem.mock.calls).toEqual([
    ["amber-remote-device-token"],
    ["camber-remote-device-token"],
  ]);
});
