// Views of one PTY share this cursor. Serialize parsing so a second view can
// replay the first view's completed writes without answering its queries again.
export class TerminalOutputStream {
  private pending = Promise.resolve();

  constructor(private parsedThrough: number) {}

  markHistorical(end: number) {
    this.parsedThrough = Math.max(this.parsedThrough, end);
  }

  render(
    start: number,
    data: string,
    signal: AbortSignal,
    write: (data: string, replay: boolean) => Promise<void>,
  ): Promise<void> {
    const run = async () => {
      if (signal.aborted) return;
      const replayLength = Math.min(data.length, Math.max(0, this.parsedThrough - start));
      if (replayLength) await write(data.slice(0, replayLength), true);
      if (signal.aborted || replayLength === data.length) return;
      await write(data.slice(replayLength), false);
      if (!signal.aborted) this.markHistorical(start + data.length);
    };
    const result = this.pending.then(run);
    this.pending = result.catch(() => {});
    return result;
  }
}
