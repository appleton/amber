import { get, writable } from "svelte/store";

import {
  checkDesktopUpdate,
  desktopBundleReplaced,
  downloadDesktopUpdate,
  installStagedDesktopUpdate,
  restartDesktop,
  type DesktopInstallResult,
  type DesktopUpdateInfo,
} from "./rpc/host";

const STARTUP_DELAY_MS = 10_000;
const PERIODIC_INTERVAL_MS = 24 * 60 * 60_000;

interface UpdaterHost {
  showInfoMessage(message: string): void;
}

export type UpdaterStatus =
  | { kind: "idle" }
  | { kind: "checking" }
  | { kind: "available"; version: string; notes?: string }
  | { kind: "downloading"; progress?: number }
  | (({ kind: "downloaded"; version: string; notes?: string } | { kind: "replaced" }) & {
      waitingForIdle?: boolean;
      applying?: boolean;
    });

/**
 * Trim feed release notes down to what users should see: the workflow appends
 * a `Release source: <tag>@<sha>` provenance trailer to the CrabNebula notes
 * for resume validation, which is meaningless in the What's new popover.
 */
export function userFacingUpdateNotes(notes: string | null | undefined): string | undefined {
  if (!notes) return undefined;
  const stripped = notes
    .split("\n")
    .filter((line) => !line.trim().startsWith("Release source: "))
    .join("\n")
    .trim();
  return stripped || undefined;
}

export const updaterStatus = writable<UpdaterStatus>({ kind: "idle" });

/** Statuses that only a restart can clear. */
function awaitingRestart(status: UpdaterStatus): boolean {
  return status.kind === "downloaded" || status.kind === "replaced";
}

export async function checkForUpdate(): Promise<DesktopUpdateInfo | null> {
  if (get(updaterStatus).kind !== "idle") return null;
  const checking = { kind: "checking" } as const;
  updaterStatus.set(checking);
  try {
    const update = await checkDesktopUpdate();
    if (get(updaterStatus) !== checking) return null;
    updaterStatus.set(
      update
        ? {
            kind: update.downloaded ? "downloaded" : "available",
            version: update.version,
            notes: userFacingUpdateNotes(update.notes),
          }
        : { kind: "idle" },
    );
    return update;
  } finally {
    if (get(updaterStatus) === checking) updaterStatus.set({ kind: "idle" });
  }
}

export async function downloadAvailableUpdate(): Promise<void> {
  const offer = get(updaterStatus);
  if (offer.kind !== "available") return;
  updaterStatus.set({ kind: "downloading" });
  try {
    // The development preview exercises the click flow without a release feed.
    if (!import.meta.env.DEV && (await downloadDesktopUpdate(offer.version)) === "offerChanged") {
      if (get(updaterStatus).kind === "downloading") {
        updaterStatus.set({ kind: "idle" });
        await checkForUpdate();
      }
      return;
    }
    updaterStatus.update((status) =>
      status.kind === "downloading" ? { ...offer, kind: "downloaded" } : status,
    );
  } catch (error) {
    updaterStatus.update((status) => (status.kind === "downloading" ? offer : status));
    throw error;
  }
}

/**
 * Install the staged download and restart into it.
 *
 * Installing unlinks the running bundle, so it happens here — at the point of
 * restart. When the bundle
 * was replaced by something else, only a restart is needed.
 */
export async function applyDownloadedUpdate(): Promise<DesktopInstallResult> {
  // Nothing is ever staged in dev (the Rust command no-ops on unstamped local
  // builds), so the mocked pill below just restarts, as it always has.
  if (get(updaterStatus).kind === "replaced" || import.meta.env.DEV) {
    return (await restartDesktop()) ? "restarting" : "cancelled";
  }
  return await installStagedDesktopUpdate();
}

/**
 * Notice a bundle swap performed by anything other than our own updater — a DMG
 * dragged over the top, a CI copy, a second instance. Only a restart fixes it,
 * so surface the same Update affordance.
 */
export async function refreshBundleReplacedStatus(): Promise<boolean> {
  let replaced = false;
  try {
    replaced = await desktopBundleReplaced();
  } catch (error) {
    console.debug("bundle replacement check failed", error);
    return false;
  }
  if (replaced) {
    updaterStatus.update((status) => (awaitingRestart(status) ? status : { kind: "replaced" }));
  }
  return replaced;
}

/**
 * Check for an update on startup and daily, and detect external bundle swaps.
 */
export function startAutoUpdateLoop(): void {
  if (import.meta.env.DEV) return;
  const run = async () => {
    if (awaitingRestart(get(updaterStatus))) return;
    // A stale process cannot usefully install anything, so this comes first.
    if (await refreshBundleReplacedStatus()) return;
    await checkForUpdate().catch((error) => console.debug("update check failed", error));
  };
  setTimeout(() => void run(), STARTUP_DELAY_MS);
  setInterval(() => void run(), PERIODIC_INTERVAL_MS);
}

/** Manual macOS menu entry point with user-facing status. */
export async function runManualUpdateCheck(host: UpdaterHost): Promise<void> {
  if (import.meta.env.DEV) {
    host.showInfoMessage("Updates are disabled in development builds.");
    return;
  }
  if (awaitingRestart(get(updaterStatus))) return;
  if (await refreshBundleReplacedStatus()) {
    host.showInfoMessage("Amber has already been updated on disk — restart to finish updating.");
    return;
  }
  const current = get(updaterStatus);
  if (awaitingRestart(current)) return;
  if (current.kind === "available") {
    host.showInfoMessage(
      `Update ${current.version} is available. Click Update available to download it.`,
    );
    return;
  }
  if (current.kind === "downloading") {
    host.showInfoMessage("Downloading the update…");
    return;
  }
  if (current.kind === "checking") {
    host.showInfoMessage("An update check is already in progress…");
    return;
  }

  host.showInfoMessage("Checking for updates…");
  try {
    const update = await checkForUpdate();
    if (!update) {
      host.showInfoMessage("You're on the latest version.");
      return;
    }
    host.showInfoMessage(
      update.downloaded
        ? `Update ${update.version} is ready. Click Restart to Update to install it.`
        : `Update ${update.version} is available. Click Update available to download it.`,
    );
  } catch (error) {
    console.debug("update check failed", error);
    host.showInfoMessage("Couldn't check for updates — please try again later.");
  }
}
