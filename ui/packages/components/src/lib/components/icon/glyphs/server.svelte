<script lang="ts">
  import type { SVGAttributes } from "svelte/elements";

  interface Props extends SVGAttributes<SVGSVGElement> {
    size?: number;
    weight?: number;
  }

  let { size = 16, weight = 1, ...rest }: Props = $props();
</script>

<svg
  {...rest}
  width={size}
  height={size}
  viewBox="0 0 16 16"
  fill="none"
  xmlns="http://www.w3.org/2000/svg"
>
  <rect
    x="2"
    y="2.5"
    width="12"
    height="11"
    rx="2"
    stroke="currentColor"
    stroke-linecap="round"
    stroke-linejoin="round"
    stroke-width={weight}
  />
  <path
    d="M2 6.1667H14M2 9.8333H14M9.5 4.3333H11.5M9.5 8H11.5M9.5 11.6667H11.5"
    stroke="currentColor"
    stroke-linecap="round"
    stroke-linejoin="round"
    stroke-width={weight}
  />
  <circle cx="4.5" cy="4.3333" r="0.6" fill="currentColor" />
  <circle cx="4.5" cy="8" r="0.6" fill="currentColor" />
  <circle cx="4.5" cy="11.6667" r="0.6" fill="currentColor" />
</svg>
