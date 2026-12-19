import { afterEach, expect, it, vi } from "vitest";
import { attachLogoDrag } from "./logoTilt.js";

afterEach(() => vi.unstubAllGlobals());

function setup(reducedMotion = false) {
  vi.stubGlobal("matchMedia", () => ({ matches: reducedMotion, addEventListener: vi.fn() }));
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
  function pointer(type: string, x: number, time: number, id = 1, y = 0) {
    const event = new PointerEvent(type, { pointerId: id, clientX: x, clientY: y });
    Object.defineProperty(event, "timeStamp", { value: time });
    handle.dispatchEvent(event);
  }
  return { rotate, detach, pointer, frame, cancel };
}

it("carries a fling past a full turn, unwinds, overshoots and settles exactly at rest", () => {
  const { pointer, rotate, frame, detach } = setup();
  pointer("pointermove", 20, 0);
  pointer("pointerdown", 20, 1);
  pointer("pointermove", 80, 2, 2);
  expect(rotate).not.toHaveBeenCalled();
  pointer("pointermove", 240, 41);
  pointer("pointerup", 250, 48);
  const release = rotate.mock.lastCall![1];
  expect(release).toBeGreaterThan(2 * Math.PI);
  const now = performance.now();
  frame.mock.lastCall![0](now + 20);
  expect(rotate.mock.lastCall![1]).toBeGreaterThan(release);
  frame.mock.lastCall![0](now + 250);
  expect(rotate.mock.lastCall![1]).toBeLessThan(release);
  frame.mock.lastCall![0](now + 550);
  expect(rotate.mock.lastCall![1]).toBeLessThan(0);
  const requests = frame.mock.calls.length;
  frame.mock.lastCall![0](now + 4000);
  expect(rotate).toHaveBeenLastCalledWith(0, 0, 0);
  expect(frame).toHaveBeenCalledTimes(requests);
  detach();
});

it.each(["pointerup", "pointercancel", "lostpointercapture"])(
  "returns without throwing after a held drag ends with %s",
  (event) => {
    const { pointer, rotate, frame, detach } = setup();
    pointer("pointerdown", 0, 0);
    pointer("pointermove", 80, 40, 1, -40);
    const [pitch, yaw] = rotate.mock.lastCall!;
    pointer(event, 80, 500, 1, -40);
    frame.mock.lastCall![0](performance.now() + 40);
    expect(rotate.mock.lastCall![0]).toBeGreaterThan(pitch);
    expect(rotate.mock.lastCall![1]).toBeLessThan(yaw);
    detach();
  },
);

it("lets a new grab interrupt the spring at its current angle", () => {
  const { pointer, rotate, frame, cancel, detach } = setup();
  pointer("pointerdown", 0, 0);
  pointer("pointermove", 80, 40);
  pointer("pointerup", 80, 50);
  frame.mock.lastCall![0](performance.now() + 100);
  const yaw = rotate.mock.lastCall![1];
  pointer("pointerdown", 30, 160);
  expect(cancel).toHaveBeenCalledWith(1);
  pointer("pointermove", 80, 180);
  expect(rotate.mock.lastCall![1]).toBeCloseTo(yaw + Math.PI / 2);
  detach();
});

it("skips the spring for a tap or reduced motion", () => {
  const { pointer, rotate, frame, detach } = setup(true);
  pointer("pointerdown", 0, 0);
  pointer("pointerup", 0, 10);
  expect(rotate).not.toHaveBeenCalled();
  pointer("pointerdown", 0, 20);
  pointer("pointermove", 80, 40);
  pointer("pointerup", 80, 50);
  expect(rotate).toHaveBeenLastCalledWith(0, 0, 0);
  expect(frame).not.toHaveBeenCalled();
  detach();
});
