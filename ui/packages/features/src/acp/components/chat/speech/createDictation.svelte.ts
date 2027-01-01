import { getKeybindingService } from "../../../../keybindings";
import { getHostScope } from "../../../hostScope";
import { getPaneContext } from "../PaneProvider.svelte";
import { SpeechRecorder } from "./recorder";
import { getVoiceInputStore, type DictationSink } from "./voiceInputStore.svelte";

interface Options {
  disabled?: () => boolean;
  // A transient field owns a sink only for the lifetime of that selection.
  selectionId?: () => string | undefined;
  focused?: () => boolean;
  insert: (text: string | null) => void;
}

export function createDictation(options: Options) {
  const store = getVoiceInputStore(getHostScope());
  const pane = getPaneContext();
  const keys = getKeybindingService();
  const supported = SpeechRecorder.supported();
  const disabled = $derived(!!options.disabled?.());
  const target = $derived.by((): DictationSink | undefined => {
    if (!supported || disabled) return;
    const id = options.selectionId?.();
    if (options.selectionId && !id) return;
    return {
      active: () => pane.shortcutsActive && (options.focused?.() ?? true),
      onDictationEnd(text) {
        if (id === options.selectionId?.()) options.insert(text);
      },
    };
  });

  $effect(() => {
    if (target) return store.registerSink(target);
  });
  // Only the prompt installs the pane shortcut. Its recipient is resolved at
  // keydown, unlike a button click which already identifies its recipient.
  $effect(() => {
    if (options.selectionId || !target || !pane.shortcutsActive) return;
    return keys?.register("toggleDictation", () => void store.activate());
  });

  const phase = $derived(store.phaseFor(target));
  return {
    store,
    supported,
    get phase() {
      return phase;
    },
    get busy() {
      return !!target && store.owns(target);
    },
    get disabled() {
      return !target || store.busyWithAnother(target);
    },
    async activate() {
      if (target) await store.activate(target);
    },
    readLevel: () => store.inputLevel(),
    readStartedAt: () => store.recordingStartedAt,
  };
}

export type Dictation = ReturnType<typeof createDictation>;
