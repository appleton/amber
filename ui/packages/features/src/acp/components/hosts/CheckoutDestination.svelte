<script lang="ts">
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
    onChange,
    onEditing,
  }: {
    target: FederatedProjectTarget;
    federation: FederatedWorkspaces;
    onChange: (next: FederatedProjectTarget) => void;
    onEditing: (editing: boolean) => void;
  } = $props();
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
    if (!active) return;
    onChange({ ...target, checkoutPath: value, destinationProjectId });
    edit(false);
  }

  async function browse(button: HTMLButtonElement) {
    if (local) return (await rpc.selectProjectFolder("projects"))?.path;
    if (!federation.api.listFolders) throw new Error("Enter the destination path below.");
    let root = catalog?.state?.homeDirectory || "/";
    while (active) {
      const folders = await federation.api.listFolders(target.hostId, root);
      if (!active) return;
      const { left: x, bottom: y } = button.getBoundingClientRect();
      const id = await presentNativeMenu(
        [
          { kind: "action", id: "select", label: "Choose " + root },
          { kind: "action", id: "up", label: "Parent folder", enabled: root !== "/" },
          { kind: "separator" },
          ...folders.map((f) => ({ kind: "action" as const, id: f.path, label: f.name })),
        ],
        { x, y },
      );
      if (!id) return;
      if (id === "select") return root;
      root = id === "up" ? root.slice(0, root.lastIndexOf("/")) || "/" : id;
    }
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
        const folder = await browse(button);
        if (folder)
          draft = inFolder(folder, draft.trim().split("/").at(-1) || path.split("/").at(-1)!);
      }
    } catch (cause) {
      error = extractErrorMessage(cause, "Could not open the folder picker.");
    } finally {
      busy = false;
    }
  }
</script>

<div
  class="text-psx-foreground-secondary mx-auto -mt-4 flex w-full min-w-0 flex-col items-center gap-1 text-xs"
>
  {#if editing}
    <div class="flex w-full flex-wrap items-center justify-center gap-2">
      <input
        class="border-psx-border bg-psx-input-background text-psx-foreground-primary outline-hidden focus:border-psx-focus w-64 max-w-full rounded-md border px-2 py-1"
        aria-label="Checkout path on {destination}"
        bind:value={draft}
        disabled={busy}
        spellcheck="false"
        onkeydown={(event) => {
          if (event.key === "Escape" || event.key === "Enter") {
            event.preventDefault();
            event.stopPropagation();
            if (event.key === "Escape") edit(false);
            else if (valid) choose(draft.trim());
          }
        }}
      />
      <button
        type="button"
        class={action}
        disabled={busy}
        onclick={(event) => pick(event.currentTarget, false)}>Browse…</button
      >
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
        class="cursor-default hover:underline"
        disabled={busy}
        onclick={() => edit(false)}>Cancel</button
      >
      <button
        type="button"
        class={action}
        disabled={busy || !valid}
        onclick={() => choose(draft.trim())}>Done</button
      >
    </div>
    {#if error || !valid}
      <p role="alert" class="text-psx-error-foreground">
        {error || "Enter a new project folder, including its name, under ~/ or /."}
      </p>
    {/if}
  {:else}
    <div class="flex min-w-0 max-w-full items-baseline gap-1">
      <span class="shrink-0">{target.destinationProjectId ? "Link to" : "Copy to"}</span>
      <span class="truncate" title={path}>{path}</span>
      <span class="truncate">on {destination}</span>
      <button class={[action, "ml-1"]} type="button" onclick={() => edit(true)}>Change…</button>
    </div>
  {/if}
</div>
