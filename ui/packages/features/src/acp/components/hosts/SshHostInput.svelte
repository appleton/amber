<script lang="ts">
  import Icon from "@camber/components/icon";
  import { tick } from "svelte";
  import { sshHostAddress, sshHostKey, type SshHostSuggestion } from "./remoteHosts";

  // A free-form SSH destination plus an "Autofill" link beside it that
  // lists every ~/.ssh/config alias with the user, host and key OpenSSH
  // resolves it to. The list opens only from the link, never from typing.
  interface Props {
    id: string;
    value: string;
    suggestions: SshHostSuggestion[];
    inputClass: string;
    describedBy?: string;
  }

  let { id, value = $bindable(), suggestions, inputClass, describedBy }: Props = $props();

  let open = $state(false);
  let active = $state(0);
  let input = $state<HTMLInputElement>();
  let list = $state<HTMLUListElement>();
  const listId = `${id}-ssh-config`;

  async function toggle() {
    if (open) {
      open = false;
      return;
    }
    const current = suggestions.findIndex((host) => host.alias === value.trim());
    active = Math.max(current, 0);
    open = true;
    await tick();
    list?.focus();
    scrollToActive();
  }

  function close({ refocus = false } = {}) {
    open = false;
    if (refocus) input?.focus();
  }

  function choose(host: SshHostSuggestion) {
    value = host.alias;
    close({ refocus: true });
  }

  function scrollToActive() {
    document.getElementById(`${listId}-${active}`)?.scrollIntoView({ block: "nearest" });
  }

  function onkeydown(event: KeyboardEvent) {
    const last = suggestions.length - 1;
    switch (event.key) {
      case "ArrowDown":
        active = active >= last ? 0 : active + 1;
        break;
      case "ArrowUp":
        active = active <= 0 ? last : active - 1;
        break;
      case "Home":
        active = 0;
        break;
      case "End":
        active = last;
        break;
      case "Enter":
      case " ":
        if (suggestions[active]) choose(suggestions[active]);
        break;
      case "Escape":
        // Close the list without also closing the dialog.
        event.stopPropagation();
        close({ refocus: true });
        break;
      default:
        return;
    }
    event.preventDefault();
    scrollToActive();
  }
</script>

<div class="relative flex min-w-0 items-center gap-3">
  <input
    {id}
    bind:this={input}
    bind:value
    aria-describedby={describedBy}
    placeholder="user@hostname"
    required
    spellcheck="false"
    autocorrect="off"
    autocapitalize="off"
    autocomplete="off"
    data-initial-focus
    class={[inputClass, "min-w-0 flex-1 font-mono"]}
  />
  {#if suggestions.length > 0}
    <button
      type="button"
      aria-haspopup="listbox"
      title="Fill in a host from your SSH config"
      aria-controls={listId}
      aria-expanded={open}
      class="text-psx-foreground-secondary hover:text-psx-foreground-primary outline-hidden focus-visible:outline-psx-focus -mx-0.5 flex shrink-0 cursor-default items-center gap-0.5 rounded-[4px] px-0.5 text-[12px]/[16px] focus-visible:outline-2"
      onmousedown={(event) => {
        // Let the click toggle the list instead of the list's blur closing it first.
        if (open) event.preventDefault();
      }}
      onclick={toggle}
    >
      Autofill
      <Icon name="chevron" size={12} aria-hidden="true" />
    </button>
    <ul
      bind:this={list}
      id={listId}
      role="listbox"
      aria-label="SSH config hosts"
      aria-activedescendant={open ? `${listId}-${active}` : undefined}
      tabindex="-1"
      hidden={!open}
      class="border-psx-border bg-psx-editor-background shadow-overlay dark:shadow-overlay-dark outline-hidden absolute inset-x-0 top-full z-10 mt-1 max-h-60 overflow-y-auto rounded-lg border p-1"
      {onkeydown}
      onfocusout={(event) => {
        if (!list?.contains(event.relatedTarget as Node | null)) close();
      }}
    >
      {#each suggestions as host, index (host.alias)}
        {@const selected = open && index === active}
        <!-- Keyboard selection is handled by the listbox (aria-activedescendant). -->
        <!-- svelte-ignore a11y_click_events_have_key_events -->
        <li
          id="{listId}-{index}"
          role="option"
          aria-selected={selected}
          class={[
            "flex min-w-0 cursor-default flex-col gap-0.5 rounded-md px-2.5 py-1.5",
            selected && "bg-psx-menu-hover-background",
          ]}
          onmousedown={(event) => event.preventDefault()}
          onclick={() => choose(host)}
          onmousemove={() => (active = index)}
        >
          <span
            class="text-psx-foreground-primary truncate font-mono text-[13px]/[18px] font-medium"
            >{host.alias}</span
          >
          <span
            class="text-psx-foreground-secondary flex min-w-0 gap-1.5 font-mono text-[11px]/[15px]"
          >
            <span class="truncate">{sshHostAddress(host)}</span>
            <span aria-hidden="true">·</span>
            <span class="truncate" title={host.identityFiles.join("\n") || undefined}
              >{sshHostKey(host)}</span
            >
            {#if host.proxyJump}
              <span aria-hidden="true">·</span>
              <span class="truncate">via {host.proxyJump}</span>
            {/if}
          </span>
        </li>
      {/each}
    </ul>
  {/if}
</div>
