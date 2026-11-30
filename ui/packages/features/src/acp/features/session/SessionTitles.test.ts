import { describe, expect, it } from "vitest";
import { parseInlineSessionTitle } from "./SessionTitles";

describe("parseInlineSessionTitle", () => {
  it("waits for a complete first line", () => {
    expect(parseInlineSessionTitle("title: Greeting")).toBeNull();
  });

  it("accepts a title-only message when finalized", () => {
    expect(parseInlineSessionTitle("title: Greeting", { final: true })).toEqual({
      title: "Greeting",
      message: "",
    });
  });

  it("does not consume title-like text after the first line", () => {
    expect(parseInlineSessionTitle("Here is an example:\ntitle: Greeting")).toBeNull();
  });
});
