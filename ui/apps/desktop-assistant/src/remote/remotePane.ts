import type { RemotePaneTarget } from "@camber/features/acp";
import { Channel, invoke } from "@tauri-apps/api/core";
import { tick } from "svelte";
import { setRemoteWorkspaceOpener } from "./workspacePromptSurface";

export async function takeRemoteWorkspaceTarget() {
  const target = await invoke<RemotePaneTarget | null>("take_remote_workspace_target");
  if (!target) return null;
  const isSettingsCatalog = target.agentSettings && !target.signInAgent;
  if (isSettingsCatalog) document.documentElement.dataset.preparingAgentCatalog = "";
  return {
    ...target,
    reportSignInHeight: (height: number, expanded: boolean) =>
      invoke<void>("report_remote_sign_in_height", { height, expanded }),
    acknowledge: async (error?: string) => {
      if (!error && isSettingsCatalog && document.getElementById("desktop-startup-frame")) {
        await new Promise<void>((resolve) =>
          window.addEventListener("camber:startup-revealed", () => resolve(), { once: true }),
        );
      }
      await invoke<void>("ack_remote_workspace_target", { error });
      if (isSettingsCatalog) delete document.documentElement.dataset.preparingAgentCatalog;
    },
  };
}

export function installRemotePane() {
  let closeCurrent: (() => void) | undefined;
  let pending = Promise.resolve();
  // Order creation and destruction even if the user changes selection while
  // SSH is still connecting. Acceptance runs independently of this queue.
  function enqueue(operation: () => Promise<void>) {
    const result = pending.then(operation);
    pending = result.catch(() => {});
    return result;
  }

  const hide = () => closeCurrent?.();
  window.addEventListener("camber:hide-remote-pane", hide);
  const unregister = setRemoteWorkspaceOpener(async (id, target, anchor, onHeight) => {
    closeCurrent?.();
    const address = { id, paneId: crypto.randomUUID() };
    let stopObserving = () => {};
    let closed = false;
    let fail!: (reason: Error) => void;
    const signInHeight = new Channel<[number, boolean]>();
    if (onHeight) {
      signInHeight.onmessage = ([height, expanded]) => {
        if (!closed && height > 0) onHeight(height, expanded);
      };
    }
    const acknowledgement = new Channel<string | null>();
    const accepted = new Promise<void>((resolve, reject) => {
      fail = reject;
      acknowledgement.onmessage = (error) =>
        error === null ? resolve() : reject(new Error(error));
    });
    // Navigation can cancel during the Svelte mount tick.
    void accepted.catch(() => {});
    const close = () => {
      if (closed) return;
      closed = true;
      closeCurrent = undefined;
      stopObserving();
      fail(new Error("The remote pane closed."));
      void enqueue(() => invoke("close_remote_pane", address)).catch(console.error);
    };
    closeCurrent = close;
    try {
      window.dispatchEvent(
        new CustomEvent("camber:show-remote-pane", { detail: { hostId: id, target } }),
      );
      await tick();
      if (closed) throw new Error("Remote navigation cancelled.");
      const pane = anchor ?? document.querySelector<HTMLElement>("[data-remote-conversation-pane]");
      if (!pane?.isConnected) throw new Error("The remote pane is unavailable.");
      // Keep the native startup surface outside the window until its catalog can take
      // over from the disabled cards at the same viewport size.
      let preparingCatalog = !!target.agentSettings && !target.signInAgent;
      const measure = () => {
        const { x, y, width, height } = pane.getBoundingClientRect();
        return { x, y: preparingCatalog ? -height - 1 : y, width, height };
      };
      let bounds = measure();
      const updateBounds = () => {
        if (closed) return;
        const next = measure();
        if (
          next.x === bounds.x &&
          next.y === bounds.y &&
          next.width === bounds.width &&
          next.height === bounds.height
        )
          return;
        bounds = next;
        void enqueue(async () => {
          if (!closed) await invoke("set_remote_pane_bounds", { ...address, bounds });
        }).catch((error) => {
          if (!closed) window.dispatchEvent(new Event("camber:hide-remote-pane"));
          console.error(error);
        });
      };
      const resize = new ResizeObserver(updateBounds);
      if (anchor) document.addEventListener("scroll", updateBounds, true);
      resize.observe(pane);
      resize.observe(document.documentElement);
      const removal = new MutationObserver(() => {
        if (!pane.isConnected) close();
      });
      removal.observe(document.body, { childList: true, subtree: true });
      stopObserving = () => {
        document.removeEventListener("scroll", updateBounds, true);
        resize.disconnect();
        removal.disconnect();
      };
      const created = enqueue(async () => {
        if (!closed)
          await invoke("open_remote_pane", {
            ...address,
            target,
            bounds,
            acknowledgement,
            signInHeight,
          });
      });
      await Promise.all([created, accepted]);
      if (preparingCatalog && !closed) {
        preparingCatalog = false;
        bounds = measure();
        await enqueue(async () => {
          if (!closed) await invoke("set_remote_pane_bounds", { ...address, bounds });
        });
      }
    } catch (error) {
      if (!closed) window.dispatchEvent(new Event("camber:hide-remote-pane"));
      throw error instanceof Error ? error : new Error(String(error));
    }
  });
  return () => {
    unregister();
    hide();
    window.removeEventListener("camber:hide-remote-pane", hide);
  };
}
