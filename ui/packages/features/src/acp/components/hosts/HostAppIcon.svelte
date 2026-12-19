<script lang="ts">
  import SystemSymbol from "../ui/SystemSymbol.svelte";
  import {
    HOST_DEFAULT_COLOR,
    HOST_DEFAULT_ICON,
    hostIconSymbol,
    type HostIconId,
  } from "./remoteHosts";

  // A host's glyph drawn as a macOS-style app icon: a rounded tile filled with
  // the host colour (lit from above), a hairline rim, and a white glyph.
  interface Props {
    icon?: HostIconId;
    color?: string;
    /** Tile edge in px; the glyph scales with it. */
    size?: number;
    upload?: boolean;
  }

  let {
    icon = HOST_DEFAULT_ICON,
    color = HOST_DEFAULT_COLOR,
    size = 20,
    upload = false,
  }: Props = $props();
</script>

<span
  class="host-app-icon"
  class:relative={upload}
  style:--host-color={color}
  style:--host-size="{size}px"
  data-icon={icon}
  aria-hidden="true"
>
  <SystemSymbol name={hostIconSymbol(icon)} fallback={icon} size={Math.round(size * 0.6)} />
  {#if upload}
    {@const arrow = "M22 27V19.5M18.5 23L22 19.5L25.5 23"}
    <svg
      class="absolute inset-0 size-full"
      viewBox="0 0 32 32"
      fill="none"
      stroke-linecap="round"
      stroke-linejoin="round"
    >
      <path stroke={color} d={arrow} stroke-width="4.75" />
      <path stroke="currentColor" d={arrow} stroke-width="1.2" />
    </svg>
  {/if}
</span>

<style>
  .host-app-icon {
    display: inline-flex;
    flex-shrink: 0;
    align-items: center;
    justify-content: center;
    width: var(--host-size);
    height: var(--host-size);
    border-radius: calc(var(--host-size) * 0.26);
    color: white;
    background:
      linear-gradient(to bottom, rgb(255 255 255 / 0.22), rgb(255 255 255 / 0) 55%),
      var(--host-color);
    box-shadow:
      inset 0 0 0 0.5px rgb(0 0 0 / 0.18),
      inset 0 0.5px 0 rgb(255 255 255 / 0.35),
      0 0.5px 1.5px rgb(0 0 0 / 0.18);
  }
</style>
