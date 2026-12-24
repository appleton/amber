import type { RemoteHostSetupApi, RemoteHostSetupEvent, RemoteHostTransport } from "./remoteHosts";

export type HostSetupAttempt = { cancel: () => Promise<void> };

/** Match an attempt's progress even when native events arrive before its ID. */
export function startHostSetup(
  api: RemoteHostSetupApi,
  target: string,
  name: string | undefined,
  transport: RemoteHostTransport,
  onEvent: (event: RemoteHostSetupEvent) => void,
  onError: (cause: unknown) => void,
): HostSetupAttempt {
  let listening = true;
  let hasCommands = false;
  let unsubscribe: (() => void) | undefined;
  let setupId: string | undefined;
  const buffered: RemoteHostSetupEvent[] = [];

  function stopListening() {
    if (!listening) return;
    listening = false;
    unsubscribe?.();
    buffered.length = 0;
  }

  function receive(event: RemoteHostSetupEvent) {
    if (!listening) return;
    if (setupId === undefined) {
      buffered.push(event);
      return;
    }
    if (event.setupId !== setupId) return;
    if (event.kind === "step" && event.fix?.command) hasCommands = true;
    // A failed or blocked step also ends the native attempt.
    if (event.kind !== "step" || event.status === "failed" || event.status === "blocked") {
      stopListening();
    }
    onEvent(event);
  }

  const started = (async () => {
    unsubscribe = api.subscribe(receive);
    setupId = await api.start(target, name, transport);
    for (const event of buffered) receive(event);
    buffered.length = 0;
  })().catch((cause) => {
    if (!listening) return;
    stopListening();
    onError(cause);
  });

  return {
    async cancel() {
      // The progress stream ends on a blocked step, but its command may
      // still be running. Release any retained fixes when the wizard closes.
      if (!listening && !hasCommands) return;
      hasCommands = false;
      stopListening();
      // A dismissal can happen before the native command returns its ID.
      await started;
      if (setupId !== undefined) await api.cancel(setupId);
    },
  };
}
