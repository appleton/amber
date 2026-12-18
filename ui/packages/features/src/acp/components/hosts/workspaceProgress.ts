export interface WorkspaceProgressEvent {
  stage: "check" | "transfer" | "create" | "setup";
  output: string;
}

export interface WorkspaceTransferProgress {
  stage: WorkspaceProgressEvent["stage"] | "open";
  direction?: "push" | "pull" | "betweenHosts";
  /** Destination shown by an explicit push, including its completed draft. */
  pushPath?: string;
  hasSetup?: boolean;
  output?: string;
}

// Keep only the active step's bounded scrollback. Git redraws the current
// line with CR, while PTYs use CRLF for actual line breaks.
export function updateWorkspaceProgress(
  current: WorkspaceTransferProgress,
  event: WorkspaceProgressEvent,
): WorkspaceTransferProgress {
  const previous = current.stage === event.stage ? (current.output ?? "") : "";
  return {
    ...current,
    stage: event.stage,
    hasSetup: current.hasSetup || event.stage === "setup",
    output: (previous + event.output).slice(-32768),
  };
}

export function terminalLines(output: string) {
  return (
    output
      // Strip OSC, CSI and other terminal control sequences. Render only text.
      // eslint-disable-next-line no-control-regex
      .replace(
        /\x1b\][^\x07\x1b]*(?:\x07|\x1b\\|$)|\x1b\[[0-?]*[ -/]*[@-~]|[\x00-\x08\x0b\x0c\x0e-\x1f]/g,
        "",
      )
      .replace(/\r\n/g, "\n")
      .replace(/\r$/, "")
      .split("\n")
      .map((line) => line.slice(line.lastIndexOf("\r") + 1).trimEnd())
      .join("\n")
      .trimEnd()
  );
}
