/** Webview labels are assigned by the native host, independent of the document URL. */
export function isRemoteWebview(label: string): boolean {
  return label.startsWith("remote-");
}
