<script lang="ts">
  import type { Snippet } from "svelte";
  import type { FirstPromptSubmission } from "../hosts/firstPromptRouter";
  import PromptConfigControls from "./menus/config/PromptConfigControls.svelte";

  interface Props {
    onInterrupt?: () => void;
    onSubmit?: (value: string) => void;
    onRouteFirstSubmit?: (submission: FirstPromptSubmission) => Promise<void | false>;
    remoteAgent?: { id?: string };
    submitDisabled?: boolean;
    disabled?: boolean;
    draftKey?: string | null;
    showConfigControls?: boolean;
    promptBanners?: Snippet;
    promptCommandItems?: Snippet;
  }

  let {
    onInterrupt,
    onSubmit,
    onRouteFirstSubmit,
    remoteAgent,
    submitDisabled = false,
    disabled = false,
    draftKey = null,
    showConfigControls = true,
    promptBanners,
    promptCommandItems,
  }: Props = $props();

  async function submit() {
    if (onRouteFirstSubmit && remoteAgent?.id) {
      try {
        await onRouteFirstSubmit({
          text: "hello",
          content: [{ type: "text", text: "hello" }],
          agentServer: remoteAgent.id,
          config: {},
        });
      } catch {
        // The real prompt handles the rejection and keeps the draft.
      }
    } else onSubmit?.("hello");
  }
</script>

<div data-testid="prompt-mock-root">
  {@render promptBanners?.()}
  {@render promptCommandItems?.()}
  <div data-testid="prompt-session-key">{draftKey}</div>
  <div data-testid="prompt-config-controls-visibility">
    {showConfigControls ? "visible" : "hidden"}
  </div>
  {#if showConfigControls}
    <PromptConfigControls />
  {/if}
  <div
    data-testid="prompt-input"
    role="textbox"
    aria-label="Prompt"
    aria-disabled={disabled}
    contenteditable={disabled ? "false" : "true"}
  ></div>
  <button type="button" onclick={onInterrupt}>Stop</button>
  <button type="button" aria-label="Submit" disabled={disabled || submitDisabled} onclick={submit}
    >Submit</button
  >
</div>
