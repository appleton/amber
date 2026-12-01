import { describe, expect, it } from "vitest";
import { isRemoteWindow } from "./binding";

describe("native window binding", () => {
  it.each(["main", "changelog", "third-party-licenses"])("keeps %s local", (label) => {
    expect(isRemoteWindow(label)).toBe(false);
  });
  it("identifies the remote window independently of its document URL", () => {
    expect(isRemoteWindow("remote-04a38d63-c06b-45dd-af4c-beac227751e5-2")).toBe(true);
  });
});
