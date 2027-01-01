import { createContext } from "svelte";
import type { SubagentReference, SubagentTranscriptIndex } from "../../subagents";

export type SubagentTranscriptNavigation = {
  index?: () => SubagentTranscriptIndex | undefined;
  open(reference: SubagentReference, conversationId?: string | null): void;
};

const [getSubagentTranscriptNavigation, setSubagentTranscriptNavigation] =
  createContext<SubagentTranscriptNavigation>();

export function getOptionalSubagentTranscriptNavigation():
  | SubagentTranscriptNavigation
  | undefined {
  try {
    return getSubagentTranscriptNavigation();
  } catch {
    return undefined;
  }
}

export { setSubagentTranscriptNavigation };
