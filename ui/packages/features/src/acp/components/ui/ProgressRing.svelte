<script lang="ts">
  let {
    color = "#008aff",
    label,
    animated = true,
  }: { color?: string; label?: string; animated?: boolean } = $props();
</script>

<svg
  width="12"
  height="12"
  viewBox="0 0 12 12"
  fill="none"
  role={label ? "img" : undefined}
  aria-label={label}
  aria-hidden={label ? undefined : true}
>
  <circle
    class:animated
    cx="6"
    cy="6"
    r="5"
    pathLength="4"
    stroke={color}
    stroke-width="2"
    stroke-dasharray="3 1"
  />
</svg>

<style>
  /* WebKit can freeze sibling transform animations inside scrolling lists. */
  @media (prefers-reduced-motion: no-preference) {
    circle.animated {
      animation: spin 1s linear infinite;
    }
  }
  @keyframes spin {
    to {
      stroke-dashoffset: -4;
    }
  }
</style>
