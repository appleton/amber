<script lang="ts" module>
  import { getContext, setContext } from "svelte";

  // Pane interaction state belongs to the view. Two panes can show the same session.
  // Provide reactive getters so focus changes don't require remounting descendants.
  interface PaneContext {
    readonly isVisible: boolean;
    readonly shortcutsActive: boolean;
    readonly promptTarget: boolean;
    readonly markReadWhenVisible: boolean;
  }

  const key = Symbol("pane");

  export function getPaneContext(): PaneContext {
    // Standalone controls and stories own their shortcuts by default.
    return (
      getContext<PaneContext | undefined>(key) ?? {
        isVisible: true,
        shortcutsActive: true,
        promptTarget: true,
        markReadWhenVisible: true,
      }
    );
  }
</script>

<script lang="ts">
  import type { Snippet } from "svelte";

  interface Props {
    isActiveConversation: boolean;
    isSelected: boolean;
    isFocused: boolean;
    isSurfaceVisible: boolean;
    children: Snippet;
  }

  let { isActiveConversation, isSelected, isFocused, isSurfaceVisible, children }: Props = $props();

  // File inserts still target the active chat when a file split owns focus.
  const promptTarget = $derived(isActiveConversation && isSelected);

  const visible = $derived(isSelected && isSurfaceVisible);
  setContext<PaneContext>(key, {
    get isVisible() {
      return visible;
    },
    get shortcutsActive() {
      return promptTarget && isFocused;
    },
    get promptTarget() {
      return promptTarget;
    },
    get markReadWhenVisible() {
      return visible;
    },
  });
</script>

{@render children()}
