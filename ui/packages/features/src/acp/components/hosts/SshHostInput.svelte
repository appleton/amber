<script lang="ts">
  import Icon from "@camber/components/icon";
  import { sshHostAddress, sshHostKey, type SshHostSuggestion } from "./remoteHosts";

  // A free-form SSH destination with a dropdown of ~/.ssh/config aliases.
  // Each suggestion shows the user, host and key OpenSSH resolves it to, so
  // it is clear what Amber will connect with before setup starts.
  interface Props {
    id: string;
    value: string;
    suggestions: SshHostSuggestion[];
    inputClass: string;
    describedBy?: string;
  }

  let { id, value = $bindable(), suggestions, inputClass, describedBy }: Props = $props();

  let open = $state(false);
  // Opened from the dropdown button: list every host, not just matches.
  let showAll = $state(false);
  let input = $state<HTMLInputElement>();
  let active = $state(-1);
  const listId = `${id}-suggestions`;

  const matches = $derived.by(() => {
    const query = value.trim().toLowerCase();
    if (!query || showAll) return suggestions;
    return suggestions.filter((host) =>
      [host.alias, host.hostname, host.user].some((part) => part?.toLowerCase().includes(query)),
    );
  });
  const expanded = $derived(open && matches.length > 0);

  function choose(host: SshHostSuggestion) {
    value = host.alias;
    close();
  }

  function close() {
    open = false;
    showAll = false;
    active = -1;
  }

  function toggle() {
    input?.focus();
    if (expanded) {
      close();
      return;
    }
    showAll = true;
    open = true;
    active = suggestions.findIndex((host) => host.alias === value.trim());
  }

  function move(step: number) {
    if (!expanded) {
      open = true;
      active = step > 0 ? 0 : matches.length - 1;
      return;
    }
    active = (active + step + matches.length) % matches.length;
    document.getElementById(`${listId}-${active}`)?.scrollIntoView({ block: "nearest" });
  }

  function onkeydown(event: KeyboardEvent) {
    switch (event.key) {
      case "ArrowDown":
        event.preventDefault();
        move(1);
        break;
      case "ArrowUp":
        event.preventDefault();
        move(-1);
        break;
      case "Enter":
        if (expanded && matches[active]) {
          event.preventDefault();
          choose(matches[active]);
        }
        break;
      case "Escape":
        // Close the dropdown without also closing the dialog.
        if (expanded) {
          event.stopPropagation();
          close();
        }
        break;
    }
  }
</script>

<div class="relative">
  <div class="flex min-w-0 items-stretch gap-2">
    <input
      {id}
      bind:this={input}
      bind:value
      role="combobox"
      aria-autocomplete="list"
      aria-expanded={expanded}
      aria-controls={listId}
      aria-activedescendant={expanded && active >= 0 ? `${listId}-${active}` : undefined}
      aria-describedby={describedBy}
      placeholder="user@hostname"
      required
      spellcheck="false"
      autocorrect="off"
      autocapitalize="off"
      autocomplete="off"
      data-initial-focus
      class={[inputClass, "min-w-0 flex-1 font-mono"]}
      oninput={() => {
        open = true;
        showAll = false;
        active = -1;
      }}
      onblur={close}
      {onkeydown}
    />
    {#if suggestions.length > 0}
      <!-- Focus stays in the field so the arrow keys move through the list. -->
      <button
        type="button"
        aria-controls={listId}
        aria-expanded={expanded}
        class="border-psx-border bg-psx-panel text-psx-foreground-primary hover:bg-psx-chrome-hover outline-hidden focus-visible:outline-psx-focus flex shrink-0 cursor-default items-center gap-1.5 whitespace-nowrap rounded-[6px] border pl-3 pr-2 text-[13px]/[18px] focus-visible:outline-2"
        onmousedown={(event) => event.preventDefault()}
        onclick={toggle}
      >
        Auto Fill from SSH Config
        <Icon name="chevron" size={14} class="text-psx-icon" aria-hidden="true" />
      </button>
    {/if}
  </div>
  <ul
    id={listId}
    role="listbox"
    aria-label="SSH config hosts"
    hidden={!expanded}
    class="border-psx-border bg-psx-editor-background shadow-overlay dark:shadow-overlay-dark absolute inset-x-0 top-full z-10 mt-1 max-h-60 overflow-y-auto rounded-lg border p-1"
  >
    {#each matches as host, index (host.alias)}
      {@const selected = index === active}
      <!-- Keyboard selection goes through the combobox input (aria-activedescendant). -->
      <!-- svelte-ignore a11y_click_events_have_key_events -->
      <li
        id="{listId}-{index}"
        role="option"
        aria-selected={selected}
        class={[
          "flex min-w-0 cursor-default flex-col gap-0.5 rounded-md px-2.5 py-1.5",
          selected ? "bg-psx-menu-hover-background" : "hover:bg-psx-menu-hover-background",
        ]}
        onmousedown={(event) => event.preventDefault()}
        onclick={() => choose(host)}
        onmousemove={() => (active = index)}
      >
        <span class="text-psx-foreground-primary truncate font-mono text-[13px]/[18px] font-medium"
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
</div>
