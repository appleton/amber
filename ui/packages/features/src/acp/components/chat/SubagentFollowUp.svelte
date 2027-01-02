<script lang="ts">
  import Icon from "@camber/components/icon";
  import { getUnknownErrorMessage } from "@camber/lib/errors";
  import { getACPChatSessionScope } from "../../features/ChatSessionScope.svelte";
  import { followUpRequest } from "../../subagentFollowUp";
  import type { SubagentReference } from "../../subagents";

  let {
    child,
    missingPrompt,
    onAccepted,
  }: { child: SubagentReference; missingPrompt: boolean; onAccepted: () => void } = $props();
  const parent = getACPChatSessionScope();
  let draft = $state("");
  let sending = $state(false);
  let error = $state("");
  let input: HTMLTextAreaElement;
  const busy = $derived(parent.isPrompting || parent.isRemoteWorking);
  const disabled = $derived(
    sending ||
      (!busy && parent.isSending) ||
      !parent.hasSession ||
      parent.isReadOnly ||
      parent.hasPendingHandoff ||
      parent.sessionLoadState.status !== "success" ||
      (busy && !parent.canEnqueuePrompt),
  );

  async function submit() {
    if (disabled || !draft.trim()) return;
    const text = followUpRequest(child, draft.trim());
    sending = true;
    error = "";
    try {
      if (busy) {
        const accepted = await parent.enqueuePrompt({
          text,
          content: [{ type: "text", text }],
          cwd: parent.activeWorkspaceCwd ?? "",
        });
        if (!accepted)
          throw new Error(parent.promptError?.error.message ?? "Could not queue follow-up.");
      } else if (!(await parent.sendFollowUp(text))) {
        throw new Error(parent.promptError?.error.message ?? "Could not send follow-up.");
      }
      draft = "";
      onAccepted();
    } catch (reason) {
      error = getUnknownErrorMessage(reason);
    } finally {
      sending = false;
    }
  }
</script>

<div class="mx-auto w-full max-w-3xl shrink-0 px-4 pb-4 pt-2">
  <div
    class="border-psx-border bg-psx-input-background focus-within:border-psx-focus rounded-2xl border p-3 shadow-sm"
  >
    <textarea
      bind:this={input}
      aria-label="Follow up with {child.title}"
      placeholder="Follow up with {child.title}…"
      rows="1"
      class="text-psx-input-foreground placeholder:text-psx-input-placeholder-foreground field-sizing-content block max-h-36 min-h-8 w-full resize-none bg-transparent text-sm outline-none"
      bind:value={draft}
      readonly={sending}
      onkeydown={(event) => {
        if (event.key !== "Enter" || event.shiftKey || event.isComposing) return;
        event.preventDefault();
        void submit();
      }}
    ></textarea>
    <div class="text-psx-foreground-secondary mt-1 flex flex-wrap items-center gap-2 text-xs">
      <span>{busy && parent.canEnqueuePrompt ? "Queue via parent" : "Via parent conversation"}</span
      >
      {#if missingPrompt && !draft}
        <button
          type="button"
          class="text-psx-link cursor-default hover:underline"
          title="The original prompt is unavailable. Draft a request for a summary."
          onclick={() => {
            draft =
              "What was your original assignment? Please summarise it briefly without doing more work.";
            input.focus();
          }}>Ask for task summary</button
        >
      {/if}
      <button
        type="button"
        class="bg-psx-button-primary-background text-psx-button-primary-foreground ml-auto grid size-7 cursor-default place-items-center rounded-full disabled:opacity-40"
        disabled={disabled || !draft.trim()}
        aria-label={busy && parent.canEnqueuePrompt ? "Queue follow-up" : "Send follow-up"}
        onclick={submit}><Icon name="send" size={16} /></button
      >
    </div>
  </div>
  {#if error}<p class="text-psx-error-foreground mt-1 text-xs" role="alert">{error}</p>{/if}
</div>
