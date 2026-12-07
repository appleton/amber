import { describe, expect, it } from "vitest";
import { neovimHistoryAction, neovimKey } from "./desktopNeovim";

describe("Neovim keyboard input", () => {
  it.each(["#", "[", "]", "|", "{", "}", "@", "é", "<"])(
    "sends Option-produced %s as text on macOS",
    (key) => {
      const event = new KeyboardEvent("keydown", { key, altKey: true });
      expect(neovimKey(event, true)).toBe(key === "<" ? "<LT>" : key);
    },
  );

  it("preserves non-text Meta chords and lets dead keys compose", () => {
    expect(neovimKey(new KeyboardEvent("keydown", { key: "ArrowLeft", altKey: true }), true)).toBe(
      "<M-Left>",
    );
    expect(neovimKey(new KeyboardEvent("keydown", { key: "x", altKey: true }), false)).toBe(
      "<M-x>",
    );
    expect(
      neovimKey(new KeyboardEvent("keydown", { key: "Dead", altKey: true }), true),
    ).toBeUndefined();
  });

  it("routes macOS undo and redo to commands outside the input stream", () => {
    const undo = new KeyboardEvent("keydown", { key: "z", metaKey: true });
    const redo = new KeyboardEvent("keydown", { key: "Z", metaKey: true, shiftKey: true });
    expect(neovimHistoryAction(undo)).toBe("undo");
    expect(neovimHistoryAction(redo)).toBe("redo");
    expect(neovimKey(undo, true)).toBeUndefined();
    expect(neovimKey(redo, true)).toBeUndefined();
  });
});
