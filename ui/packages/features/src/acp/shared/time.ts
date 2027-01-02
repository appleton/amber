import {
  formatRelativeTime as baseFormatRelativeTime,
  sleep,
  withTimeout,
} from "@camber/components/assistant-ui";

export { sleep, withTimeout };

export function formatRelativeTimeWithoutAgo(
  timestamp: Parameters<typeof baseFormatRelativeTime>[0],
): string {
  return baseFormatRelativeTime(timestamp).replace(/\s+ago$/i, "");
}

// Web fallback. The desktop host can apply additional macOS format overrides.
const shortTime = new Intl.DateTimeFormat(undefined, { timeStyle: "short" });
const localDate = new Intl.DateTimeFormat();

export function formatConversationTime(timestamp: string, now = new Date()): string {
  const date = new Date(timestamp);
  if (Number.isNaN(date.getTime())) return "";
  return date.toDateString() === now.toDateString()
    ? shortTime.format(date)
    : localDate.format(date);
}

export type ConversationTimeLabel = { label: string; title: string };
export type ConversationTimeHost = {
  formatConversationTimes(timestamps: number[]): Promise<ConversationTimeLabel[]>;
};

// All rows mounted or refreshed in one render share a single native call.
export function batchConversationTimes(host: ConversationTimeHost) {
  let batch: { timestamps: number[]; result: Promise<ConversationTimeLabel[]> } | undefined;
  return async (timestamp: number): Promise<ConversationTimeLabel | undefined> => {
    if (!batch) {
      const timestamps: number[] = [];
      const result = Promise.resolve().then(() => {
        batch = undefined;
        return host.formatConversationTimes(timestamps);
      });
      batch = { timestamps, result };
    }
    const index = batch.timestamps.push(timestamp) - 1;
    try {
      return (await batch.result)?.[index];
    } catch {
      return undefined;
    }
  };
}
