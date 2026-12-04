export function parseInlineSessionTitle(
  text: string,
  { final = false }: { final?: boolean } = {},
): { title: string; message: string } | null {
  const lineBreak = text.match(/\r?\n/);
  let firstLine: string;
  let message: string;
  if (lineBreak?.index !== undefined) {
    if (lineBreak.index === 0) return null;
    firstLine = text.slice(0, lineBreak.index).trim();
    message = text.slice(lineBreak.index + lineBreak[0].length).replace(/^\r?\n/, "");
  } else {
    if (!final) return null;
    firstLine = text.trim();
    message = "";
  }

  if (firstLine.startsWith("**") && firstLine.endsWith("**")) {
    firstLine = firstLine.slice(2, -2).trim();
  }

  const titleMatch = /^title:\s*(.+)$/i.exec(firstLine);
  const title = titleMatch?.[1]?.trim();
  if (!title) return null;

  return { title, message };
}
