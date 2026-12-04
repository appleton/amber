import type { PermissionOptionId, SessionId } from "@agentclientprotocol/sdk";
import type { ConversationPendingApproval } from "@camber/helperapi/schemas";
import { SvelteMap } from "svelte/reactivity";
import { normalizeAgentServerName } from "../agentServers";
import { ownedApprovalId, type OwnedOverview } from "../owned/overview";
import type { ACPPendingPermissionRequest } from "./Session.svelte";

/** Overview cards remain available even when there is no local session record. */
export class OwnedPermissionCoordinator {
  #requests = new SvelteMap<
    string,
    { card: ConversationPendingApproval; request: ACPPendingPermissionRequest }
  >();

  constructor(private readonly overview: Pick<OwnedOverview, "respond" | "approvalHidden">) {}

  reconcile(pending: readonly ConversationPendingApproval[]): void {
    const desired = new Set<string>();
    for (const card of pending) {
      const { approval } = card;
      if (approval.kind !== "permission" || !approval.permission) continue;
      const { toolCall, options } = approval.permission;
      if (
        !toolCall ||
        !Array.isArray(options) ||
        !options.every(
          (opt): opt is ACPPendingPermissionRequest["options"][number] =>
            typeof opt === "object" &&
            opt !== null &&
            "name" in opt &&
            typeof opt.name === "string" &&
            "optionId" in opt &&
            typeof opt.optionId === "string" &&
            "kind" in opt &&
            ["allow_once", "allow_always", "reject_once", "reject_always"].includes(
              String(opt.kind),
            ),
        )
      )
        continue;
      const id = ownedApprovalId(card);
      desired.add(id);
      if (this.#requests.has(id)) continue;
      this.#requests.set(id, {
        card,
        request: {
          id,
          agentServer: normalizeAgentServerName(approval.agentServer),
          sessionId: approval.sessionId,
          toolCall: toolCall as ACPPendingPermissionRequest["toolCall"],
          options,
        },
      });
    }
    for (const id of this.#requests.keys()) {
      if (!desired.has(id)) this.#requests.delete(id);
    }
  }

  private lastPending: ACPPendingPermissionRequest[] = [];

  get pendingApprovals(): ACPPendingPermissionRequest[] {
    const pending = [...this.#requests.values()]
      .filter(({ request }) => !this.overview.approvalHidden(request.id))
      .map(({ request }) => request);
    if (
      pending.length !== this.lastPending.length ||
      pending.some((item, index) => item !== this.lastPending[index])
    )
      this.lastPending = pending;
    return this.lastPending;
  }

  unboundPermissionRequestsFor(
    sessionId: SessionId,
    agentServer: string,
  ): ACPPendingPermissionRequest[] {
    const server = normalizeAgentServerName(agentServer);
    return this.pendingApprovals.filter(
      (request) => request.sessionId === sessionId && request.agentServer === server,
    );
  }

  selectPermissionOption(
    requestId: string,
    optionId: PermissionOptionId,
    overrideRules?: string[],
  ): void {
    const entry = this.#requests.get(requestId);
    if (!entry?.request.options.some((option) => option.optionId === optionId)) return;
    void this.overview
      .respond(entry.card, {
        optionId,
        ...(overrideRules?.length ? { overrideRules } : {}),
      })
      .catch(() => console.debug("acp: owned permission response failed"));
  }
}
