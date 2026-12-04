/** Window labels are assigned by the native host, independent of the document URL. */
export function isRemoteWindow(label: string): boolean {
  return label.startsWith("remote-");
}
