import type { FileEditorSelection } from "@camber/components/file-diff";
import type { NeovimPosition, NeovimSnapshot } from "@camber/helperapi/schemas";

const specialKeys: Record<string, string> = {
  Backspace: "BS",
  Delete: "Del",
  Enter: "CR",
  Escape: "Esc",
  Tab: "Tab",
  ArrowLeft: "Left",
  ArrowRight: "Right",
  ArrowUp: "Up",
  ArrowDown: "Down",
  Home: "Home",
  End: "End",
  PageUp: "PageUp",
  PageDown: "PageDown",
  Insert: "Insert",
};

export function neovimHistoryAction(event: KeyboardEvent): "undo" | "redo" | undefined {
  if (event.metaKey && !event.altKey && !event.ctrlKey && event.key.toLowerCase() === "z") {
    return event.shiftKey ? "redo" : "undo";
  }
}

export function neovimKey(
  event: KeyboardEvent,
  mac = navigator.platform.startsWith("Mac"),
): string | undefined {
  if (event.isComposing || event.key === "Process" || event.getModifierState("AltGraph")) return;
  if (event.metaKey) return;
  const special =
    specialKeys[event.key] ?? (/^F(?:[1-9]|1[0-2])$/.test(event.key) ? event.key : undefined);
  if (!special && [...event.key].length !== 1) return;
  // On macOS Option is a text modifier for printable keys, including common
  // code characters on non-US layouts. Preserve Meta on non-text keys.
  if (!special && !event.ctrlKey && (!event.altKey || mac)) {
    return event.key === "<" ? "<LT>" : event.key;
  }
  const modifiers = [
    event.ctrlKey && "C",
    event.altKey && "M",
    event.shiftKey && (special || event.ctrlKey || event.altKey) && "S",
  ].filter(Boolean);
  const key = special ?? (event.key === " " ? "Space" : event.key);
  return `<${[...modifiers, key].join("-")}>`;
}

const utf8 = new TextEncoder();

export function cursorToNeovim(lines: string[], line: number, character: number): NeovimPosition {
  const text = lines[line] ?? "";
  const prefix = text.slice(0, character);
  return {
    line: line + 1,
    byte: utf8.encode(line === 0 ? prefix.replace(/^\uFEFF/, "") : prefix).length,
  };
}

export function neovimSelections(lines: string[], state: NeovimSnapshot): FileEditorSelection[] {
  const point = (position: NeovimPosition) => {
    const line = position.line - 1;
    let text = lines[line] ?? "";
    const bom = line === 0 && text.startsWith("\uFEFF") ? 1 : 0;
    text = text.slice(bom);
    let bytes = 0;
    let character = bom;
    for (const value of text) {
      if (bytes >= position.byte) break;
      bytes += utf8.encode(value).length;
      character += value.length;
    }
    return { line, character };
  };
  const head = point(state.cursor);
  if (!state.anchor) return [{ start: head, end: head, direction: "none" }];
  const anchor = point(state.anchor);
  const backward =
    head.line < anchor.line || (head.line === anchor.line && head.character < anchor.character);
  const direction = backward ? "backward" : "forward";
  const first = backward ? head : anchor;
  const last = backward ? anchor : head;

  if (state.mode === "V") {
    return [
      {
        start: { line: first.line, character: 0 },
        end:
          last.line + 1 < lines.length
            ? { line: last.line + 1, character: 0 }
            : { line: last.line, character: lines[last.line]?.length ?? 0 },
        direction,
      },
    ];
  }

  const nextCharacter = (line: number, character: number) => {
    const code = lines[line]?.codePointAt(character);
    return code === undefined ? character : character + (code > 0xffff ? 2 : 1);
  };
  if (state.mode === "\x16") {
    const left = Math.min(anchor.character, head.character);
    const right = Math.max(anchor.character, head.character);
    return Array.from({ length: last.line - first.line + 1 }, (_, index) => {
      const line = first.line + index;
      const length = lines[line]?.length ?? 0;
      return {
        start: { line, character: Math.min(left, length) },
        end: { line, character: nextCharacter(line, Math.min(right, length)) },
        direction,
      };
    });
  }
  return [
    {
      start: first,
      end: { line: last.line, character: nextCharacter(last.line, last.character) },
      direction,
    },
  ];
}
