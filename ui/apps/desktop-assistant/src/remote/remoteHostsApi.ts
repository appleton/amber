import type { RemoteHost, RemoteHostsApi } from "@camber/features/acp";
import { invoke } from "@tauri-apps/api/core";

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
};
