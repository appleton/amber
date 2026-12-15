import { writable } from "svelte/store";

/**
 * Desktop update state for the sidebar and release-channel settings.
 *
 * `version` is absent when the host detected that the installed bundle was
 * replaced by something other than our own updater — the restart is still the
 * fix, but the incoming version is not ours to know.
 */
export type DesktopUpdateState =
  | { available: false; busy: boolean; downloading: boolean; progress?: number }
  | {
      available: true;
      busy: false;
      readyToRestart: boolean;
      waitingForIdle?: boolean;
      applying?: boolean;
      version?: string;
      /** User-facing release notes (markdown) for the offered update, if the feed carried any. */
      notes?: string;
      apply: () => Promise<void>;
      openChangelog: () => Promise<void>;
    };

export const desktopUpdate = writable<DesktopUpdateState>({
  available: false,
  busy: false,
  downloading: false,
});
