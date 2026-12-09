<script lang="ts">
  import { Spinner } from "@camber/components/spinner";
  import { extractErrorMessage } from "../../errors";
  import { primaryPillButtonClass, secondaryPillButtonClass } from "../settings/pillButtonStyles";
  import HostDialog from "./HostDialog.svelte";
  import {
    LOCAL_WORKSPACE_HOST,
    type FederatedProject,
    type HostedWorkspace,
    type WorkspaceHost,
  } from "./federatedProjects";
  import { cloneLabel, cloneSelectionKey, destinationClones } from "./projectLinks";
  import type { RemoteWorkspacesApi } from "./remoteHosts";

  interface Props {
    projects: FederatedProject[];
    remoteHosts: WorkspaceHost[];
    api: RemoteWorkspacesApi;
    preferredWorkspace?: string;
    onOpenLocal: (path: string, imported: boolean) => Promise<void>;
    onTransferred: (destinationId: string) => void;
    onClose: () => void;
  }

  let {
    projects,
    remoteHosts,
    api,
    preferredWorkspace,
    onOpenLocal,
    onTransferred,
    onClose,
  }: Props = $props();

  const workspaces = $derived(projects.flatMap(({ workspaces }) => workspaces));
  const preferred = $derived(
    workspaces.find(({ key }) => key === preferredWorkspace) ??
      workspaces.find(({ host, project }) => host.online && !project.busy) ??
      workspaces[0],
  );
  let selectedSource = $state<string>();
  let source = $derived(
    selectedSource === undefined ? preferred : workspaces.find(({ key }) => key === selectedSource),
  );
  let selectedDestination = $state<string>();
  let destinationId = $derived(selectedDestination ?? source?.host.id ?? LOCAL_WORKSPACE_HOST);
  let destinationOnline = $derived(
    destinationId === LOCAL_WORKSPACE_HOST ||
      remoteHosts.some((host) => host.id === destinationId && host.online),
  );
  let transferring = $derived(source !== undefined && source.host.id !== destinationId);
  const clones = $derived(destinationClones(projects, source, destinationId));
  let selectedClone = $state("");
  const destinationProjectId = $derived(
    (clones.length === 1
      ? clones[0]
      : clones.find((clone) => cloneSelectionKey(clone) === selectedClone)
    )?.project.projectId,
  );
  let status = $state("");
  let error = $state("");
  const attempts = new Map<string, { requestId: string; importedPath?: string }>();

  let refreshRevision = $state(0);
  const sourceHostId = $derived(source?.host.online ? source.host.id : undefined);
  const sourceWorkspaceId = $derived(source?.project.workspaceId);
  const revisionRequest = $derived(
    sourceHostId && sourceWorkspaceId && api.revision
      ? { hostId: sourceHostId, workspaceId: sourceWorkspaceId, api, refreshRevision }
      : undefined,
  );
  type Revision = { branch?: string; commit: string };
  let revisionResult = $state.raw<{
    request: NonNullable<typeof revisionRequest>;
    revision?: Revision;
  }>();
  const revisionResolved = $derived(
    revisionRequest !== undefined && revisionResult?.request === revisionRequest,
  );
  const revision = $derived(revisionResolved ? revisionResult?.revision : undefined);

  $effect(() => {
    const request = revisionRequest;
    if (!request) return;
    let active = true;
    void request.api.revision?.(request.hostId, request.workspaceId).then(
      (result) => {
        if (active) {
          revisionResult = {
            request,
            revision: /^[a-f0-9]{40}(?:[a-f0-9]{24})?$/.test(result?.commit) ? result : undefined,
          };
        }
      },
      () => {
        if (active) revisionResult = { request };
      },
    );
    return () => {
      active = false;
    };
  });

  function workspaceLabel(workspace: HostedWorkspace) {
    const { project, host } = workspace;
    return `${project.nickname || project.name} · ${host.name}${host.online ? "" : " (offline)"} · ${project.path}`;
  }

  async function startConversation(event: SubmitEvent) {
    event.preventDefault();
    if (
      !source?.host.online ||
      source.project.busy ||
      !destinationOnline ||
      (clones.length && !destinationProjectId) ||
      status
    )
      return;

    const { host, project } = source;
    const destination = destinationId;
    const requiresTransfer = host.id !== destination;
    const expectedCommit = revision?.commit;
    if (requiresTransfer && !expectedCommit) return;
    let workspacePath = project.path;
    error = "";
    status = requiresTransfer ? "Transferring workspace…" : "Opening conversation…";
    try {
      if (requiresTransfer) {
        const key = JSON.stringify([
          source.key,
          project.workspaceId,
          expectedCommit,
          destination,
          destinationProjectId,
        ]);
        let attempt = attempts.get(key);
        if (!attempt) {
          attempt = { requestId: crypto.randomUUID() };
          attempts.set(key, attempt);
        }
        if (attempt.importedPath === undefined) {
          const result = await api.transfer({
            sourceHostId: host.id,
            sourcePath: project.path,
            sourceWorkspaceId: project.workspaceId,
            expectedCommit,
            destinationHostId: destination,
            ...(destinationProjectId ? { destinationProjectId } : {}),
            requestId: attempt.requestId,
          });
          attempt.importedPath = result.workspacePath;
          onTransferred(destination);
        }
        workspacePath = attempt.importedPath;
      }

      status = "Opening conversation…";
      if (destination === LOCAL_WORKSPACE_HOST) {
        await onOpenLocal(workspacePath, requiresTransfer);
      } else {
        await api.open(destination, { workspacePath, newChat: true });
      }
      onClose();
    } catch (cause) {
      error = extractErrorMessage(cause, "Could not start the conversation.");
    } finally {
      status = "";
    }
  }
</script>

<HostDialog
  title="New conversation"
  dismissOnBackdrop={!status}
  onClose={() => {
    if (!status) onClose();
  }}
>
  <form class="flex min-w-0 flex-col gap-4 p-4 text-sm" onsubmit={startConversation}>
    <label class="flex min-w-0 flex-col gap-1.5">
      Source workspace
      <select
        class="border-psx-border bg-psx-panel w-full min-w-0 cursor-default rounded-md border px-2 py-1.5"
        value={source?.key ?? ""}
        disabled={!!status}
        onchange={(event) => {
          selectedSource = event.currentTarget.value;
          selectedDestination = undefined;
          selectedClone = "";
          error = "";
        }}
      >
        {#if !source}
          <option value="" disabled>Select a workspace</option>
        {/if}
        {#each projects as project (project.key)}
          <optgroup label={project.project.nickname || project.project.name}>
            {#each project.workspaces as workspace (workspace.key)}
              <option
                value={workspace.key}
                disabled={!workspace.host.online || !!workspace.project.busy}
              >
                {workspaceLabel(workspace)}
              </option>
            {/each}
          </optgroup>
        {/each}
      </select>
    </label>
    {#if source}
      <div class="flex min-w-0 items-start justify-between gap-2 text-xs">
        <p role="status" class="text-psx-foreground-secondary min-w-0 break-words">
          {#if revision}
            {revision.branch ?? "Detached HEAD"} · <code>{revision.commit.slice(0, 8)}</code>
          {:else if revisionRequest && !revisionResolved}
            Checking Git revision…
          {:else}
            Git revision unavailable
          {/if}
        </p>
        {#if transferring && revisionRequest}
          <button
            type="button"
            class="shrink-0 cursor-default underline"
            disabled={!!status || !revisionResolved}
            onclick={() => {
              refreshRevision += 1;
              error = "";
            }}
          >
            Refresh revision
          </button>
        {/if}
      </div>
    {/if}
    <label class="flex min-w-0 flex-col gap-1.5">
      Destination
      <select
        class="border-psx-border bg-psx-panel w-full min-w-0 cursor-default rounded-md border px-2 py-1.5"
        value={destinationId}
        disabled={!!status}
        onchange={(event) => {
          selectedDestination = event.currentTarget.value;
          selectedClone = "";
          error = "";
        }}
      >
        <option value={LOCAL_WORKSPACE_HOST}>This Mac</option>
        {#if !destinationOnline && !remoteHosts.some((host) => host.id === destinationId)}
          <option value={destinationId} disabled>Host unavailable</option>
        {/if}
        {#each remoteHosts as host (host.id)}
          <option value={host.id} disabled={!host.online}>
            {host.name}{host.online ? "" : " (offline)"}
          </option>
        {/each}
      </select>
    </label>
    {#if clones.length > 1}
      <label class="flex min-w-0 flex-col gap-1.5">
        Destination project
        <select
          class="border-psx-border bg-psx-panel w-full min-w-0 cursor-default rounded-md border px-2 py-1.5"
          bind:value={selectedClone}
          disabled={!!status}
        >
          <option value="" disabled>Choose a linked clone</option>
          {#each clones as clone (clone.key)}
            <option value={cloneSelectionKey(clone)}>{cloneLabel(clone)}</option>
          {/each}
        </select>
      </label>
    {:else if clones[0]}
      <p class="text-psx-foreground-secondary break-words text-xs">
        Reuse {cloneLabel(clones[0])}
      </p>
    {/if}
    {#if transferring}
      <p class="text-psx-foreground-secondary text-xs">
        Transfers use the displayed commit from the source’s committed Git HEAD. Uncommitted and
        untracked files stay on the source host.
      </p>
    {/if}
    {#if error}
      <p role="alert" class="text-psx-error-foreground text-xs">{error}</p>
    {/if}
    <div class="flex items-center justify-end gap-2">
      <button type="button" class={secondaryPillButtonClass} disabled={!!status} onclick={onClose}>
        Cancel
      </button>
      <button
        type="submit"
        class={primaryPillButtonClass}
        disabled={!source?.host.online ||
          !!source.project.busy ||
          !destinationOnline ||
          (transferring && !revision) ||
          (clones.length > 1 && !destinationProjectId) ||
          !!status}
      >
        {#if status}
          <Spinner size={12} />
          <span role="status">{status}</span>
        {:else}
          {transferring ? "Transfer and Start" : "Start Conversation"}
        {/if}
      </button>
    </div>
  </form>
</HostDialog>
