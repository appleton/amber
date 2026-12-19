import {
  updateWorkspaceProgress,
  type WorkspaceProgressEvent,
  type WorkspaceTransferProgress,
} from "./workspaceProgress";

// Leaving the creation page detaches navigation without cancelling the operation.
// A local draft can keep observing progress once the helper reserves its path.
export class WorkspaceCreation {
  readonly id = crypto.randomUUID();
  progress = $state.raw<WorkspaceTransferProgress>({ stage: "check" });
  error = $state<string>();
  dismissed = $state(false);

  constructor(
    readonly projectName: string,
    readonly hostName?: string,
  ) {}

  prepare(path: string, hasSetup: boolean, direction?: WorkspaceTransferProgress["direction"]) {
    this.progress = {
      stage: "check",
      direction,
      hasSetup,
      output: "Checking main checkout " + path + "\n",
    };
  }

  completedProgress(path: string): WorkspaceTransferProgress {
    return {
      ...updateWorkspaceProgress(this.progress, {
        stage: this.progress.stage === "setup" ? "setup" : "create",
        output: "\nWorkspace ready at " + path + "\n",
      }),
      stage: "open",
    };
  }

  report = (event: WorkspaceProgressEvent) => {
    this.progress = updateWorkspaceProgress(this.progress, event);
  };
}

export class WorkspacePush extends WorkspaceCreation {
  readonly controller = new AbortController();
  cancelling = $state(false);
  finishing = $state(false);

  cancel() {
    if (this.finishing || this.cancelling || this.error) return;
    this.cancelling = true;
    this.controller.abort();
  }
}
