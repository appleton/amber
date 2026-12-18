<script lang="ts">
  import HostAppIcon from "./HostAppIcon.svelte";
  import { hostSettings } from "./remoteHosts";
  import HostDialog from "./HostDialog.svelte";
  import RemoteFolderBrowser from "./RemoteFolderBrowser.svelte";
  import WorkspaceTransferStatus from "./WorkspaceTransferStatus.svelte";
  import type { WorkspaceTransferProgress } from "./workspaceProgress";
  import { primaryPillButtonClass, secondaryPillButtonClass } from "../settings/pillButtonStyles";
  import { onDestroy } from "svelte";
  import { rpc } from "../../hostRpc";
  import { extractErrorMessage } from "../../errors";
  import { presentNativeMenu } from "../ui/menuSpec";
  import { checkoutPath, inFolder, validFolder } from "./checkoutPath";
  import { LOCAL_WORKSPACE_HOST, type FederatedProjectTarget } from "./federatedProjects";
  import type { FederatedWorkspaces } from "./FederatedWorkspaces.svelte";

  let {
    target,
    federation,
    draftId,
    progress,
    onChange,
    onEditing,
    onStart,
    disabled = false,
  }: {
    target: FederatedProjectTarget;
    federation: FederatedWorkspaces;
    draftId: string;
    progress?: WorkspaceTransferProgress;
    onChange: (next: FederatedProjectTarget) => void;
    onEditing: (editing: boolean) => void;
    onStart?: (path: string) => void;
    disabled?: boolean;
  } = $props();
  const push = $derived(federation.workspacePushes.get(draftId));
  const complete = $derived(progress?.stage === "open");
  const local = $derived(target.hostId === LOCAL_WORKSPACE_HOST);
  const catalog = $derived(federation.catalogs.find((c) => c.host.id === target.hostId));
  const destination = $derived(local ? "This Mac" : catalog?.host.name);
  const path = $derived(checkoutPath(target));
  const roots = $derived(
    federation.projects
      .flatMap((group) => group.workspaces)
      .filter(
        (w) =>
          w.host.id === target.hostId &&
          w.project.projectId &&
          !w.project.isWorktree &&
          !w.project.busy &&
          !w.project.deleteRequested,
      ),
  );
  let editing = $state(false);
  let busy = $state(false);
  let draft = $state("");
  let error = $state("");
  let active = true;
  onDestroy(() => {
    active = false;
    if (editing) onEditing(false);
  });
  const valid = $derived(
    validFolder(draft.trim()) &&
      draft.trim().includes("/") &&
      !draft.trim().endsWith("/") &&
      !draft.trim().split("/").at(-1)?.includes("\\"),
  );
  const action =
    "text-psx-foreground-primary shrink-0 cursor-default font-medium hover:underline disabled:opacity-50";
  function edit(next: boolean) {
    editing = next;
    error = "";
    draft = path;
    onEditing(next);
  }
  function choose(value: string, destinationProjectId?: string) {
    if (!active || !editing) return;
    onChange({ ...target, checkoutPath: value, destinationProjectId });
    edit(false);
  }

  function setParent(folder: string) {
    draft = inFolder(folder, draft.trim().split("/").at(-1) || path.split("/").at(-1)!);
  }

  async function pick(button: HTMLButtonElement, link: boolean) {
    busy = true;
    error = "";
    try {
      if (link) {
        const { left: x, bottom: y } = button.getBoundingClientRect();
        const id = await presentNativeMenu(
          roots.map(({ project }) => ({
            kind: "action" as const,
            id: project.projectId!,
            label: project.nickname || project.name,
            sublabel: project.path,
          })),
          { x, y },
        );
        const project = roots.find((w) => w.project.projectId === id)?.project;
        if (project) choose(project.path, project.projectId);
      } else {
        const folder = await rpc.selectProjectFolder("projects");
        if (folder && active && editing) setParent(folder.path);
      }
    } catch (cause) {
      error = extractErrorMessage(cause, "Could not open the folder picker.");
    } finally {
      busy = false;
    }
  }
</script>

{#snippet pathLink()}
  <button
    type="button"
    aria-haspopup="dialog"
    data-cursor="link"
    class="text-psx-link max-w-full cursor-pointer break-all font-mono text-xs hover:underline"
    onclick={() => edit(true)}>{path}</button
  >
{/snippet}

{#if (onStart || progress) && catalog}
  {@const source = target.workspace.host}
  {@const destinationHost = hostSettings(catalog.host)}
  <div
    role="group"
    aria-label="Push workspace to {destinationHost.name}"
    class="border-psx-border bg-psx-panel w-full rounded-[8px] border p-4"
  >
    <div class="flex flex-wrap items-center gap-3">
      <HostAppIcon icon={destinationHost.icon} color={destinationHost.color} size={40} upload />
      <div class="min-w-0 flex-1 basis-64 text-sm leading-5">
        <h2 class="text-psx-foreground-primary font-bold">
          {#if push?.error}Couldn’t push workspace
          {:else if complete}Workspace ready
          {:else if push}Pushing…
          {:else}Push workspace to host{/if}
        </h2>
        <p class="text-psx-foreground-secondary">
          {#if progress}
            {#if push?.error}Destination
            {:else if complete}Pushed to{/if}
            <code class="break-all font-mono text-xs">{progress.pushPath}</code>
          {:else}
            Create {@render pathLink()} and push the latest commit from {source.id ===
            LOCAL_WORKSPACE_HOST
              ? "your local repo"
              : "the repo on " + source.name}.
          {/if}
        </p>
      </div>
      {#if push?.error}
        <button
          type="button"
          class={[secondaryPillButtonClass, "ml-auto cursor-default"]}
          onclick={() => federation.workspacePushes.delete(draftId)}>Dismiss</button
        >
      {:else if push}
        <button
          type="button"
          class={[secondaryPillButtonClass, "ml-auto cursor-default px-4 py-1.5"]}
          disabled={push.cancelling || push.finishing}
          onclick={() => push?.cancel()}>{push.cancelling ? "Cancelling…" : "Cancel"}</button
        >
      {:else if onStart}
        <button
          type="button"
          class={[primaryPillButtonClass, "ml-auto cursor-default px-5 py-1.5"]}
          disabled={disabled || !catalog.online || editing}
          onclick={() => onStart?.(path)}>Push</button
        >
      {/if}
    </div>
    {#if progress}
      <div class="border-psx-border mt-3 border-t pt-2">
        <WorkspaceTransferStatus {progress} failed={!!push?.error} />
        {#if push?.error}
          <p
            role="alert"
            class="text-psx-error-foreground ml-[52px] mt-2 max-h-28 overflow-y-auto break-words text-sm"
          >
            {push.error}
          </p>
        {/if}
      </div>
    {/if}
  </div>
{:else}
  <div class="text-psx-foreground-secondary mx-auto -mt-4 min-w-0 max-w-full text-center text-xs">
    {target.destinationProjectId ? "Link to" : "Copy to"}
    {@render pathLink()} on {destination}
  </div>
{/if}

{#if editing}
  <HostDialog title="Choose location on {destination}" onClose={() => edit(false)}>
    <div class="flex select-none flex-col gap-3 p-4 text-sm">
      {#if !local && federation.api.listFolders}
        <RemoteFolderBrowser
          hostId={target.hostId}
          home={catalog?.state?.homeDirectory}
          {path}
          listFolders={federation.api.listFolders}
          onNavigate={setParent}
        />
      {/if}
      <label class="flex flex-col gap-1.5 text-xs">
        Checkout path
        <input
          data-initial-focus
          class="border-psx-border bg-psx-input-background text-psx-foreground-primary outline-hidden focus:border-psx-focus w-full select-text rounded-md border px-2 py-1.5 font-mono"
          aria-label="Checkout path on {destination}"
          bind:value={draft}
          disabled={busy}
          spellcheck="false"
          onkeydown={(event) => {
            if (event.key === "Enter" && !event.isComposing) {
              event.preventDefault();
              event.stopPropagation();
              if (valid) choose(draft.trim());
            }
          }}
        />
      </label>
      {#if error || !valid}
        <p role="alert" class="text-psx-error-foreground text-xs">
          {error || "Enter a new project folder, including its name, under ~/ or /."}
        </p>
      {/if}
      <div class="flex items-center gap-3 text-xs">
        {#if local}
          <button
            type="button"
            class={action}
            disabled={busy}
            onclick={(event) => pick(event.currentTarget, false)}>Browse…</button
          >
        {/if}
        {#if roots.length}
          <button
            type="button"
            class={action}
            disabled={busy}
            onclick={(event) => pick(event.currentTarget, true)}>Link existing…</button
          >
        {/if}
        <button
          type="button"
          class="ml-auto cursor-default hover:underline"
          disabled={busy}
          onclick={() => edit(false)}>Cancel</button
        >
        <button
          type="button"
          class={primaryPillButtonClass}
          disabled={busy || !valid}
          onclick={() => choose(draft.trim())}>Done</button
        >
      </div>
    </div>
  </HostDialog>
{/if}
