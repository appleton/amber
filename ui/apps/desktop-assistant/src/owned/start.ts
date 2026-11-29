import { mount } from "svelte";
import { startCamberQABridge } from "../camberqaBridge";
import OwnedPanel from "./OwnedPanel.svelte";

interface StartOptions {
  onShellInteractive?: () => void;
  onInitialScreenSettled?: () => void;
}

/**
 * Entry point for VITE_CAMBER_SERVER_OWNED=1: a pure view over a standalone
 * helper's conversation stream. Deliberately imports nothing that builds the
 * ACP connection pool or talks to the desktop's own helper.
 */
export async function start({ onShellInteractive, onInitialScreenSettled }: StartOptions = {}) {
  const target = document.getElementById("app");
  if (!target) throw new Error("App mount target not found");
  mount(OwnedPanel, { target });
  // Lets `camberqa desktop up` attach to the flagged view (snapshots, screenshots); no ACP debug API here.
  startCamberQABridge();
  onShellInteractive?.();
  onInitialScreenSettled?.();
}
