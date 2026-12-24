import {
  AggregatedSessionListSource,
  getHostScope,
  refreshACPNavState,
  wireACPSessionSync,
} from "@camber/features/acp";
import { onDestroy, onMount } from "svelte";
import { get } from "svelte/store";

import type { Repositories } from "./Repositories.svelte";
import { watchAgentUpdates } from "./watchAgentUpdates";

interface RegisterSyncEffectsOptions {
  repositories: Repositories;
}

// Hosts that install startup diagnostics (desktop) receive these checkpoints
// in the boot log; elsewhere the optional global is absent and they no-op.
function bootDiag(event: string): void {
  (globalThis as { __camberStartupDiag?: (event: string) => void }).__camberStartupDiag?.(event);
}

// Wires ACP history/session sync, local history source, nav polling, and initial refreshes.
export function registerSyncEffects({ repositories }: RegisterSyncEffectsOptions) {
  const { appState } = getHostScope();
  let stopACPSessionSync = () => {};
  let stopACPNavPoll = () => {};
  let stopAgentUpdates = () => {};

  onMount(() => {
    stopAgentUpdates = watchAgentUpdates(async () => {
      await Promise.allSettled([
        repositories.acpRegistry.load(),
        repositories.acpAgentServers
          .refresh({ background: true })
          .then(() => bootDiag("boot.agentServersLoaded")),
      ]);
      repositories.acpAgentUpdates.refresh();
      await repositories.acpAgentUpdates.checkNativeProviders();
    });
    repositories.acpAgentServers.configureSessionRepo();
    repositories.acpLocalHistoryRepo.setListSource(
      new AggregatedSessionListSource(
        () => repositories.acpRepo.agents.agentServerNames,
        repositories.acpRepo.agents.ownedServices,
      ),
    );
    stopACPSessionSync = wireACPSessionSync({
      emitter: repositories.acpConversationRepo.emitter,
      capture: repositories.acpConnectionPool.debug.capture,
      sessions: repositories.acpRepo,
    });
    const pollInterval = window.setInterval(
      () => {
        if (document.hidden) return;
        void repositories.overview.refresh().catch(console.error);
        void refreshACPNavState(repositories.acpProjectRepo, repositories.acpConversationRepo);
      },
      get(appState).environment.isRemote ? 60_000 : 5_000,
    );
    stopACPNavPoll = () => window.clearInterval(pollInterval);

    // One combined acpNav/list feeds both repos; separate refresh() calls
    // would issue the same helper RPC twice at the moment the helper is
    // busiest (cold start). Falls back to per-repo refreshes on failure.
    void refreshACPNavState(repositories.acpProjectRepo, repositories.acpConversationRepo).then(
      () => bootDiag("boot.navListApplied"),
    );
    // Boot snapshot: approvals pending from before this surface connected
    // (e.g. an agent waiting on a prompt while the app was closed). Steady-state
    // changes arrive via didChange; reconnect owners request another snapshot.
    void repositories.acpRepo.refreshApprovals();
  });

  onDestroy(() => {
    stopACPSessionSync();
    stopACPNavPoll();
    stopAgentUpdates();
  });
}
