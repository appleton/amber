const SAMPLE_WINDOW_MS = 90;
const DECAY = 2.6; // Amplitude decay per second.
const FREQUENCY = 4.5; // Damped angular frequency, radians per second.
const MAX_THROW_SPEED = 16; // Radians per second.

// During a drag the scene follows the pointer. During the return, springWeight
// also unwinds any extra rotation from changing direction mid-drag.
export type LogoPose = [pitch: number, yaw: number, springWeight?: number];

export function attachLogoDrag(handle: HTMLElement, setRotation: (...pose: LogoPose) => void) {
  type Sample = { x: number; y: number; time: number };
  let drag: { id: number; scale: number; samples: Sample[] } | undefined;
  // Keep full turns even when the model passes through its original pose.
  let pitch = 0;
  let yaw = 0;
  let displaced = false;
  let frame = 0;
  const reducedMotion = window.matchMedia?.("(prefers-reduced-motion: reduce)");

  function stop() {
    cancelAnimationFrame(frame);
    frame = 0;
  }

  function reset() {
    stop();
    pitch = 0;
    yaw = 0;
    displaced = false;
    setRotation(0, 0, 0);
  }

  function springBack(pitchSpeed: number, yawSpeed: number) {
    if (reducedMotion?.matches || document.hidden) return reset();
    const start = performance.now();
    const initialPitch = pitch;
    const initialYaw = yaw;

    // Evaluate the underdamped spring from release, independent of frame rate.
    function tick(now: number) {
      const t = Math.max(0, (now - start) / 1000);
      const envelope = Math.exp(-DECAY * t);
      const travel = (envelope * Math.sin(FREQUENCY * t)) / FREQUENCY;
      const weight = envelope * Math.cos(FREQUENCY * t) + DECAY * travel;
      pitch = initialPitch * weight + pitchSpeed * travel;
      yaw = initialYaw * weight + yawSpeed * travel;
      if (envelope < 0.001 && Math.hypot(pitch, yaw) < 0.002) return reset();
      setRotation(pitch, yaw, weight);
      frame = requestAnimationFrame(tick);
    }
    frame = requestAnimationFrame(tick);
  }

  function down(event: PointerEvent) {
    if (event.button !== 0 || drag) return;
    if (frame) {
      stop();
      setRotation(pitch, yaw);
    }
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
    if (dx || dy) {
      pitch += dy * scale;
      yaw += dx * scale;
      displaced = true;
      setRotation(pitch, yaw);
    }
    samples.push(current);
    // Keep one sample on the far side of the window for sparse pointer events.
    while (samples.length > 2 && samples[1].time <= current.time - SAMPLE_WINDOW_MS)
      samples.shift();
  }

  function end(event: PointerEvent) {
    if (!drag || event.pointerId !== drag.id) return;
    let pitchSpeed = 0;
    let yawSpeed = 0;
    const lastMove = drag.samples[drag.samples.length - 1];
    if (event.type === "pointerup") {
      move(event);
      const first = drag.samples[0];
      const elapsed = Math.max(8, Math.min(SAMPLE_WINDOW_MS, event.timeStamp - first.time)) / 1000;
      pitchSpeed = ((event.clientY - first.y) * drag.scale) / elapsed;
      yawSpeed = ((event.clientX - first.x) * drag.scale) / elapsed;
      const speed = Math.hypot(pitchSpeed, yawSpeed);
      const limit =
        speed > 0.15 && event.timeStamp - lastMove.time < SAMPLE_WINDOW_MS
          ? Math.min(1, MAX_THROW_SPEED / speed)
          : 0;
      pitchSpeed *= limit;
      yawSpeed *= limit;
    }
    drag = undefined;
    if (displaced) springBack(pitchSpeed, yawSpeed);
    if (handle.hasPointerCapture(event.pointerId)) handle.releasePointerCapture(event.pointerId);
  }

  function finishSpring() {
    if (frame) reset();
  }

  const controller = new AbortController();
  const options = { signal: controller.signal };
  handle.addEventListener("pointerdown", down, options);
  handle.addEventListener("pointermove", move, options);
  handle.addEventListener("pointerup", end, options);
  handle.addEventListener("pointercancel", end, options);
  handle.addEventListener("lostpointercapture", end, options);
  reducedMotion?.addEventListener("change", finishSpring, options);
  document.addEventListener("visibilitychange", finishSpring, options);
  return () => {
    stop();
    controller.abort();
    if (drag && handle.hasPointerCapture(drag.id)) handle.releasePointerCapture(drag.id);
    drag = undefined;
  };
}
