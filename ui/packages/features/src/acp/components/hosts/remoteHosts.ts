import type { IconName } from "@camber/components/icon";
import type {
  GitHubPRDetailOutput,
  GitHubPRUrlOutput,
  GitHubWorktreeStatusesOutput,
} from "@camber/helperapi";

import type { ACPNavState } from "../../navTypes";

export type RemoteHostTransport = "tailscale" | "ssh";

// Remote hosts are enrolled camber-helper instances on other machines. The
// enrolment credentials live in the desktop host, so the shared UI
// only sees this narrow API, injected by the desktop app.
export interface RemoteHost {
  id: string;
  name: string;
  url: string;
  transport: RemoteHostTransport;
  /** One of HOST_ICONS' ids; absent on hosts saved before icons existed. */
  icon?: HostIconId;
  /** `#rrggbb`; absent means HOST_DEFAULT_COLOR. */
  color?: string;
  sshTarget?: string;
}

/** The user-editable parts of a host. URL and credentials are fixed at enrolment. */
export interface RemoteHostSettings {
  name: string;
  icon: HostIconId;
  color: string;
}

export type RemoteHostSetupStepId =
  | "connect"
  | "inspect"
  | "prerequisites"
  | "install"
  | "profile"
  | "agents"
  | "service"
  | "health"
  | "pair";

export type RemoteHostSetupStepStatus = "running" | "done" | "skipped" | "failed" | "blocked";

export interface RemoteHostSetupFix {
  title: string;
  text: string;
  command?: string;
  /** Reference command for later use, never offered to the setup runner. */
  copyCommand?: string;
  url?: string;
}

export type RemoteHostSetupEvent =
  | {
      setupId: string;
      kind: "step";
      step: RemoteHostSetupStepId;
      status: RemoteHostSetupStepStatus;
      message?: string;
      detail?: string;
      fix?: RemoteHostSetupFix;
    }
  | { setupId: string; kind: "finished"; host: RemoteHost }
  | { setupId: string; kind: "error"; message: string }
  | { setupId: string; kind: "cancelled" };

/** A `~/.ssh/config` alias and the connection OpenSSH resolves it to. */
export interface SshHostSuggestion {
  alias: string;
  user?: string;
  hostname?: string;
  port?: number;
  /** Configured identity files that exist; empty means the SSH agent's keys. */
  identityFiles: string[];
  proxyJump?: string;
}

/** "user@hostname:port", omitting what OpenSSH could not resolve and port 22. */
export function sshHostAddress(host: SshHostSuggestion): string {
  const hostname = host.hostname ?? host.alias;
  const port = host.port && host.port !== 22 ? `:${host.port}` : "";
  return `${host.user ? `${host.user}@` : ""}${hostname}${port}`;
}

/** The key ssh will offer: the first configured file, or the agent's. */
export function sshHostKey(host: SshHostSuggestion): string {
  return host.identityFiles[0] ?? "SSH agent";
}

export interface RemoteHostSetupApi {
  listSshHosts(): Promise<SshHostSuggestion[]>;
  /** Resolves with the setup id once started; progress arrives via subscribe. */
  start(
    sshTarget: string,
    name: string | undefined,
    transport: RemoteHostTransport,
  ): Promise<string>;
  cancel(setupId: string): Promise<void>;
  /** Execute the fix offered for this step on its original setup target. */
  runFix?(
    setupId: string,
    step: RemoteHostSetupStepId,
    onOutput: (chunk: string) => void,
  ): Promise<void>;
  /** Returns an unsubscribe function. */
  subscribe(listener: (event: RemoteHostSetupEvent) => void): () => void;
}

export interface RemoteWorkspaceTarget {
  firstPrompt?: import("./firstPromptRouter").FirstPromptSubmission;
  workspacePath: string;
  conversationId?: string;
  newChat?: boolean;
}

export type RemotePaneTarget =
  | (RemoteWorkspaceTarget & { agentSettings?: never })
  | { agentSettings: true; signInAgent?: string };

export interface RemoteWorkspaceTransfer {
  sourceHostId: string;
  sourcePath: string;
  sourceWorkspaceId?: string;
  expectedCommit?: string;
  destinationHostId: string;
  /** Existing linked project on the destination host to reuse during import. */
  destinationProjectId?: string;
  requestId: string;
}

export interface RemoteAgentCatalog {
  agents: { id: string; name: string; authenticated?: boolean }[];
  defaultAgentServer?: string;
}

export interface RemoteWorkspaceState extends ACPNavState {
  homeDirectory?: string;
}

export interface RemoteWorkspacesApi {
  list(
    hostId: string,
    options?: { requestKeychainAccess?: boolean },
  ): Promise<RemoteWorkspaceState>;
  worktreeStatuses?(hostId: string, paths: string[]): Promise<GitHubWorktreeStatusesOutput>;
  prDetail?(hostId: string, path: string): Promise<GitHubPRDetailOutput>;
  prUrl?(hostId: string, path: string): Promise<GitHubPRUrlOutput>;
  renameProject?(hostId: string, path: string, name: string): Promise<void>;
  removeWorktree?(hostId: string, path: string): Promise<void>;
  listAgents(hostId: string): Promise<RemoteAgentCatalog>;
  /** Probes only the selected remote agent before dispatching a first prompt. */
  verifyAgent(hostId: string, agentServer: string): Promise<void>;
  revision?(hostId: string, workspaceId: string): Promise<{ branch?: string; commit: string }>;
  transfer(
    input: RemoteWorkspaceTransfer,
    onSourceChecked?: () => void,
  ): Promise<{ workspacePath: string }>;
  open(hostId: string, target: RemoteWorkspaceTarget): Promise<void>;
  signInAgent(
    hostId: string,
    agentServer: string,
    anchor: HTMLElement,
    onHeight: (height: number, expanded: boolean) => void,
  ): Promise<void>;
  openAgentSettings(hostId: string): Promise<void>;
}

export interface RemoteHostsApi {
  workspaces?: RemoteWorkspacesApi;
  list(): Promise<RemoteHost[]>;
  /** Removes the saved profile and its device credential. */
  forget(id: string): Promise<void>;
  update(id: string, settings: RemoteHostSettings): Promise<RemoteHost>;
  setup: RemoteHostSetupApi;
}

// Keep in sync with ICONS in the desktop app's src-tauri/src/remote/profiles.rs,
// which rejects any other id. `symbol` is the SF Symbol macOS draws; `id` is
// also the product icon shown where the OS cannot render symbols.
export const HOST_ICONS = [
  { id: "globe", symbol: "globe", label: "Globe" },
  { id: "server", symbol: "server.rack", label: "Server" },
  { id: "cloud", symbol: "cloud", label: "Cloud" },
  { id: "laptop", symbol: "laptopcomputer", label: "MacBook" },
  { id: "mac-mini", symbol: "macmini", label: "Mac mini" },
  { id: "mac-studio", symbol: "macstudio", label: "Mac Studio" },
  { id: "desktop", symbol: "desktopcomputer", label: "Desktop" },
] as const satisfies readonly { id: IconName; symbol: string; label: string }[];

export type HostIconId = (typeof HOST_ICONS)[number]["id"];

export const HOST_DEFAULT_ICON: HostIconId = "globe";

// macOS system accent colours, so host icons sit comfortably next to app icons.
export const HOST_COLORS = [
  { value: "#0a84ff", label: "Blue" },
  { value: "#5e5ce6", label: "Indigo" },
  { value: "#bf5af2", label: "Purple" },
  { value: "#ff375f", label: "Pink" },
  { value: "#ff453a", label: "Red" },
  { value: "#ff9f0a", label: "Orange" },
  { value: "#ffd60a", label: "Yellow" },
  { value: "#30d158", label: "Green" },
  { value: "#64d2ff", label: "Teal" },
  { value: "#8e8e93", label: "Graphite" },
] as const;

export const HOST_DEFAULT_COLOR: string = HOST_COLORS[0].value;

export function hostSettings(host: RemoteHost): RemoteHostSettings {
  return {
    name: host.name,
    icon:
      host.icon && HOST_ICONS.some((icon) => icon.id === host.icon) ? host.icon : HOST_DEFAULT_ICON,
    color: host.color ?? HOST_DEFAULT_COLOR,
  };
}

export function hostConnectionLabel(host: RemoteHost): string {
  return host.transport === "ssh" && host.sshTarget ? `${host.sshTarget} via SSH` : host.url;
}

export function hostIconSymbol(id: HostIconId): string {
  return (HOST_ICONS.find((icon) => icon.id === id) ?? HOST_ICONS[0]).symbol;
}
