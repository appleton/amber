<script lang="ts">
  import Icon from "@camber/components/icon";
  import { extractErrorMessage } from "../../errors";
  import { inFolder } from "./checkoutPath";
  import type { RemoteWorkspacesApi } from "./remoteHosts";

  let {
    hostId,
    home,
    path,
    listFolders,
    onNavigate,
  }: {
    hostId: string;
    home?: string;
    path: string;
    listFolders: NonNullable<RemoteWorkspacesApi["listFolders"]>;
    onNavigate: (folder: string) => void;
  } = $props();

  function parent(folder: string) {
    return folder.slice(0, folder.lastIndexOf("/")) || "/";
  }

  function display(folder: string) {
    if (!home) return folder;
    if (folder === home) return "~";
    const prefix = inFolder(home, "");
    return folder.startsWith(prefix) ? "~/" + folder.slice(prefix.length) : folder;
  }

  const initial = $derived(
    path.startsWith("~/") ? (home ? parent(inFolder(home, path.slice(2))) : "/") : parent(path),
  );
  let current = $state<string>();
  const folder = $derived(current ?? initial);
  const listing = $derived(listFolders(hostId, folder));

  function navigate(next: string) {
    current = next;
    onNavigate(display(next));
  }
</script>

<div class="border-psx-border overflow-hidden rounded-lg border">
  <div class="bg-psx-panel border-psx-border flex items-center gap-2 border-b px-2 py-1.5">
    <button
      type="button"
      class="hover:bg-psx-menu-hover-background flex size-6 shrink-0 items-center justify-center rounded disabled:opacity-40"
      aria-label="Parent folder"
      disabled={folder === "/"}
      onclick={() => navigate(parent(folder))}
    >
      <Icon name="chevron" size={14} class="rotate-180" />
    </button>
    <span class="min-w-0 flex-1 truncate font-mono text-xs" title={folder}>{display(folder)}</span>
    {#if home}
      <button
        type="button"
        class="px-1 text-xs hover:underline disabled:opacity-50"
        disabled={folder === home}
        onclick={() => navigate(home!)}>Home</button
      >
    {/if}
  </div>
  <div class="h-48 overflow-y-auto overscroll-contain p-1">
    {#await listing}
      <p role="status" class="text-psx-foreground-secondary p-2">Loading folders…</p>
    {:then folders}
      {#each folders as entry (entry.path)}
        <button
          type="button"
          class="hover:bg-psx-menu-hover-background flex w-full items-center gap-2 rounded-md px-2 py-1.5 text-left"
          onclick={() => navigate(entry.path.replace(/\/$/, ""))}
        >
          <Icon name="folder-closed" size={15} class="text-psx-link shrink-0" />
          <span class="min-w-0 flex-1 truncate">{entry.name.replace(/\/$/, "")}</span>
          <Icon
            name="chevron"
            size={12}
            class="text-psx-foreground-secondary shrink-0 -rotate-90"
          />
        </button>
      {:else}
        <p class="text-psx-foreground-secondary p-2">No subfolders</p>
      {/each}
    {:catch cause}
      <p role="alert" class="text-psx-error-foreground break-words p-2">
        {extractErrorMessage(cause, "Could not list folders.")}
      </p>
    {/await}
  </div>
</div>
