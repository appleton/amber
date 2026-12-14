import type {
  RemoteHost,
  RemoteHostsApi,
  RemoteHostSetupEvent,
  SshHostSuggestion,
} from "@camber/features/acp";
import { Channel, invoke } from "@tauri-apps/api/core";

import { projectWorkspaces } from "./projectWorkspaces";

type SetupListener = (event: RemoteHostSetupEvent) => void;

const setupListeners = new Set<SetupListener>();

// Backs the desktop Hosts page with the native remote server commands.
export const tauriRemoteHostsApi: RemoteHostsApi = {
  workspaces: projectWorkspaces,
  list: () => invoke<RemoteHost[]>("list_remote_servers"),
  forget: (id) => invoke("remove_remote_server", { id }),
  update: (id, { name, icon, color }) =>
    invoke<RemoteHost>("update_remote_server", { id, name, icon, color }),
  setup: {
    listSshHosts: () => invoke<SshHostSuggestion[]>("list_ssh_hosts"),
    start(sshTarget, name, transport) {
      // Progress streams over a channel bound to this webview only. It can
      // arrive before the setup ID; subscribers filter by setupId.
      const onEvent = new Channel<RemoteHostSetupEvent>();
      onEvent.onmessage = (event) => {
        for (const listener of [...setupListeners]) listener(event);
      };
      return invoke<string>("start_remote_host_setup", { sshTarget, name, transport, onEvent });
    },
    cancel: (setupId) => invoke("cancel_remote_host_setup", { setupId }),
    runFix(setupId, step, receive) {
      const onOutput = new Channel<string>();
      onOutput.onmessage = receive;
      return invoke<void>("run_remote_host_setup_fix", { setupId, step, onOutput });
    },
    subscribe(listener) {
      setupListeners.add(listener);
      return () => setupListeners.delete(listener);
    },
  },
};
