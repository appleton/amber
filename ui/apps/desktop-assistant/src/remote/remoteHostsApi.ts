import type { RemoteHost, RemoteHostsApi, RemoteHostSetupEvent } from "@camber/features/acp";
import { Channel, invoke } from "@tauri-apps/api/core";

type SetupListener = (event: RemoteHostSetupEvent) => void;

const setupListeners = new Set<SetupListener>();

// Backs the sidebar Hosts panel with the same native commands as the
// "Open Remote Server" dialog (RemoteServers.svelte).
export const tauriRemoteHostsApi: RemoteHostsApi = {
  list: () => invoke<RemoteHost[]>("list_remote_servers"),
  open: (id) => invoke("open_remote_server", { id }),
  forget: (id) => invoke("remove_remote_server", { id }),
  enroll: ({ name, url, code, caPem }) =>
    invoke<RemoteHost>("enroll_remote_server", { name, url, code, caPem }),
  update: (id, { name, icon, color }) =>
    invoke<RemoteHost>("update_remote_server", { id, name, icon, color }),
  setup: {
    listSshHosts: () => invoke<string[]>("list_ssh_hosts"),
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
    subscribe(listener) {
      setupListeners.add(listener);
      return () => setupListeners.delete(listener);
    },
  },
};
