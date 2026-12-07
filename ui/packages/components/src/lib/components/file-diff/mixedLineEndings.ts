import type { EditorChange, TextDocument } from "@pierre/diffs/edit";

const lineBreak = /\r\n|\r|\n/g;
const endings = ["\n", "\r\n", "\r"];

// Pierre stores LF internally and serializes with one preferred ending. Track the
// original separators alongside its edit history only for mixed-ending files.
export class MixedLineEndings {
  private readonly versions = new Map<number, Uint8Array>();
  private previousRedo?: object;

  private constructor(
    private current: Uint8Array,
    version: number,
  ) {
    this.versions.set(version, current);
  }

  static create(contents: string, version: number): MixedLineEndings | undefined {
    const breaks = contents.match(lineBreak) ?? [];
    if (!breaks.some((ending) => ending !== breaks[0])) return;
    return new MixedLineEndings(
      Uint8Array.from(breaks, (ending) => endings.indexOf(ending)),
      version,
    );
  }

  restore(
    contents: string,
    changes: EditorChange[],
    document: Pick<TextDocument, "version" | "history" | "eol">,
  ): string {
    const { version, history } = document;
    const redo = history.redoStack.at(-1);
    const undone = redo?.versionBefore === version;
    const redone =
      this.previousRedo !== undefined && history.undoStack.at(-1) === this.previousRedo;
    const retained = undone || redone ? this.versions.get(version) : undefined;
    this.current = retained ?? this.applyChanges(changes, endings.indexOf(document.eol));
    this.previousRedo = redo;
    this.versions.set(version, this.current);
    const keep = new Set([version]);
    for (const entry of [...history.undoStack, ...history.redoStack]) {
      keep.add(entry.versionBefore);
      keep.add(entry.versionAfter);
    }
    for (const previous of this.versions.keys()) {
      if (!keep.has(previous)) this.versions.delete(previous);
    }

    let index = 0;
    return contents.replace(lineBreak, (ending) => endings[this.current[index++]] ?? ending);
  }

  private applyChanges(changes: EditorChange[], preferred: number): Uint8Array {
    const edits = changes.flatMap(({ range, text }) => {
      const start = range.start.line;
      const end = range.end.line;
      const inserted = text.match(lineBreak)?.length ?? 0;
      return start === end && inserted === 0 ? [] : [{ start, end, inserted }];
    });
    if (edits.length === 0) return this.current;
    const length = edits.reduce(
      (total, { start, end, inserted }) => total + inserted - (end - start),
      this.current.length,
    );
    const updated = new Uint8Array(length).fill(preferred);
    let before = 0;
    let after = 0;
    for (const { start, end, inserted } of edits) {
      const preserved = Math.min(inserted, end - start);
      updated.set(this.current.subarray(before, start + preserved), after);
      after += start - before + inserted;
      before = end;
    }
    updated.set(this.current.subarray(before), after);
    return updated;
  }
}
