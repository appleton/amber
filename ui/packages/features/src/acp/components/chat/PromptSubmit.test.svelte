<script lang="ts">
  import { untrack } from "svelte";

  interface Props {
    value?: string;
    onValueChange?: (value: string) => void;
    onSubmit?: (value: string) => unknown;
    onSubmitNow?: (value: string) => unknown;
  }

  let { value: draftValue = "", onValueChange, onSubmit, onSubmitNow }: Props = $props();
  let value = $state(untrack(() => draftValue));

  export function focus(): boolean {
    return true;
  }

  export function restore(next: string): void {
    value = next;
  }

  export const menus = {
    push: (_value: string) => void _value,
  };

  export function submit(callback = onSubmit): void {
    if (callback?.(value) === false) return;
    clear();
  }

  export function clear() {
    value = "";
    onValueChange?.("");
  }
</script>

<input
  data-testid="prompt-input"
  {value}
  oninput={(event) => {
    value = event.currentTarget.value;
    onValueChange?.(value);
  }}
/>
<button type="button" aria-label="Submit" disabled={!value} onclick={() => submit()}>Submit</button>
<button
  type="button"
  aria-label="Interrupt & Send Now"
  disabled={!value}
  onclick={() => submit(onSubmitNow)}>Interrupt & Send Now</button
>
