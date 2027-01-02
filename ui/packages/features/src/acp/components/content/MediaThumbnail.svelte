<script lang="ts">
  import Icon from "@camber/components/icon";
  import { dragChatMedia, type DragMedia } from "../chat/desktopAttachmentDrop";
  import type { VideoFrame } from "./videoFrame";

  interface Props {
    name: string;
    image?: string;
    path?: string;
    alt?: string;
    video?: VideoFrame;
    media?: DragMedia;
    onMoved?: () => void;
    onRemove?: () => void;
  }

  let { name, image, path, alt = name, video, media, onMoved, onRemove }: Props = $props();
  let frame = $state<string>();
  let failed = $state(false);

  $effect(() => {
    frame = undefined;
    failed = false;
    let stale = false;
    void video?.then((src) => {
      if (stale) return;
      frame = src;
      failed = !src;
    });
    return () => {
      stale = true;
    };
  });
</script>

<div class="relative size-16 shrink-0" title={name}>
  <div
    use:dragChatMedia={{ media, onMoved }}
    class="bg-psx-chrome-hover ring-psx-input-border flex size-full items-center justify-center overflow-hidden rounded-lg ring-1"
  >
    {#if failed}
      <span class="line-clamp-3 break-all px-1 text-center text-xs">{name}</span>
    {:else if image || frame}
      <img
        src={image ?? frame}
        {alt}
        data-camber-image-path={path}
        data-camber-image-name={name}
        class="size-full object-cover"
        onerror={() => (failed = true)}
      />
    {/if}
    {#if video && !failed}
      <span
        aria-hidden="true"
        class="absolute bottom-1 left-1 grid size-4 place-items-center rounded-full bg-black/65 text-white"
      >
        <svg width="10" height="10" viewBox="0 0 10 10" fill="currentColor"
          ><path d="M2 1v8l7-4z" /></svg
        >
      </span>
    {/if}
  </div>
  {#if onRemove}
    <button
      type="button"
      class="focus-visible:outline-psx-focus absolute -right-1.5 -top-1.5 grid size-5 cursor-default place-items-center rounded-full bg-black/75 text-white shadow-sm ring-1 ring-white/40 hover:bg-black focus-visible:outline-2"
      aria-label="Remove {name}"
      onclick={onRemove}
    >
      <Icon name="cross" size={12} />
    </button>
  {/if}
</div>
