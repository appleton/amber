import type { InitializeResponse } from "@agentclientprotocol/sdk";

// Keep in sync with methods.ACPUserMessageSteerMetaKey. The helper stamps
// relayed steer messages with this so every connected surface can keep them
// inside the active turn instead of treating them as a new prompt.
export const ACP_USER_MESSAGE_STEER_META_KEY = "camber/steer";
export type ACPSteerOutcome = "injected" | "failed" | "promptRequired" | "startedNewTurn";

export function supportsSessionSteering(response: InitializeResponse | null): boolean {
  const steering = response?._meta?.steering;
  return (
    typeof steering === "object" &&
    steering !== null &&
    "supported" in steering &&
    steering.supported === true
  );
}
