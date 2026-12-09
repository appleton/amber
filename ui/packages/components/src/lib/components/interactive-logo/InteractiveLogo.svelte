<script lang="ts">
  import { onMount } from "svelte";
  import { detectColorScheme } from "../../utils/detectColorScheme.js";
  import darkAmberUrl from "./amber-dark.webp?url";
  import type { loadAmberScene } from "./amberScene.js";
  import amberUrl from "./amber.webp?url";
  import { attachLogoDrag } from "./logoTilt.js";

  let { modelScale = 1 }: { modelScale?: number } = $props();
  let canvas: HTMLCanvasElement;
  let handle: HTMLDivElement;
  let dark = $state(typeof document !== "undefined" && detectColorScheme() === "dark");
  let ready = $state(false);
  let unavailable = $state(false);

  onMount(() => {
    const controller = new AbortController();
    let scene: Awaited<ReturnType<typeof loadAmberScene>>;
    function syncTheme() {
      dark = detectColorScheme() === "dark";
      scene?.setDark(dark);
    }
    const themeObserver = new MutationObserver(syncTheme);
    for (const element of [document.documentElement, document.body]) {
      themeObserver.observe(element, { attributes: true, attributeFilter: ["class", "style"] });
    }
    const media = window.matchMedia?.("(prefers-color-scheme: dark)");
    media?.addEventListener("change", syncTheme);
    syncTheme();
    let pendingPitch = 0;
    let pendingYaw = 0;
    const detach = attachLogoDrag(handle, (pitch, yaw) => {
      if (scene) scene.rotate(pitch, yaw);
      else {
        pendingPitch += pitch;
        pendingYaw += yaw;
      }
    });

    function dispose() {
      scene = undefined;
      controller.abort();
      detach();
      ready = false;
      unavailable = true;
    }

    async function activate(event: PointerEvent) {
      if (event.button !== 0) return;
      handle.removeEventListener("pointerdown", activate);
      try {
        const { loadAmberScene } = await import("./amberScene.js");
        if (controller.signal.aborted) return;
        scene = await loadAmberScene(canvas, controller.signal, dark);
        if (scene && !controller.signal.aborted) {
          scene.setDark(dark);
          scene.rotate(pendingPitch, pendingYaw);
          ready = true;
        }
      } catch {
        dispose();
      }
    }

    const options = { signal: controller.signal };
    handle.addEventListener("pointerdown", activate, options);
    canvas.addEventListener("webglcontextlost", dispose, options);
    return () => {
      themeObserver.disconnect();
      media?.removeEventListener("change", syncTheme);
      dispose();
    };
  });
</script>

<div class="logo-stage" style:--stage-width={`${116 * 1.7 * modelScale}px`}>
  <div class="artwork" aria-hidden="true">
    {#if !ready}
      <img src={dark ? darkAmberUrl : amberUrl} alt="" draggable="false" />
    {/if}
    <canvas bind:this={canvas} class:ready></canvas>
    <div class="drag-handle" class:unavailable bind:this={handle}></div>
  </div>
</div>

<style>
  .logo-stage {
    position: absolute;
    inset: 0;
    display: flex;
    align-items: flex-end;
    justify-content: center;
    container-type: size;
    pointer-events: none;
  }
  .artwork {
    position: relative;
    width: min(var(--stage-width), 89cqh, 95cqw);
    /* Reserve the lower eighth of the scene width for the reflected corners. */
    aspect-ratio: 1.7 / 1.5625;
  }
  img,
  canvas {
    position: absolute;
    inset: auto 0 0;
    width: 100%;
    aspect-ratio: 1.7 / 1.9;
    height: auto;
  }
  canvas {
    visibility: hidden;
  }
  canvas.ready {
    visibility: visible;
  }
  .drag-handle {
    position: absolute;
    inset: -12% 22% 47%;
    pointer-events: auto;
    cursor: grab;
    touch-action: none;
    user-select: none;
  }
  .drag-handle.unavailable {
    pointer-events: none;
  }
  .drag-handle:active {
    cursor: grabbing;
  }
</style>
