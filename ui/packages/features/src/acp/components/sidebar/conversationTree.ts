// Rendering and ⌘1–9 shortcuts must agree on which conversations are visible.
export function sliceVisibleSessions<T>(
  sessions: readonly T[],
  limit: number,
  shouldKeep: (session: T) => boolean,
): T[] {
  return sessions.filter((session, index) => index < limit || shouldKeep(session));
}

export function needsAttention(state: {
  selected?: boolean;
  working?: boolean;
  waitingForUser?: boolean;
  unread?: boolean;
}): boolean {
  return Boolean(state.selected || state.working || state.waitingForUser || state.unread);
}
