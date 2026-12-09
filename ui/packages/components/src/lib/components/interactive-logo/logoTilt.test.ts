import { afterEach, expect, it, vi } from "vitest";
import { attachLogoDrag } from "./logoTilt.js";

afterEach(() => vi.unstubAllGlobals());

function setup() {
  const handle = document.createElement("div");
  Object.defineProperty(handle, "clientWidth", { value: 100 });
  handle.setPointerCapture = vi.fn();
  handle.hasPointerCapture = () => true;
  handle.releasePointerCapture = vi.fn();
  const frame = vi.fn<(callback: FrameRequestCallback) => number>().mockReturnValue(1);
  vi.stubGlobal("requestAnimationFrame", frame);
  const cancel = vi.fn();
  vi.stubGlobal("cancelAnimationFrame", cancel);
  const rotate = vi.fn();
  const detach = attachLogoDrag(handle, rotate);
  function pointer(type: string, x: number, time: number, id = 1) {
    const event = new PointerEvent(type, { pointerId: id, clientX: x });
    Object.defineProperty(event, "timeStamp", { value: time });
    handle.dispatchEvent(event);
  }
  return { rotate, detach, pointer, frame, cancel };
}

it("allows full turns and coasts in the release direction with diminishing speed", () => {
  const { pointer, rotate, frame, cancel, detach } = setup();
  pointer("pointermove", 20, 0);
  pointer("pointerdown", 20, 1);
  pointer("pointermove", 80, 2, 2);
  expect(rotate).not.toHaveBeenCalled();
  pointer("pointermove", 240, 41);
  expect(rotate.mock.lastCall?.[1]).toBeGreaterThan(2 * Math.PI);
  pointer("pointerup", 250, 48);
  const now = performance.now();
  frame.mock.lastCall![0](now + 20);
  const first = rotate.mock.lastCall![1];
  frame.mock.lastCall![0](now + 40);
  expect(rotate.mock.lastCall![1]).toBeGreaterThan(0);
  expect(rotate.mock.lastCall![1]).toBeLessThan(first);
  pointer("pointerdown", 3, 100);
  expect(cancel).toHaveBeenLastCalledWith(1);
  detach();
});

it("stops on a held release or a cancelled drag", () => {
  const { pointer, frame, detach } = setup();
  pointer("pointerdown", 0, 0);
  pointer("pointermove", 80, 40);
  pointer("pointerup", 80, 500);
  pointer("pointerdown", 30, 510);
  pointer("pointermove", 80, 530);
  pointer("pointercancel", 80, 540);
  expect(frame).not.toHaveBeenCalled();
  detach();
});
