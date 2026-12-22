import { ScrollManager as SharedScrollManager } from "@camber/components/assistant-ui";
import { AT_BOTTOM_THRESHOLD_PX } from "./threadVirtualization";

type PromptAnchor = {
  content: HTMLElement;
  list: Element;
  selector: string;
  following: boolean;
  animate: boolean;
};

/**
 * Transcript-specific configuration for the shared pinned-scroll behavior.
 * Its detach threshold is kept in sync with transcript virtualization, and it
 * preserves the viewport when a disclosure is explicitly opened.
 */
export class ScrollManager extends SharedScrollManager {
  private prompt?: PromptAnchor;

  private overflowGeneration?: number;

  constructor(
    private readonly host: HTMLDivElement,
    onAttachedChange?: (attached: boolean) => void,
  ) {
    super(host, {
      onAttachedChange: (attached) => {
        if (this.prompt) this.prompt.following = false;
        this.overflowGeneration = undefined;
        onAttachedChange?.(attached);
      },
      requireUserReturnToBottom: true,
      detachThreshold: AT_BOTTOM_THRESHOLD_PX,
      trackDisclosureExpansions: true,
    });
  }

  trackPrompt(
    content: HTMLElement,
    key: string,
    { live, animate }: { live: boolean; animate: boolean },
  ) {
    const list = content.querySelector(".virtual-list");
    if (!list) return;
    // A previous reply may have overflowed without any user scrolling.
    if (live && this.overflowGeneration === this.inputGeneration) this.scrollToBottom();
    this.prompt = {
      content,
      list,
      selector: `:scope > [data-vkey="${CSS.escape(key)}"]`,
      following: live && this.attached,
      animate,
    };
    // The list can resize inside the reserved space without resizing the
    // content box (e.g. when an image in the previous turn finishes loading).
    const observer = new ResizeObserver(() => this.reconcileContentSize());
    observer.observe(list);
    this.reconcileContentSize();
    return () => {
      observer.disconnect();
      this.prompt = undefined;
      content.style.minHeight = "";
    };
  }

  override reconcileContentSize() {
    if (this.prompt && this.host.clientHeight) this.measurePrompt(this.prompt);
    super.reconcileContentSize();
  }

  private measurePrompt(prompt: PromptAnchor) {
    const element = prompt.list.querySelector(prompt.selector);
    // Keep the last measurement when the reader scrolls into virtual history.
    if (!element) return;
    const row = element.getBoundingClientRect();
    if (!row.height) return;

    // Move only the bubble so the virtual row stays at its final position.
    if (prompt.animate) {
      prompt.animate = false;
      // A hidden WKWebView can freeze the entrance at opacity zero.
      if (
        !element.ownerDocument.hidden &&
        !globalThis.matchMedia?.("(prefers-reduced-motion: reduce)").matches
      ) {
        element.querySelector("[data-user-message]")?.animate?.(
          [
            { opacity: 0, transform: "translateY(40px)" },
            { opacity: 1, transform: "translateY(0)" },
          ],
          { duration: 320, easing: "ease" },
        );
      }
    }

    // A viewport below the previous turns puts the prompt at the normal
    // first-row inset. The reply and any status rows consume this space.
    const top = row.top - prompt.list.getBoundingClientRect().top;
    prompt.content.style.minHeight = `calc(100% + ${top}px)`;

    // Once the reply overflows, hand off to the reading-row anchor. If
    // folding tools makes it fit again, resume only without intervening input.
    const overflows = this.host.scrollHeight - this.host.clientHeight > top + 1;
    if (prompt.following && overflows && !this.scrollingUp) {
      this.restoreDetached(top);
      this.overflowGeneration = this.inputGeneration;
    } else if (!overflows && this.overflowGeneration === this.inputGeneration) {
      this.scrollToBottom();
      prompt.following = true;
    }
  }
}
