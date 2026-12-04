<script lang="ts">
  import Icon from "@camber/components/icon";
  import { ZigZagError } from "@camber/components/zigzag-error";
  import { appState } from "../../hostAdapter";
  import Button from "../ui/CamberButton.svelte";
  import { formatACPError, formatACPErrorSummary, type ACPRequestError } from "../../errors";

  interface Props {
    error: ACPRequestError;
    isStreaming?: boolean;
    prefix?: string;
    buttonLabel?: string;
    onRetry?: () => void;
  }

  let {
    error,
    isStreaming = false,
    prefix = "Could not send prompt",
    buttonLabel = "Retry",
    onRetry,
  }: Props = $props();

  const { customUI } = $appState.environment.capabilities;
  const theme = customUI ? "web" : "app";

  const formatted = $derived(formatACPError(error, { prefix }));
  // Agent startup output may itself end in JSON. Keep the subprocess diagnostic
  // intact while retaining the compact presentation of upstream HTTP responses.
  const errorMessage = $derived(
    /acpproxy: initialize|subprocess stderr/i.test(formatted)
      ? formatted
      : formatACPErrorSummary(error, { prefix }),
  );
</script>

<div class="flex flex-col items-start gap-2">
  <ZigZagError
    {theme}
    variant="error"
    message={errorMessage}
    title={formatted !== errorMessage ? formatted : undefined}
    class="min-w-0 select-text whitespace-pre-wrap break-words [overflow-wrap:anywhere]"
    data-testid="error-message"
  />
  {#if onRetry}
    <Button
      appearance="secondary"
      onclick={() => onRetry?.()}
      disabled={isStreaming}
      data-testid="retry-tool-button"
      class="error-message-button"
    >
      {#snippet prefix()}
        <Icon aria-hidden="true" name="regenerate" />
      {/snippet}
      {buttonLabel}
    </Button>
  {/if}
</div>

<style lang="postcss">
  :global(body.web-app .error-message-button) {
    @apply border-(--color-mono-300) bg-(--color-mono-100) text-(--color-mono-700) hover:border-(--color-mono-400) hover:bg-(--color-mono-200) active:border-(--color-mono-500) active:bg-(--color-mono-300) transition-all duration-150;
  }
</style>
