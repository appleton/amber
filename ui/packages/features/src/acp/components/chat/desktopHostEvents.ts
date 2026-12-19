import type { HostScope } from "../../hostScope";

/** Local desktop events go to the window. Each remote connection has a private event target. */
export function desktopHostEvents(host: HostScope): EventTarget {
  return host.events ?? window;
}
