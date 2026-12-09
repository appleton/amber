import { cubicIn, cubicOut } from "svelte/easing";
import { fade, fly, type TransitionConfig } from "svelte/transition";

/**
 * True when an event originates inside a modal overlay (`aria-modal="true"`),
 * such as the desktop conversation search. Window-level shortcut handlers use
 * this to leave keystrokes to the modal instead of acting behind it — e.g.
 * Escape inside the search dialog must close the search, not interrupt the
 * running turn or reject a pending permission request.
 */
export function insideModalOverlay(target: EventTarget | null): boolean {
  return target instanceof Element && target.closest('[aria-modal="true"]') !== null;
}

// Modals enter the way macOS presents a sheet or alert: the panel fades in
// while settling down into place, and leaves by reversing that, a little
// faster. The backdrop only fades. Reduced motion keeps the fade alone.
const MODAL_SHIFT_PX = 12;
const MODAL_IN_MS = 220;
const MODAL_OUT_MS = 160;

type TransitionOptions = { direction: "in" | "out" | "both" };

function prefersReducedMotion(): boolean {
  return globalThis.matchMedia?.("(prefers-reduced-motion: reduce)").matches ?? false;
}

/** Svelte transition for a modal's panel: `transition:modalPanel|global`. */
export function modalPanel(
  node: Element,
  _params?: unknown,
  options?: TransitionOptions,
): TransitionConfig {
  const leaving = options?.direction === "out";
  return fly(node, {
    y: prefersReducedMotion() ? 0 : -MODAL_SHIFT_PX,
    opacity: 0,
    duration: leaving ? MODAL_OUT_MS : MODAL_IN_MS,
    easing: leaving ? cubicIn : cubicOut,
  });
}

/** Svelte transition for a modal's dimmed backdrop: `transition:modalBackdrop|global`. */
export function modalBackdrop(
  node: Element,
  _params?: unknown,
  options?: TransitionOptions,
): TransitionConfig {
  const leaving = options?.direction === "out";
  return fade(node, {
    duration: leaving ? MODAL_OUT_MS : MODAL_IN_MS,
    easing: leaving ? cubicIn : cubicOut,
  });
}
