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
  <path
    d="M4.75 12.5H11.25C12.7688 12.5 14 11.2688 14 9.75C14 8.30787 12.8899 7.12517 11.4777 7.00911C11.1349 5.01979 9.40148 3.5 7.3125 3.5C5.07546 3.5 3.25 5.24346 3.13398 7.44629C2.17543 7.88309 1.5 8.84785 1.5 9.97C1.5 11.3673 2.6327 12.5 4.03 12.5H4.75Z"
    stroke="currentColor"
    stroke-linecap="round"
    stroke-linejoin="round"
    stroke-width={weight}
  />
</svg>
