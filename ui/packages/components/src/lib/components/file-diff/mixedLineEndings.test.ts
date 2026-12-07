import { TextDocument } from "@pierre/diffs/edit";
import { expect, it } from "vitest";
import { MixedLineEndings } from "./mixedLineEndings.js";

it("preserves mixed line endings through edits, undo, redo, and a new edit after undo", () => {
  const original = "first\r\nsecond\nthird\r\n";
  const document = new TextDocument("file:///mixed.txt", original);
  const endings = MixedLineEndings.create(original, document.version);
  function text(change: ReturnType<typeof document.applyEdits>) {
    if (!change || !endings) throw new Error("Expected a document change with mixed line endings");
    return endings.restore(document.getText(), change.changes, document);
  }
  function replace(line: number, column: number, newText: string) {
    const position = { line, character: column };
    return document.applyEdits(
      [{ range: { start: position, end: position }, newText }],
      true,
      undefined,
      undefined,
      true,
    );
  }

  expect(text(replace(0, 0, "!"))).toBe("!first\r\nsecond\nthird\r\n");
  expect(text(document.undo()?.[0])).toBe(original);
  expect(text(document.redo()?.[0])).toBe("!first\r\nsecond\nthird\r\n");

  const start = { line: 1, character: 6 };
  const end = { line: 2, character: 0 };
  expect(text(document.applyEdits([{ range: { start, end }, newText: "" }]))).toBe(
    "!first\r\nsecondthird\r\n",
  );
  expect(text(document.undo()?.[0])).toBe("!first\r\nsecond\nthird\r\n");
  expect(text(replace(1, 0, "inserted\n"))).toBe("!first\r\ninserted\r\nsecond\nthird\r\n");
});
