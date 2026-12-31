import { beforeEach, expect, it } from "vitest";
import { loadMobileSettings, saveMobileSettings } from "./settings";

beforeEach(() => window.localStorage.clear());

it("keeps the phone theme from the old identity until a new preference is saved", () => {
  window.localStorage.setItem("camber.mobile.settings.v1", '{"theme":"dark"}');
  expect(loadMobileSettings()).toEqual({ theme: "dark" });
  saveMobileSettings({ theme: "light" });
  expect(loadMobileSettings()).toEqual({ theme: "light" });
  expect(window.localStorage.getItem("amber.mobile.settings.v1")).toBe('{"theme":"light"}');
  expect(window.localStorage.getItem("camber.mobile.settings.v1")).toBe('{"theme":"dark"}');
});
