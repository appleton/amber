import type { VideoFrame } from "../content/videoFrame";

export interface DropPoint {
  x: number;
  y: number;
}

// Resolve the actual composer, including a mounted but hidden tab. Holding the
// element through an asynchronous file read prevents delivery to a different
// conversation if the user switches tabs or closes the original one.
export function attachmentTargetAt({ x, y }: DropPoint) {
  const hit = document.elementFromPoint(x, y);
  const tab = hit?.closest<HTMLElement>("[data-splits-tab-id]");
  const pane = tab
    ? Array.from(
        tab
          .closest(".desktop-splits-panel")
          ?.querySelectorAll<HTMLElement>("[data-desktop-tab-content-tab-id]") ?? [],
      ).find((item) => item.dataset.desktopTabContentTabId === tab.dataset.splitsTabId)
    : hit?.closest<HTMLElement>("[data-chat-drop-zone]");
  const prompt = pane?.querySelector<HTMLElement>("[data-attachment-prompt]");
  const hostId = prompt?.dataset.attachmentPrompt;
  if (!pane || !prompt || !hostId) return;
  function reveal() {
    if (tab?.isConnected && tab.getAttribute("aria-selected") !== "true") tab.click();
  }
  return { prompt, hostId, tab, reveal };
}

const TAB_HOVER_MS = 450;

export function attachmentDropIndicator() {
  let current: ReturnType<typeof attachmentTargetAt>;
  let timer: ReturnType<typeof setTimeout> | undefined;
  return (target?: ReturnType<typeof attachmentTargetAt>) => {
    if (target?.prompt === current?.prompt && target?.tab === current?.tab) return;
    clearTimeout(timer);
    current?.prompt.removeAttribute("data-attachment-hover");
    current?.tab?.removeAttribute("data-attachment-hover");
    current = target;
    if (!target) return;
    target.prompt.setAttribute("data-attachment-hover", "");
    if (target.tab) {
      target.tab.setAttribute("data-attachment-hover", "");
      timer = setTimeout(target.reveal, TAB_HOVER_MS);
    }
  };
}

export const DROP_MEDIA_EVENT = "camber:drop-media";
export type DragMedia =
  | { kind: "image"; name: string; data: string; mimeType: string }
  | { kind: "video"; name: string; path: string; video: VideoFrame }
  | { kind: "blob"; name: string; blob: string; mimeType: string; video: VideoFrame };

interface DragSource {
  media?: DragMedia;
  onMoved?: () => void;
}

// Tauri intercepts native file drags. Keep in-window transfers on pointer events
// so the original bytes (or video reference) never pass through the OS.
export function dragChatMedia(node: HTMLElement, source: DragSource) {
  let cancel: (() => void) | undefined;
  function down(event: PointerEvent) {
    const { media: item, onMoved } = source;
    if (!item || event.button !== 0 || event.pointerType === "touch") return;
    const pane = node.closest<HTMLElement>("[data-chat-drop-zone]");
    if (!pane) return;
    // Avoid WebKit starting a text selection or a native image drag.
    event.preventDefault();
    const hostId = pane.dataset.chatDropZone;
    const origin = node.closest("[data-attachment-prompt]");
    const highlight = attachmentDropIndicator();
    const controller = new AbortController();
    const options = { capture: true, signal: controller.signal };
    let preview: HTMLElement | undefined;

    function destination(e: PointerEvent) {
      const target = attachmentTargetAt({ x: e.clientX, y: e.clientY });
      return target && target.hostId === hostId && target.prompt !== origin ? target : undefined;
    }
    function finish() {
      controller.abort();
      highlight();
      preview?.remove();
      cancel = undefined;
    }
    cancel?.();
    cancel = finish;
    window.addEventListener(
      "pointermove",
      (e) => {
        if (e.pointerId !== event.pointerId) return;
        if (!preview) {
          if (Math.hypot(e.clientX - event.clientX, e.clientY - event.clientY) < 5) return;
          preview = node.cloneNode(true) as HTMLElement;
          preview.setAttribute("aria-hidden", "true");
          preview.style.cssText =
            "position:fixed;top:0;left:0;width:52px;height:52px;pointer-events:none;z-index:2147483647;opacity:.9;box-shadow:0 4px 12px #0003";
          document.body.append(preview);
        }
        preview.style.transform = `translate3d(${e.clientX + 10}px, ${e.clientY + 10}px, 0)`;
        highlight(destination(e));
        e.preventDefault();
      },
      options,
    );
    window.addEventListener(
      "pointerup",
      (e) => {
        if (e.pointerId !== event.pointerId) return;
        const target = preview && destination(e);
        finish();
        if (!target) return;
        e.preventDefault();
        // Only a composer that added the attachment acknowledges the drop.
        // Sent messages have no removal callback and always stay intact.
        const drop = new CustomEvent(DROP_MEDIA_EVENT, { detail: item, cancelable: true });
        if (!target.prompt.dispatchEvent(drop)) onMoved?.();
        target.reveal();
      },
      options,
    );
    window.addEventListener(
      "keydown",
      (e) => {
        if (e.key === "Escape") finish();
      },
      options,
    );
    window.addEventListener("pointercancel", finish, options);
    window.addEventListener("blur", finish, { signal: controller.signal });
  }
  node.addEventListener("pointerdown", down);
  return {
    update(next: DragSource) {
      source = next;
    },
    destroy() {
      cancel?.();
      node.removeEventListener("pointerdown", down);
    },
  };
}
