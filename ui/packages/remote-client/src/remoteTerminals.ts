// The helper-side remote terminal tab, shaped like the shared UI's
// AssistantTerminalTab so it can be handed straight to the terminal repo.
type RemoteTerminalTab = {
  id: string;
  title: string;
  cwd: string;
  worktreePath: string;
  createdAt: string;
  exitCode?: number;
};

type RemoteTerminalWrite = { terminalId: string; data: string; seq: number };

type RemoteTerminalAttachResult = {
  terminalId: string;
  alive: boolean;
  data?: string;
  seq?: number;
  truncated?: boolean;
  exitCode?: number;
};

export class RemoteTerminals {
  // Live helper-side terminals this client is subscribed to. lastSeq is the
  // absolute output byte offset already forwarded to the webview, used to
  // dedupe live events against an attach backfill after a reconnect.
  #terminals = new Map<string, { lastSeq: number; attached: boolean }>();
  #attachWrites = new Map<string, RemoteTerminalWrite[]>();

  constructor(
    private readonly request: (method: string, params: object) => Promise<unknown>,
    private readonly emit: (command: string, args: unknown[]) => void,
    private readonly filterByWorktree = false,
  ) {}
  // Re-subscribe to the helper-side terminals after a reconnect (the helper
  // streams output to one client connection, and ours changed) and backfill
  // whatever was missed. Terminals the helper lost (restart) are closed in
  // the webview.
  async reattach(sessions?: { terminalId: string; sinceSeq: number }[]): Promise<void> {
    const coldAttach = sessions !== undefined;
    sessions ??= [...this.#terminals.entries()].map(([terminalId, t]) => ({
      terminalId,
      sinceSeq: t.lastSeq,
    }));
    if (sessions.length === 0) return;
    // Install buffers before sending attach. Both cold and warm sockets can
    // receive live bytes after the helper takes its snapshot but before the
    // reply arrives. Concurrent reattachments fence older replies by identity.
    const buffers = new Map<string, RemoteTerminalWrite[]>();
    for (const { terminalId } of sessions) {
      const buffer: RemoteTerminalWrite[] = [];
      const tracked = this.#terminals.get(terminalId);
      if (tracked) tracked.attached = false;
      buffers.set(terminalId, buffer);
      this.#attachWrites.set(terminalId, buffer);
    }
    try {
      // Stale tab IDs can outnumber the helper's live terminal cap on reconnect.
      for (let offset = 0; offset < sessions.length; offset += 8) {
        const result = (await this.request("camber/remoteTerminal/attach", {
          sessions: sessions.slice(offset, offset + 8),
        })) as {
          sessions: RemoteTerminalAttachResult[];
        };
        for (const session of result.sessions) {
          const id = session.terminalId;
          const pending = buffers.get(id);
          if (!pending || this.#attachWrites.get(id) !== pending) continue;
          const tracked = this.#terminals.get(id);
          if (!tracked) continue;
          if (!session.alive) {
            this.#terminals.delete(id);
            this.emit("assistantTerminalDidClose", [{ terminalId: id }]);
            continue;
          }
          tracked.attached = true;
          if (typeof session.seq === "number" && session.seq > tracked.lastSeq) {
            if (session.data)
              this.emit("assistantTerminalDidWrite", [
                { terminalId: id, data: session.data, historical: coldAttach },
              ]);
            tracked.lastSeq = session.seq;
          }
          this.#attachWrites.delete(id);
          for (const write of pending) this.#forwardTerminalWrite(write);
          if (session.exitCode !== undefined)
            this.emit("assistantTerminalDidExit", [{ terminalId: id, exitCode: session.exitCode }]);
        }
      }
    } finally {
      for (const [id, buffer] of buffers) {
        if (this.#attachWrites.get(id) === buffer) this.#attachWrites.delete(id);
      }
    }
  }

  async handle(method: string, args: unknown[]): Promise<unknown> {
    switch (method) {
      // Worktree terminals are helper-side PTYs (camber/remoteTerminal/*),
      // so the shared terminal repository — and worktree setup/teardown
      // scripts run through it — work against the desktop machine.
      case "createAssistantTerminal": {
        const [worktreePath, command, env, commandMode, cwd, cols, rows] = args as [
          string,
          string | undefined,
          Record<string, string> | undefined,
          unknown,
          string | undefined,
          number | undefined,
          number | undefined,
        ];
        const result = (await this.request(
          commandMode === "agentLogin"
            ? "camber/remoteTerminal/createLogin"
            : "camber/remoteTerminal/create",
          {
            cwd: cwd ?? worktreePath,
            ...(cwd && cwd !== worktreePath ? { worktreePath } : {}),
            ...(commandMode === "agentLogin" ? { agentServer: command } : { command, env }),
            // Spawn at the measured pane size so the first prompt paints at the
            // right width; the helper falls back to 80x24 when omitted.
            cols,
            rows,
          },
        )) as { tab: RemoteTerminalTab };
        if (!this.#terminals.has(result.tab.id))
          this.#terminals.set(result.tab.id, { lastSeq: 0, attached: true });
        return result.tab;
      }
      case "listAssistantTerminals": {
        const result = (await this.request("camber/remoteTerminal/list", {})) as {
          tabs?: RemoteTerminalTab[];
        };
        const tabs = (result.tabs ?? []).filter(
          (tab) => !this.filterByWorktree || !args[0] || tab.worktreePath === args[0],
        );
        // Terminals we don't know yet survived a page reload: subscribe this
        // connection to them and replay their scrollback from the start.
        const unknown = tabs.filter(
          (tab) => !this.#terminals.get(tab.id)?.attached && !this.#attachWrites.has(tab.id),
        );
        for (const tab of unknown)
          if (!this.#terminals.has(tab.id))
            this.#terminals.set(tab.id, { lastSeq: 0, attached: false });
        if (unknown.length > 0) {
          void this.reattach(
            unknown.map((tab) => ({
              terminalId: tab.id,
              sinceSeq: this.#terminals.get(tab.id)!.lastSeq,
            })),
          ).catch(console.warn);
        }
        return tabs;
      }
      case "writeAssistantTerminal":
        await this.request("camber/remoteTerminal/write", {
          terminalId: args[0],
          data: args[1],
        });
        return undefined;
      case "resizeAssistantTerminal":
        await this.request("camber/remoteTerminal/resize", {
          terminalId: args[0],
          cols: args[1],
          rows: args[2],
        });
        return undefined;
      case "clearAssistantTerminal":
        await this.request("camber/remoteTerminal/clear", { terminalId: args[0] });
        return undefined;
      case "deleteAssistantTerminal":
        await this.request("camber/remoteTerminal/delete", { terminalId: args[0] });
        this.#terminals.delete(String(args[0]));
        return undefined;
      case "closeAssistantTerminalsForWorktree":
      case "closeAssistantTerminalsForProject":
        await this.request("camber/remoteTerminal/closeForPath", { path: args[0] });
        return undefined;

      default:
        throw new Error("Unknown remote terminal action");
    }
  }
  #forwardTerminalWrite(write: RemoteTerminalWrite): void {
    const tracked = this.#terminals.get(write.terminalId);
    // Drop chunks an attach backfill already covered.
    if (tracked && (!tracked.attached || write.seq <= tracked.lastSeq)) return;
    if (tracked) {
      tracked.lastSeq = write.seq;
    } else {
      this.#terminals.set(write.terminalId, { lastSeq: write.seq, attached: true });
    }
    void this.emit("assistantTerminalDidWrite", [
      { terminalId: write.terminalId, data: write.data },
    ]);
  }

  notification(method: string, params: unknown): boolean {
    switch (method) {
      case "camber/remoteTerminal/didWrite": {
        const write = params as RemoteTerminalWrite;
        const pending = this.#attachWrites.get(write.terminalId);
        if (pending) pending.push(write);
        else this.#forwardTerminalWrite(write);
        return true;
      }
      case "camber/remoteTerminal/didExit": {
        const exit = params as { terminalId: string; exitCode?: number };
        void this.emit("assistantTerminalDidExit", [exit]);
        return true;
      }
    }
    return false;
  }
}
