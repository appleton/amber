import { formatRelativeTime } from "@camber/components/assistant-ui";
import type { GitHubCheckRun } from "../../github/githubStatus";

const outcomes = {
  failure: ["failing", "Failed"],
  pending: ["in progress", "In progress"],
  queued: ["queued", "Queued"],
  cancelled: ["cancelled", "Cancelled"],
  skipped: ["skipped", "Skipped"],
  neutral: ["neutral", "Neutral"],
  success: ["successful", "Successful"],
};
type CheckStatus = keyof typeof outcomes;

function groupFor(run: GitHubCheckRun): CheckStatus {
  switch ((run.conclusion || run.status).toLowerCase()) {
    case "failure":
    case "error":
    case "timed_out":
    case "action_required":
    case "startup_failure":
    case "stale":
      return "failure";
    case "completed":
    case "success":
      return "success";
    case "skipped":
      return "skipped";
    case "neutral":
      return "neutral";
    case "cancelled":
      return "cancelled";
    case "queued":
    case "waiting":
    case "expected":
      return "queued";
    default:
      return "pending";
  }
}

export function checkGroups(runs: GitHubCheckRun[]) {
  const grouped = new Map<CheckStatus, GitHubCheckRun[]>();
  for (const run of runs) {
    const status = groupFor(run);
    const group = grouped.get(status) ?? [];
    group.push(run);
    grouped.set(status, group);
  }
  return (Object.keys(outcomes) as CheckStatus[]).flatMap((status) => {
    const entries = grouped.get(status);
    if (!entries) return [];
    const count = entries.length;
    const noun = count === 1 ? "check" : "checks";
    const adjective = outcomes[status][0];
    const title =
      status === "pending" ? `${count} ${noun} in progress` : `${count} ${adjective} ${noun}`;
    entries.sort(
      (a, b) => (a.workflow ?? "").localeCompare(b.workflow ?? "") || a.name.localeCompare(b.name),
    );
    return [{ status, title, runs: entries }];
  });
}

export function checkTiming(run: GitHubCheckRun, status: CheckStatus) {
  const label = outcomes[status][1];
  const start = Date.parse(run.startedAt ?? "");
  const end = Date.parse(run.completedAt ?? "");
  if (!Number.isFinite(end)) return label;
  if (status === "skipped" || !Number.isFinite(start) || start > end)
    return `${label} ${formatRelativeTime(end)}`;
  const seconds = Math.floor((end - start) / 1000);
  const duration = seconds < 60 ? `${seconds}s` : `${Math.floor(seconds / 60)}m`;
  return `${label} in ${duration}`;
}

export function runLink(run: GitHubCheckRun, prUrl: string) {
  return (
    [run.permalink, run.url].find((url) => url && /^https?:\/\//i.test(url)) || `${prUrl}/checks`
  );
}

export function openedLabel(createdAt?: string, now = new Date()) {
  if (!createdAt) return "";
  const date = new Date(createdAt);
  if (!Number.isFinite(date.getTime())) return "";
  // Compare local calendar dates, including across daylight saving changes.
  const day = (d: Date) => Date.UTC(d.getFullYear(), d.getMonth(), d.getDate());
  const days = (day(now) - day(date)) / 86_400_000;
  if (days <= 0) return "opened today";
  if (days === 1) return "opened yesterday";
  if (days < 7) return `opened ${days} days ago`;
  return (
    "opened on " +
    date.toLocaleDateString("en", {
      month: "short",
      day: "numeric",
      year: date.getFullYear() !== now.getFullYear() ? "numeric" : undefined,
    })
  );
}
