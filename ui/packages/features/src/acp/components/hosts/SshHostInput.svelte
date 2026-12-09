<script lang="ts">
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
  let active = $state(-1);
  const listId = `${id}-suggestions`;

  const matches = $derived.by(() => {
    const query = value.trim().toLowerCase();
    if (!query) return suggestions;
    return suggestions.filter((host) =>
      [host.alias, host.hostname, host.user].some((part) => part?.toLowerCase().includes(query)),
    );
  });
  const expanded = $derived(open && matches.length > 0);

  function choose(host: SshHostSuggestion) {
    value = host.alias;
    open = false;
    active = -1;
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
          open = false;
          active = -1;
        }
        break;
    }
  }
</script>

<div class="relative">
  <input
    {id}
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
    class={[inputClass, "font-mono"]}
    onfocus={() => (open = true)}
    onclick={() => (open = true)}
    oninput={() => {
      open = true;
      active = -1;
    }}
    onblur={() => {
      open = false;
      active = -1;
    }}
    {onkeydown}
  />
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
