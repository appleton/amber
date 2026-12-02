import {
  camberConversationMarkRead,
  camberConversationOverview,
  camberConversationRespond,
} from "@camber/helperapi";
import type {
  ACPApprovalsRespondParams,
  ConversationOverviewResult,
  ConversationPendingApproval,
} from "@camber/helperapi/schemas";
import { createSubscriber, SvelteSet } from "svelte/reactivity";
import { ownedErrorReason } from "./wire";

export const OWNED_OVERVIEW_DID_CHANGE = "camber/conversation/overviewDidChange";

type OverviewRPC = {
  read: typeof camberConversationOverview;
  markRead: typeof camberConversationMarkRead;
  respond: typeof camberConversationRespond;
};

type Subscribe = (listener: (change: { revision: number }) => void) => () => void;
type Apply = (snapshot: ConversationOverviewResult, live: boolean) => void;
type ApprovalResponse = Pick<
  ACPApprovalsRespondParams,
  "optionId" | "overrideRules" | "action" | "content"
>;

export function ownedApprovalId(card: ConversationPendingApproval): string {
  return `owned:${JSON.stringify([card.conversationId, card.requestSeq, card.generation])}`;
}

export class OwnedOverview {
  #epoch = 0;
  #connected = false;
  #requestedRevision = 0;
  #live = false;
  #snapshot: ConversationOverviewResult | undefined;
  #refreshing: Promise<void> | undefined;
  #apply: Apply | undefined;
  #unsubscribe: (() => void) | undefined;
  #hiddenApprovals = new SvelteSet<string>();

  constructor(
    private readonly rpc: OverviewRPC = {
      read: camberConversationOverview,
      markRead: camberConversationMarkRead,
      respond: camberConversationRespond,
    },
  ) {}

  #notify = () => {};
  #track = createSubscriber((update) => {
    this.#notify = update;
    return () => {
      this.#notify = () => {};
    };
  });
  get currentSnapshot() {
    this.#track();
    return this.#connected &&
      this.#live &&
      this.#snapshot &&
      this.#snapshot.revision >= this.#requestedRevision
      ? this.#snapshot
      : undefined;
  }

  get revalidatingSnapshot() {
    this.#track();
    return !!(
      this.#connected &&
      this.#live &&
      this.#refreshing &&
      this.#snapshot &&
      this.#snapshot.revision < this.#requestedRevision
    );
  }

  get snapshot(): ConversationOverviewResult | undefined {
    return this.#snapshot;
  }

  start(subscribe: Subscribe, apply: Apply): () => void {
    this.disconnect();
    this.#connected = true;
    this.#apply = apply;
    this.#unsubscribe = subscribe(({ revision }) => {
      if (!Number.isSafeInteger(revision) || revision < 0) return;
      this.#requestedRevision = Math.max(this.#requestedRevision, revision);
      if (this.#snapshot === undefined || revision > this.#snapshot.revision) {
        this.#notify();
        this.refreshInBackground();
      }
    });
    this.refreshInBackground();
    return () => {
      this.#unsubscribe?.();
      this.#unsubscribe = undefined;
      this.#apply = undefined;
      this.disconnect();
      this.#snapshot = undefined;
      this.#hiddenApprovals.clear();
    };
  }

  disconnect(): void {
    this.#epoch++;
    this.#connected = false;
    this.#notify();
    this.#live = false;
    this.#requestedRevision = 0;
    this.#refreshing = undefined;
  }

  reconnect(): void {
    this.disconnect();
    this.#connected = true;
    this.refreshInBackground();
  }

  refresh(): Promise<void> {
    if (!this.#connected) return Promise.resolve();
    const epoch = this.#epoch;
    this.#refreshing ??= Promise.resolve()
      .then(() => this.#readSnapshot(epoch))
      .finally(() => {
        if (epoch === this.#epoch) {
          this.#refreshing = undefined;
          this.#notify();
        }
      });
    return this.#refreshing;
  }

  approvalHidden(id: string): boolean {
    return this.#hiddenApprovals.has(id);
  }

  async respond(card: ConversationPendingApproval, response: ApprovalResponse): Promise<void> {
    const id = ownedApprovalId(card);
    const current = this.#snapshot?.pending.find((item) => ownedApprovalId(item) === id);
    if (!this.#connected || !this.#live || !current || this.#hiddenApprovals.has(id)) return;
    const { agentServer, sessionId, kind, id: approvalId } = current.approval;
    this.#hiddenApprovals.add(id);
    try {
      await this.rpc.respond({
        conversationId: current.conversationId,
        requestSeq: current.requestSeq,
        commandId: crypto.randomUUID(),
        answer: { ...response, agentServer, sessionId, kind, id: approvalId },
      });
    } catch (error) {
      if (ownedErrorReason(error) !== "ALREADY_RESOLVED") {
        this.#hiddenApprovals.delete(id);
        throw error;
      }
    } finally {
      this.refreshInBackground();
    }
  }

  async markRead(conversationId: string, throughSeq: number): Promise<void> {
    if (!this.#connected || !this.#live) throw new Error("Conversation overview is unavailable");
    await this.rpc.markRead({ conversationId, throughSeq, commandId: crypto.randomUUID() });
  }

  private refreshInBackground(): void {
    void this.refresh().catch((error) =>
      console.debug("acp: owned overview refresh failed", error),
    );
  }

  async #readSnapshot(epoch: number): Promise<void> {
    if (epoch !== this.#epoch) return;
    // A cursor is tied to the revision of page one. Never publish a partial
    // snapshot, even if some of its pages arrived before an invalidation.
    for (let attempt = 0; attempt < 4; attempt++) {
      try {
        const first = await this.rpc.read({});
        if (epoch !== this.#epoch) return;
        const { revision } = first;
        if (!Number.isSafeInteger(revision) || revision < 0) {
          throw new Error("Invalid conversation overview revision");
        }
        if (
          this.#live &&
          revision === this.#snapshot?.revision &&
          revision >= this.#requestedRevision
        )
          return;
        const snapshot: ConversationOverviewResult = {
          revision,
          summaries: [...first.summaries],
          pending: [...first.pending],
          // The helper repeats the host's agent states on each page.
          agentStates: first.agentStates,
        };
        const cursors = new Set<string>();
        let cursor = first.nextCursor;
        while (cursor && revision >= this.#requestedRevision) {
          if (cursors.has(cursor)) throw new Error("Repeated conversation overview cursor");
          cursors.add(cursor);
          const page = await this.rpc.read({ cursor });
          if (epoch !== this.#epoch) return;
          if (page.revision !== revision) break;
          for (const summary of page.summaries) snapshot.summaries.push(summary);
          for (const card of page.pending) snapshot.pending.push(card);
          cursor = page.nextCursor;
        }
        if (cursor || revision < this.#requestedRevision) continue;
        if (this.#live && revision < (this.#snapshot?.revision ?? 0)) continue;
        this.#snapshot = snapshot;
        const pendingIds = new Set(snapshot.pending.map(ownedApprovalId));
        for (const id of this.#hiddenApprovals) {
          if (!pendingIds.has(id)) this.#hiddenApprovals.delete(id);
        }
        const live = this.#live;
        this.#live = true;
        this.#notify();
        this.#apply?.(snapshot, live);
        return;
      } catch (error) {
        if (epoch !== this.#epoch) return;
        const reason: string | null = ownedErrorReason(error);
        if (reason !== "STALE_REVISION") throw error;
      }
    }
    throw new Error("Conversation overview changed while reading its pages");
  }
}
