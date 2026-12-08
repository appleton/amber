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
  <circle
    cx="8"
    cy="8"
    r="6.3333"
    stroke="currentColor"
    stroke-linecap="round"
    stroke-linejoin="round"
    stroke-width={weight}
  />
  <path
    d="M1.66675 8H14.3334M8.00008 1.6665C9.58431 3.39092 10.4847 5.62774 10.5334 8C10.4847 10.3723 9.58431 12.6091 8.00008 14.3335C6.41585 12.6091 5.51547 10.3723 5.46675 8C5.51547 5.62774 6.41585 3.39092 8.00008 1.6665Z"
    stroke="currentColor"
    stroke-linecap="round"
    stroke-linejoin="round"
    stroke-width={weight}
  />
</svg>
