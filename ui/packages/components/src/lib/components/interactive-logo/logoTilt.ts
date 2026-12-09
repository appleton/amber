const SAMPLE_WINDOW_MS = 90;
const FRICTION = 1.8; // Exponential decay per second.
const MAX_THROW_SPEED = 16; // Radians per second.

export function attachLogoDrag(
  handle: HTMLElement,
  rotateBy: (pitch: number, yaw: number) => void,
) {
  type Sample = { x: number; y: number; time: number };
  let drag: { id: number; scale: number; samples: Sample[] } | undefined;
  let pitchSpeed = 0;
  let yawSpeed = 0;
  let lastFrame = 0;
  let frame = 0;
  const reducedMotion = window.matchMedia?.("(prefers-reduced-motion: reduce)");

  function stop() {
    cancelAnimationFrame(frame);
    frame = 0;
  }

  function coast(now: number) {
    const elapsed = Math.max(0, (now - lastFrame) / 1000);
    lastFrame = now;
    const decay = Math.exp(-FRICTION * elapsed);
    const travel = (1 - decay) / FRICTION;
    rotateBy(pitchSpeed * travel, yawSpeed * travel);
    pitchSpeed *= decay;
    yawSpeed *= decay;
    frame = Math.hypot(pitchSpeed, yawSpeed) > 0.045 ? requestAnimationFrame(coast) : 0;
  }

  function down(event: PointerEvent) {
    if (event.button !== 0 || drag) return;
    stop();
    handle.setPointerCapture(event.pointerId);
    drag = {
      id: event.pointerId,
      scale: Math.PI / Math.max(1, handle.clientWidth),
      samples: [{ x: event.clientX, y: event.clientY, time: event.timeStamp }],
    };
    event.preventDefault();
  }

  function move(event: PointerEvent) {
    if (!drag || event.pointerId !== drag.id) return;
    const { samples, scale } = drag;
    const last = samples[samples.length - 1];
    const current = { x: event.clientX, y: event.clientY, time: event.timeStamp };
    const dx = current.x - last.x;
    const dy = current.y - last.y;
    if (dx || dy) rotateBy(dy * scale, dx * scale);
    samples.push(current);
    // Keep one sample on the far side of the window for sparse pointer events.
    while (samples.length > 2 && samples[1].time <= current.time - SAMPLE_WINDOW_MS)
      samples.shift();
  }

  function end(event: PointerEvent) {
    if (!drag || event.pointerId !== drag.id) return;
    const lastMove = drag.samples[drag.samples.length - 1];
    if (event.type === "pointerup") {
      move(event);
      const first = drag.samples[0];
      const elapsed = Math.max(8, Math.min(SAMPLE_WINDOW_MS, event.timeStamp - first.time)) / 1000;
      pitchSpeed = ((event.clientY - first.y) * drag.scale) / elapsed;
      yawSpeed = ((event.clientX - first.x) * drag.scale) / elapsed;
      const speed = Math.hypot(pitchSpeed, yawSpeed);
      if (
        speed > 0.15 &&
        event.timeStamp - lastMove.time < SAMPLE_WINDOW_MS &&
        !reducedMotion?.matches
      ) {
        const limit = Math.min(1, MAX_THROW_SPEED / speed);
        pitchSpeed *= limit;
        yawSpeed *= limit;
        lastFrame = performance.now();
        frame = requestAnimationFrame(coast);
      }
    }
    drag = undefined;
    if (handle.hasPointerCapture(event.pointerId)) handle.releasePointerCapture(event.pointerId);
  }

  const controller = new AbortController();
  const options = { signal: controller.signal };
  handle.addEventListener("pointerdown", down, options);
  handle.addEventListener("pointermove", move, options);
  handle.addEventListener("pointerup", end, options);
  handle.addEventListener("pointercancel", end, options);
  handle.addEventListener("lostpointercapture", end, options);
  reducedMotion?.addEventListener("change", stop, options);
  document.addEventListener("visibilitychange", stop, options);
  return () => {
    stop();
    controller.abort();
    if (drag && handle.hasPointerCapture(drag.id)) handle.releasePointerCapture(drag.id);
    drag = undefined;
  };
}
