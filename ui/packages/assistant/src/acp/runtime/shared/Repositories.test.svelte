<script lang="ts">
  import { untrack } from "svelte";
  import { Repositories } from "./Repositories.svelte";
  import { initializeStatefulModule, type HostMessageSender } from "../../../lib/rpc/client";
  const {
    sender,
    created,
    owned = true,
  }: {
    sender: HostMessageSender;
    created: (repo: Repositories) => void;
    owned?: boolean;
  } = $props();
  untrack(() => {
    initializeStatefulModule(sender);
    created(
      new Repositories({
        conversationCapability: owned
          ? { mode: "owned", protocolVersion: 2, storeId: "fixture" }
          : undefined,
      }),
    );
  });
</script>
