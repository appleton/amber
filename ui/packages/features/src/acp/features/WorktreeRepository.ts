import { createContext } from "svelte";
import type { WorkspaceProgressEvent } from "../components/hosts/workspaceProgress";
import { getHostScope, type HostScope } from "../hostScope";
import type { ACPNavProject, WorktreeBusyKind } from "../navTypes";
import type {
  AssistantTerminalPlacement,
  AssistantTerminalRepository,
} from "./AssistantTerminalRepository.svelte";
import type { AcpSetupScriptOutputRepository } from "./SetupScriptOutputRepository.svelte";

interface WorkspaceRunOptions {
  terminalLayoutKey?: string | null;
  onProgress?: (event: WorkspaceProgressEvent) => void;
}

export interface ACPWorktreeCommandRunner {
  createTab(path: string, command: string): Promise<void>;
  closeProject(path: string): Promise<void>;
  closeWorktree(path: string): Promise<void>;
  runSetup(
    path: string,
    command: string,
    signal?: AbortSignal,
    options?: WorkspaceRunOptions,
  ): Promise<void>;
  runTeardown(path: string, command: string, signal?: AbortSignal): Promise<void>;
}

export interface AssistantTerminalCommandRunnerOptions {
  setupInVisibleTerminal?: boolean;
  /** Where the visible setup terminal opens; read per run so setting changes apply immediately. */
  setupPlacement?: () => AssistantTerminalPlacement;
}

const TEARDOWN_OUTPUT_TAIL_LENGTH = 2000;
const TEARDOWN_OUTPUT_TAIL_LINES = 5;

export function createAssistantTerminalCommandRunner(
  assistantTerminals: AssistantTerminalRepository,
  setupScriptOutputs?: AcpSetupScriptOutputRepository,
  options: AssistantTerminalCommandRunnerOptions = {},
): ACPWorktreeCommandRunner {
  const { hostId } = getHostScope();
  return {
    createTab: async (path, command) => {
      await assistantTerminals.createTab(path, command);
    },
    closeProject: async (path) => {
      setupScriptOutputs?.clear(path);
      await assistantTerminals.closeProject(path);
    },
    closeWorktree: async (path) => {
      setupScriptOutputs?.clear(path);
      await assistantTerminals.closeWorktree(path);
    },
    runSetup: async (path, command, signal, runOptions) => {
      // The creation page owns the live log. Avoid opening a second terminal panel.
      if (runOptions?.onProgress) {
        const report = runOptions.onProgress;
        const code = await assistantTerminals.runCommandAndWait(path, command, signal, {
          onOutput: (output) => report({ stage: "setup", output }),
        });
        if (!signal?.aborted && code !== 0) {
          throw new Error(
            code === undefined
              ? "Setup script did not start."
              : "Setup script exited with code " + code + ".",
          );
        }
        return;
      }
      // Federated worktree actions can run in a host runtime with no terminal pane.
      const setupInVisibleTerminal = hostId === "local" && options.setupInVisibleTerminal === true;
      setupScriptOutputs?.start(path, command, {
        surface: setupInVisibleTerminal ? "terminal" : "inline",
      });
      try {
        const exitCode = await assistantTerminals.runCommandAndWait(
          path,
          command,
          signal,
          setupInVisibleTerminal
            ? {
                visible: true,
                placement: options.setupPlacement?.() ?? "splitRight",
                reuseExisting: true,
                keepAliveAfterCommand: true,
                layoutKey: runOptions?.terminalLayoutKey ?? undefined,
                // Creating a worktree is a prelude to typing a prompt, not to
                // using a terminal. The setup output is worth showing, never
                // worth taking the keyboard for.
                focus: false,
              }
            : {
                onOutput: (output) => setupScriptOutputs?.append(path, output),
              },
        );
        setupScriptOutputs?.complete(path, exitCode);
      } catch (error) {
        setupScriptOutputs?.fail(path, error);
        throw error;
      }
    },
    runTeardown: async (path, command, signal) => {
      let outputTail = "";
      const exitCode = await assistantTerminals.runCommandAndWait(path, command, signal, {
        onOutput: (output) => {
          outputTail = `${outputTail}${output}`.slice(-TEARDOWN_OUTPUT_TAIL_LENGTH);
        },
      });
      if (signal?.aborted || exitCode === 0) return;
      // A failed teardown must block worktree removal — deleting anyway leaks
      // whatever the script was meant to stop (dev servers, managed processes).
      const detail =
        exitCode === undefined
          ? `Teardown script did not run: ${command}`
          : `Teardown script exited with code ${exitCode}: ${command}`;
      const tail = outputTail.trim().split("\n").slice(-TEARDOWN_OUTPUT_TAIL_LINES).join("\n");
      throw new Error(tail ? `${detail}\n${tail}` : detail);
    },
  };
}

export type WorktreeStatusCallback = (kind: WorktreeBusyKind) => void;

export interface ACPWorktreeRepository {
  prepareWorktree(projectPath: string): Promise<ACPNavProject | undefined>;
  createWorktree(
    projectPath: string,
    prepared: ACPNavProject,
    onStatus?: WorktreeStatusCallback,
    deleteSignal?: AbortSignal,
    options?: WorkspaceRunOptions,
  ): Promise<ACPNavProject | undefined>;
  closeProject(path: string): Promise<void>;
  discardPreparedWorktree(path: string): Promise<void>;
  removeWorktree(path: string, onStatus?: WorktreeStatusCallback): Promise<void>;
}

export class ACPWorktreeRepositoryWriter implements ACPWorktreeRepository {
  constructor(
    private readonly commandRunner?: ACPWorktreeCommandRunner,
    private readonly host: HostScope = getHostScope(),
  ) {
    if (!commandRunner && host.hostId !== "local") {
      throw new Error("Remote workspace repositories require a host command runner.");
    }
  }

  private get api() {
    return this.host.api;
  }

  async prepareWorktree(projectPath: string): Promise<ACPNavProject | undefined> {
    return await this.api.camberAcpNavPrepareWorktree({ projectPath });
  }

  async createWorktree(
    projectPath: string,
    prepared: ACPNavProject,
    onStatus?: WorktreeStatusCallback,
    deleteSignal?: AbortSignal,
    options?: WorkspaceRunOptions,
  ): Promise<ACPNavProject | undefined> {
    if (deleteSignal?.aborted) return undefined;

    options?.onProgress?.({
      stage: "create",
      output: "Creating workspace " + prepared.name + "\nChecking out " + prepared.path + "\n",
    });
    const created = await this.api.camberAcpNavCreateWorktree({
      projectPath,
      worktreeName: prepared.name,
    });
    if (deleteSignal?.aborted) {
      if (created) await this.removeWorktree(created.path, onStatus);
      return undefined;
    }

    const setupScript = created ? await projectSetupScript(this.api, projectPath) : "";
    if (deleteSignal?.aborted) {
      if (created) await this.removeWorktree(created.path, onStatus);
      return undefined;
    }

    if (created && setupScript) {
      onStatus?.("running_setup");
      options?.onProgress?.({ stage: "setup", output: "Running setup in " + created.path + "\n" });
      if (options) {
        await this.commandRunner?.runSetup(created.path, setupScript, deleteSignal, options);
      } else {
        await this.commandRunner?.runSetup(created.path, setupScript, deleteSignal);
      }
      if (deleteSignal?.aborted) {
        await this.removeWorktree(created.path, onStatus);
        return undefined;
      }
    }
    return created;
  }

  async removeWorktree(path: string, onStatus?: WorktreeStatusCallback): Promise<void> {
    onStatus?.("tearing_down");
    await this.commandRunner?.closeWorktree(path);
    const teardownScript = await worktreeTeardownScript(this.api, path);
    if (teardownScript) {
      await this.commandRunner?.runTeardown(path, teardownScript);
    }
    onStatus?.("deleting");
    await this.api.camberAcpNavRemoveWorktree({ path });
    await this.commandRunner?.closeWorktree(path);
  }

  // Releases a reservation from prepareWorktree without invoking the
  // (non-idempotent) removeWorktree path — used when the user-facing create
  // flow fails before git worktree add ran.
  async discardPreparedWorktree(path: string): Promise<void> {
    await this.api.camberAcpNavReleasePreparedWorktree({ path });
    await this.commandRunner?.closeWorktree(path);
  }

  async closeProject(path: string): Promise<void> {
    await this.commandRunner?.closeProject(path);
  }
}

export function createACPWorktreeRepository(
  commandRunner?: ACPWorktreeCommandRunner,
  host?: HostScope,
): ACPWorktreeRepositoryWriter {
  return new ACPWorktreeRepositoryWriter(commandRunner, host);
}

const [getACPWorktreeContext, setACPWorktreeRepositoryContext] =
  createContext<ACPWorktreeRepository>();

export { getACPWorktreeContext };

export function setACPWorktreeContext(
  repo: ACPWorktreeRepositoryWriter = createACPWorktreeRepository(),
): ACPWorktreeRepositoryWriter {
  setACPWorktreeRepositoryContext(repo);
  return repo;
}

export { setACPWorktreeRepositoryContext as _setACPWorktreeContextForTests };

export function getACPWorktreeRepo(): ACPWorktreeRepository {
  return getACPWorktreeContext();
}

async function projectSetupScript(api: HostScope["api"], path: string): Promise<string> {
  return (await api.camberAcpNavGetProjectSettings({ path })).settings?.setupScript?.trim() ?? "";
}

async function worktreeTeardownScript(api: HostScope["api"], path: string): Promise<string> {
  const projects = (await api.camberAcpNavList({})).projects ?? [];
  const worktree = projects.find((project) => project.path === path);
  return worktree?.parentPath
    ? (projects.find((project) => project.path === worktree.parentPath)?.teardownScript?.trim() ??
        "")
    : "";
}
