// Reactive MobileHostStatus implementation: main.ts mutates it (socket status
// callbacks, the /api/me host name and amberqa worktree identity) and the
// mounted shell re-renders.

import type { MobileAmberQAInstance, MobileHostStatus } from "@amber/assistant";

export interface MutableHostStatus extends MobileHostStatus {
  name: string | null;
  connected: boolean;
  amberqa: MobileAmberQAInstance | null;
}

export function createHostStatus(): MutableHostStatus {
  let name = $state<string | null>(null);
  let connected = $state(false);
  let amberqa = $state<MobileAmberQAInstance | null>(null);
  return {
    get name() {
      return name;
    },
    set name(value) {
      name = value;
    },
    get connected() {
      return connected;
    },
    set connected(value) {
      connected = value;
    },
    get amberqa() {
      return amberqa;
    },
    set amberqa(value) {
      amberqa = value;
    },
  };
}
