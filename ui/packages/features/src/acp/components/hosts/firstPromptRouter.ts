import type { ContentBlock } from "@agentclientprotocol/sdk";
import { newConversationID } from "../../navTypes";
import { isRecord } from "../../owned/wire";
import { ACP_CHAT_WORKSPACE_PATH } from "../../workspaceScope";
import { checkoutPath } from "./checkoutPath";
import { LOCAL_WORKSPACE_HOST, type FederatedConversationTarget } from "./federatedProjects";
import type { FederatedWorkspaces } from "./FederatedWorkspaces.svelte";
import { updateWorkspaceProgress, type WorkspaceTransferProgress } from "./workspaceProgress";

export interface FirstPromptSubmission {
  text: string;
  content: ContentBlock[];
  agentServer: string;
  config: Record<string, string | boolean>;
  mode?: string;
  /** A replacement command after the helper definitively rejected the previous one. */
  commandId?: string;
}

/** A helper decision can be retried with a fresh command. A transport error must reuse its ID. */
export class RejectedFirstPrompt extends Error {
  constructor(
    readonly commandId: string,
    message: string,
  ) {
    super(message);
  }

  // The host-bound pane acknowledgement carries one optional error string.
  serialize() {
    return JSON.stringify({ rejectedFirstPrompt: this.commandId, message: this.message });
  }

  static fromAcknowledgement(error: unknown, commandId: string) {
    if (error instanceof RejectedFirstPrompt) return error.commandId === commandId ? error : null;
    if (!(error instanceof Error) || !error.message.startsWith("{")) return null;
    try {
      const reply = JSON.parse(error.message);
      if (
        isRecord(reply) &&
        reply.rejectedFirstPrompt === commandId &&
        typeof reply.message === "string"
      ) {
        return new RejectedFirstPrompt(commandId, reply.message);
      }
    } catch {
      // Connection and navigation failures can carry arbitrary native error text.
    }
    return null;
  }
}

type Attempt = {
  conversationId?: string;
  requestId: string;
  imported?: Awaited<ReturnType<FederatedWorkspaces["api"]["transfer"]>>;
  commandId?: string;
};

/** Keep one router per source draft so retries address the same import and helper command. */
export function createFirstPromptRouter(
  draftId: string,
  onProgress?: (progress: WorkspaceTransferProgress | null) => void,
) {
  const attempts = new Map<string, Attempt>();
  let draftClaimed = false;
  let sending = false;
  return async (
    target: FederatedConversationTarget,
    submission: FirstPromptSubmission,
    federation: Pick<FederatedWorkspaces, "projects" | "catalogs"> & {
      linkProjects?: FederatedWorkspaces["linkProjects"];
      api: Pick<FederatedWorkspaces["api"], "transfer" | "open" | "verifyAgent" | "list">;
    },
    submitLocal: (
      path: string,
      prompt: FirstPromptSubmission,
      conversationId: string,
    ) => Promise<void>,
    afterAgentVerification?: () => void,
  ) => {
    if (sending) throw new Error("This prompt is already being sent.");
    sending = true;
    const { hostId, workspace } = target;
    const destinationProjectId = target.chat ? undefined : target.destinationProjectId;
    const crossHost = !!workspace && workspace.host.id !== hostId;
    const direction =
      workspace?.host.id === LOCAL_WORKSPACE_HOST
        ? "push"
        : hostId === LOCAL_WORKSPACE_HOST
          ? "pull"
          : "betweenHosts";
    let progress: WorkspaceTransferProgress = { stage: "check", direction };
    try {
      const path =
        target.workspace && crossHost && !destinationProjectId ? checkoutPath(target) : undefined;
      const key = JSON.stringify([
        hostId,
        workspace?.key ?? ACP_CHAT_WORKSPACE_PATH,
        workspace?.project.workspaceId,
        workspace?.project.projectId,
        path,
        destinationProjectId,
      ]);
      const attempt: Attempt = attempts.get(key) ?? { requestId: crypto.randomUUID() };
      if (hostId !== LOCAL_WORKSPACE_HOST) {
        const isOnline = () =>
          federation.catalogs.some(({ host, online }) => host.id === hostId && online);
        if (!isOnline()) throw new Error("The selected host is offline.");
        await federation.api.verifyAgent(hostId, submission.agentServer);
        if (!isOnline()) throw new Error("The selected host is offline.");
        afterAgentVerification?.();
      }
      attempts.set(key, attempt);
      if (attempt.imported) {
        // The path can have been reused after a failed first open.
        const imported = attempt.imported;
        const state = await federation.api.list(hostId);
        const destination = state.projects.find(
          (project) =>
            project.path === imported.workspacePath && project.workspaceId === imported.workspaceId,
        );
        if (!destination) {
          imported.acknowledge?.();
          attempts.delete(key);
          throw new Error(
            "The imported workspace was removed or replaced. Refresh projects before retrying.",
          );
        }
        if (destination.busy || destination.deleteRequested)
          throw new Error("The imported workspace is unavailable.");
      } else if (workspace) {
        const { project, host } = workspace;
        const current = federation.projects
          .flatMap((group) => group.workspaces)
          .find(
            (item) =>
              item.key === workspace.key &&
              item.project.workspaceId === project.workspaceId &&
              item.project.projectId === project.projectId,
          );
        if (
          !current ||
          !current.host.online ||
          current.project.busy ||
          current.project.deleteRequested
        ) {
          throw new Error("The selected workspace is unavailable.");
        }
        if (crossHost) {
          if (current.project.isWorktree || !project.workspaceId || !project.projectId) {
            throw new Error("Choose the main checkout to transfer this project.");
          }
          const linked = destinationProjectId
            ? federation.projects
                .flatMap((group) => group.workspaces)
                .find(
                  (item) =>
                    item.host.id === hostId &&
                    item.project.projectId === destinationProjectId &&
                    !item.project.isWorktree,
                )
            : undefined;
          if (
            destinationProjectId &&
            (!linked ||
              !linked.host.online ||
              linked.project.busy ||
              linked.project.deleteRequested)
          )
            throw new Error("The selected checkout is unavailable.");
          progress = {
            stage: "check",
            direction,
            hasSetup: !!linked?.project.setupScript?.trim(),
            output: "Checking main checkout " + project.path + "\n",
          };
          onProgress?.(progress);
          let imported;
          try {
            imported = await federation.api.transfer(
              {
                sourceHostId: host.id,
                sourcePath: project.path,
                sourceWorkspaceId: project.workspaceId,
                destinationHostId: hostId,
                ...(destinationProjectId ? { destinationProjectId } : { checkoutPath: path }),
                requestId: attempt.requestId,
              },
              (event) => {
                progress = updateWorkspaceProgress(progress, event);
                onProgress?.(progress);
              },
            );
          } catch (error) {
            // Lost replies need the original ID. Only a definitive stale
            // receipt makes it safe to start another linked checkout.
            if (isRecord(error) && isRecord(error.data) && error.data.reason === "staleImport") {
              attempts.delete(key);
            }
            throw error;
          }
          if (!imported.workspacePath?.trim())
            throw new Error("The import returned no workspace path.");
          if (!imported.workspaceId) throw new Error("The import returned no workspace ID.");
          attempt.imported = imported;
          if (linked) federation.linkProjects?.(current, linked);
        }
      }
      // Setup itself can replace the checkout. Verify on first dispatch as
      // well as retries, keeping the same receipt on transient failures.
      const verify = attempt.imported?.verify ?? (target.workspace && target.verifyImport);
      if (verify && !(await verify())) {
        attempt.imported?.acknowledge?.();
        attempts.delete(key);
        throw new Error(
          "The imported workspace was removed or replaced. Refresh projects before retrying.",
        );
      }
      if (crossHost) onProgress?.({ ...progress, stage: "open" });
      const workspacePath =
        attempt.imported?.workspacePath ?? workspace?.project.path ?? ACP_CHAT_WORKSPACE_PATH;
      // The remote composer already owns a tab and working directory under the draft ID.
      // After an ambiguous send, a different destination must get its own command identity.
      if (!attempt.conversationId) {
        const useDraft = hostId !== LOCAL_WORKSPACE_HOST && !draftClaimed;
        attempt.conversationId = useDraft ? draftId : newConversationID();
        if (useDraft) draftClaimed = true;
      }
      const firstPrompt = attempt.commandId
        ? { ...submission, commandId: attempt.commandId }
        : submission;
      try {
        if (hostId === LOCAL_WORKSPACE_HOST)
          await submitLocal(workspacePath, firstPrompt, attempt.conversationId);
        else
          await federation.api.open(hostId, {
            workspacePath,
            firstPrompt,
            conversationId: attempt.conversationId,
          });
      } catch (error) {
        const commandId = attempt.commandId ?? attempt.conversationId.replace(/^conversation:/, "");
        const rejected = RejectedFirstPrompt.fromAcknowledgement(error, commandId);
        if (!rejected) throw error;
        attempt.commandId = crypto.randomUUID();
        throw rejected;
      }
      attempt.imported?.acknowledge?.();
    } finally {
      if (crossHost) onProgress?.(null);
      sending = false;
    }
  };
}
