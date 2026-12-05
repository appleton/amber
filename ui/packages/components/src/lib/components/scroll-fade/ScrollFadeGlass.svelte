<script lang="ts">
  interface Props {
    top: boolean;
    bottom: boolean;
  }

  let { top, bottom }: Props = $props();
</script>

<!-- The scroller's mask still fades content out. These sibling layers soften
     that content before it reaches the edge and leave it interactive. -->
{#if top}
  <div class="glass top" aria-hidden="true"></div>
{/if}
{#if bottom}
  <div class="glass bottom" aria-hidden="true"></div>
{/if}

<style>
  .glass {
    position: absolute;
    inset-inline: 0;
    z-index: 1;
    height: min(var(--scroll-fade-height, 28px), 50%);
    pointer-events: none;
    -webkit-backdrop-filter: blur(8px) saturate(1.3);
    backdrop-filter: blur(8px) saturate(1.3);
    -webkit-mask-image: var(--glass-mask);
    mask-image: var(--glass-mask);
  }

  .top {
    top: 0;
    --glass-mask: linear-gradient(to bottom, #000 12%, rgb(0 0 0 / 65%) 45%, transparent);
  }

  .bottom {
    bottom: 0;
    --glass-mask: linear-gradient(to top, #000 12%, rgb(0 0 0 / 65%) 45%, transparent);
  }
</style>
