<script lang="ts" module>
  import { getContext, setContext } from "svelte";

  // Pane interaction state belongs to the view. Two panes can show the same session.
  // Provide reactive getters so focus changes don't require remounting descendants.
  interface PaneContext {
    readonly shortcutsActive: boolean;
  }

  const key = Symbol("pane");

  export function getPaneContext(): PaneContext {
    // Standalone controls and stories own their shortcuts by default.
    return getContext<PaneContext | undefined>(key) ?? { shortcutsActive: true };
  }
</script>

<script lang="ts">
  import type { Snippet } from "svelte";

  interface Props {
    isActiveConversation: boolean;
    isSelected: boolean;
    isFocused: boolean;
    children: Snippet;
  }

  let { isActiveConversation, isSelected, isFocused, children }: Props = $props();

  setContext<PaneContext>(key, {
    get shortcutsActive() {
      return isActiveConversation && isSelected && isFocused;
    },
  });
</script>

{@render children()}
