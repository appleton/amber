// Keep the document in an opaque, network-disabled frame. The outer frame
// also blocks navigation of the inner one, which could otherwise replace its CSP.
export function htmlFilePreview(source: string): string {
  const policy = `<meta http-equiv="Content-Security-Policy" content="default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; img-src data: blob:; font-src data:; media-src data: blob:; frame-src 'none'; base-uri 'none'; form-action 'none'">`;
  const html = `<!doctype html><meta charset="utf-8">${policy}${source}`;
  const escaped = html.replaceAll("&", "&amp;").replaceAll('"', "&quot;").replaceAll("<", "&lt;");
  return `<!doctype html>${policy}<style>html,body,iframe{width:100%;height:100%;border:0;margin:0;display:block}</style><iframe title="HTML document" sandbox="allow-scripts" referrerpolicy="no-referrer" srcdoc="${escaped}"></iframe>`;
}
