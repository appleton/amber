<script lang="ts">
  import type { RuntimeProps } from "./types";
  import { untrack } from "svelte";
  import { Repositories } from "./Repositories.svelte";
  import { initializeStatefulModule, type HostMessageSender } from "../../../lib/rpc/client";
  const {
    sender,
    created,
    onACPDebugReady,
    storeId = "fixture",
  }: {
    sender: HostMessageSender;
    created: (repo: Repositories) => void;
    onACPDebugReady?: RuntimeProps["onACPDebugReady"];
    storeId?: string;
  } = $props();
  untrack(() => {
    initializeStatefulModule(sender);
    created(
      new Repositories({
        onACPDebugReady,
        conversationCapability: { mode: "owned", protocolVersion: 2, storeId },
      }),
    );
  });
</script>
