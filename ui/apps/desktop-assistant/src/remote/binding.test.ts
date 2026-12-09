import { describe, expect, it } from "vitest";
import { isRemoteWebview } from "./binding";

describe("native webview binding", () => {
  it.each(["main", "changelog", "third-party-licenses"])("keeps %s local", (label) => {
    expect(isRemoteWebview(label)).toBe(false);
  });
  it("identifies the remote webview independently of its document URL", () => {
    expect(isRemoteWebview("remote-04a38d63-c06b-45dd-af4c-beac227751e5-2")).toBe(true);
  });
});
