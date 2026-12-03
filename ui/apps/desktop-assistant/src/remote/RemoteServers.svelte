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
    dialog.close();
  }
  async function forget(id: string) {
    // Destroying a window can return before WebKit releases its data store.
    // Native retains the profile and credential until removal succeeds.
    for (let attempt = 0; ; attempt++) {
      try {
        await invoke("remove_remote_server", { id });
        break;
      } catch (reason) {
        if (reason !== "runtime error: failed to remove data store" || attempt >= 4) throw reason;
        await new Promise((resolve) => setTimeout(resolve, 100 * 2 ** attempt));
      }
    }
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
  oncancel={(event) => {
    if (busy) event.preventDefault();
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
      <Button type="button" appearance="ghost" disabled={busy} onclick={() => dialog.close()}
        >Close</Button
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
