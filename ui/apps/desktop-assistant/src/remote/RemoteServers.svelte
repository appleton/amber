<script lang="ts">
  import { invoke } from "@tauri-apps/api/core";
  import { Button } from "@camber/components/button";
  import { onMount } from "svelte";

  interface Profile {
    id: string;
    name: string;
    url: string;
  }
  let { onclose }: { onclose: () => void } = $props();
  let dialog: HTMLDialogElement;
  let profiles = $state<Profile[]>([]);
  let name = $state("");
  let url = $state("");
  let certificates = $state<FileList>();
  let code = $state("");
  let busy = $state(false);
  let error = $state("");

  // Matches the shared modal exit (modalPanel in @camber/components): the
  // dialog fades and lifts, then closes.
  const CLOSE_MS = 160;
  let closing = $state(false);
  function closeAnimated() {
    if (closing) return;
    if (matchMedia?.("(prefers-reduced-motion: reduce)").matches) {
      dialog.close();
      return;
    }
    closing = true;
    setTimeout(() => {
      dialog.close();
      closing = false;
    }, CLOSE_MS);
  }

  async function perform(action: () => Promise<void>) {
    if (busy) return;
    busy = true;
    error = "";
    try {
      await action();
    } catch (reason) {
      error = String(reason);
    } finally {
      busy = false;
    }
  }
  async function reload() {
    profiles = await invoke<Profile[]>("list_remote_servers");
  }
  async function open(id: string) {
    await invoke("open_remote_server", { id });
    closeAnimated();
  }
  async function forget(id: string) {
    await invoke("remove_remote_server", { id });
    await reload();
  }
  async function enroll() {
    const caPem = await certificates?.item(0)?.text();
    const profile = await invoke<Profile>("enroll_remote_server", { name, url, code, caPem });
    code = "";
    await reload();
    await open(profile.id);
  }
  onMount(() => {
    dialog.showModal();
    void perform(reload);
  });
</script>

<dialog
  bind:this={dialog}
  class:closing
  oncancel={(event) => {
    // Escape: play the exit animation rather than vanishing.
    event.preventDefault();
    if (!busy) closeAnimated();
  }}
  {onclose}
  aria-labelledby="remote-server-title"
>
  <h2 id="remote-server-title">Open Remote Server</h2>
  {#each profiles as profile (profile.id)}
    <div class="server">
      <div><strong>{profile.name}</strong><small>{profile.url}</small></div>
      <Button disabled={busy} onclick={() => perform(() => open(profile.id))}>Open</Button>
      <Button appearance="ghost" disabled={busy} onclick={() => perform(() => forget(profile.id))}
        >Forget</Button
      >
    </div>
  {/each}
  <form
    onsubmit={(event) => {
      event.preventDefault();
      void perform(enroll);
    }}
  >
    <label
      >Server URL<input
        type="url"
        bind:value={url}
        required
        placeholder="https://machine.tailnet.ts.net:8737"
      /></label
    >
    <label>Server name<input bind:value={name} required maxlength="128" /></label>
    <label
      >One-time code<input
        type="password"
        bind:value={code}
        required
        autocomplete="one-time-code"
      /></label
    >
    <details>
      <summary>Private certificate authority</summary>
      <label
        >Trusted CA certificate (PEM)<input
          type="file"
          accept=".crt,.pem"
          bind:files={certificates}
        /></label
      >
    </details>
    {#if error}<p role="alert">{error}</p>{/if}
    <footer>
      <Button type="button" appearance="ghost" disabled={busy} onclick={closeAnimated}>Close</Button
      >
      <Button type="submit" disabled={busy}>Connect</Button>
    </footer>
  </form>
</dialog>

<style>
  dialog {
    margin: auto;
    width: min(26rem, 92vw);
    max-height: 85vh;
    overflow: auto;
    border: 1px solid var(--vscode-panel-border);
    border-radius: 0.75rem;
    padding: 1.25rem;
    color: var(--vscode-foreground);
    background: var(--vscode-editor-background);
  }
  dialog::backdrop {
    background: #0006;
  }
  /* Enter and leave like the shared modal transitions (modalPanel and
     modalBackdrop in @camber/components): fade in while settling down 12px,
     then reverse, faster. */
  dialog[open] {
    animation: remote-servers-in 220ms cubic-bezier(0.33, 1, 0.68, 1);
  }
  dialog[open]::backdrop {
    animation: remote-servers-fade-in 220ms cubic-bezier(0.33, 1, 0.68, 1);
  }
  dialog.closing {
    animation: remote-servers-out 160ms cubic-bezier(0.32, 0, 0.67, 0) forwards;
  }
  dialog.closing::backdrop {
    animation: remote-servers-fade-out 160ms cubic-bezier(0.32, 0, 0.67, 0) forwards;
  }
  @media (prefers-reduced-motion: reduce) {
    dialog[open],
    dialog.closing {
      animation-name: remote-servers-fade-in;
    }
  }
  @keyframes remote-servers-in {
    from {
      opacity: 0;
      transform: translateY(-12px);
    }
  }
  @keyframes remote-servers-out {
    to {
      opacity: 0;
      transform: translateY(-12px);
    }
  }
  @keyframes remote-servers-fade-in {
    from {
      opacity: 0;
    }
  }
  @keyframes remote-servers-fade-out {
    to {
      opacity: 0;
    }
  }
  h2 {
    font-size: 1.1rem;
    font-weight: 600;
    margin-bottom: 1rem;
  }
  label,
  small {
    display: block;
  }
  label {
    margin-top: 0.8rem;
  }
  input {
    display: block;
    width: 100%;
    padding: 0.4rem 0.5rem;
    margin-top: 0.2rem;
    border: 1px solid var(--vscode-input-border, var(--vscode-panel-border));
    border-radius: 0.25rem;
    background: var(--vscode-input-background);
  }
  footer,
  .server {
    display: flex;
    align-items: center;
    gap: 0.5rem;
  }
  footer {
    justify-content: flex-end;
    margin-top: 1rem;
  }
  .server {
    padding: 0.5rem 0;
    border-bottom: 1px solid var(--vscode-panel-border);
  }
  .server div {
    flex: 1;
    min-width: 0;
    overflow-wrap: anywhere;
  }
  p {
    color: var(--vscode-errorForeground);
    margin-top: 0.5rem;
  }
</style>
