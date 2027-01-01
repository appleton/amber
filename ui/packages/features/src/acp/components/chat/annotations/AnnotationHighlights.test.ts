import { expect, it } from "vitest";
import { readSelection } from "./AnnotationHighlights";

it("rejects controls and cross-message selections", () => {
  const root = document.createElement("div");
  root.innerHTML =
    "<div data-agent-message><p data-annotatable>one<button>copy</button>two</p></div><div data-user-message><p data-annotatable>three</p></div>";
  document.body.append(root);
  const p = root.querySelector("p")!;
  const selection = document.getSelection()!;
  try {
    selection.setBaseAndExtent(p.firstChild!, 0, p.firstChild!, 3);
    expect(readSelection(root)?.annotation.highlightedText).toBe("one");
    selection.setBaseAndExtent(p.firstChild!, 0, p.lastChild!, 3);
    expect(readSelection(root)).toBeUndefined();
    selection.setBaseAndExtent(p.lastChild!, 0, root.lastElementChild!.firstChild!.firstChild!, 3);
    expect(readSelection(root)).toBeUndefined();
  } finally {
    selection.removeAllRanges();
    root.remove();
  }
});
