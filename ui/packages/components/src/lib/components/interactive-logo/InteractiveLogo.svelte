<script lang="ts">
  import { onMount } from "svelte";
  import amberUrl from "./amber.png?url";
  import { attachViewportLogoTilt } from "./logoTilt.js";

  interface Props {
    /** Multiplies the logo's base render size. */
    modelScale?: number;
    /** Center the logo vertically instead of anchoring it near the bottom. */
    centerModel?: boolean;
  }

  let { modelScale = 1, centerModel = false }: Props = $props();
  let image: HTMLImageElement;

  onMount(() => {
    const motion = window.matchMedia?.(
      "(prefers-reduced-motion: no-preference) and (hover: hover) and (pointer: fine)",
    );
    return attachViewportLogoTilt((rotationX, rotationY) => {
      if (!motion?.matches) return;
      image.style.setProperty("--tilt-x", `${-rotationX / 2}rad`);
      image.style.setProperty("--tilt-y", `${rotationY / 2}rad`);
    });
  });
</script>

<div class="logo-stage" class:centered={centerModel} style:--logo-size={`${116 * modelScale}px`}>
  <img bind:this={image} src={amberUrl} alt="" width="384" height="384" draggable="false" />
</div>

<style>
  .logo-stage {
    position: absolute;
    inset: 0;
    display: flex;
    align-items: flex-end;
    justify-content: center;
    container-type: size;
    perspective: 550px;
    pointer-events: none;
  }

  img {
    width: min(var(--logo-size), 60cqh, 80cqw);
    height: auto;
    margin-bottom: min(48px, 20cqh);
  }

  .centered {
    align-items: center;
  }

  .centered img {
    margin-bottom: 0;
  }

  @media (prefers-reduced-motion: no-preference) and (hover: hover) and (pointer: fine) {
    img {
      transform: rotateX(var(--tilt-x, 0rad)) rotateY(var(--tilt-y, 0rad));
      transition: transform 160ms ease-out;
    }
  }
</style>
