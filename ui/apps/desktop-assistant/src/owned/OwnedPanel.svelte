<script lang="ts">
  import {
    OwnedSession,
    type PendingApproval,
    type SessionEvent,
    type Summary,
  } from "@camber/features/acp/owned";
  import { onDestroy } from "svelte";
  import { OwnedWsTransport } from "./transport";

  type PermissionOption = { optionId: string; name: string; kind?: string };

  // Connection details stay in component memory only: never persisted.
  let url = $state("http://127.0.0.1:17874");
  let token = $state("");
  let transport = $state<OwnedWsTransport | null>(null);
  let connection = $state<"disconnected" | "connecting" | "open" | "closed">("disconnected");
  let conversations = $state<Summary[]>([]);
  let session = $state<OwnedSession | null>(null);
  let draft = $state("");
  let elicitationContent = $state<Record<number, string>>({});
  let error = $state<string | null>(null);
  let disposeStatus: (() => void) | null = null;

  async function connect(event: SubmitEvent) {
    event.preventDefault();
    disconnect();
    error = null;
    try {
      const next = new OwnedWsTransport({ baseUrl: url, token });
      transport = next;
      connection = "connecting";
      disposeStatus = next.onStatus((status) => (connection = status));
      await refreshList();
    } catch (e) {
      error = message(e);
      disconnect();
    }
  }

  function disconnect() {
    session?.close();
    session = null;
    disposeStatus?.();
    disposeStatus = null;
    transport?.close();
    transport = null;
    conversations = [];
    connection = "disconnected";
  }

  async function refreshList() {
    if (!transport) return;
    try {
      conversations = (await transport.list()).conversations;
    } catch (e) {
      error = message(e);
    }
  }

  function select(conversationId: string) {
    if (!transport || session?.conversationId === conversationId) return;
    // A cold view always replays from zero; the old reducer and cursor are discarded.
    session?.close();
    session = new OwnedSession(conversationId, transport);
    void session.resubscribe();
  }

  function submit(event: Event, dispatch?: "start" | "queue" | "steer") {
    event.preventDefault();
    const text = draft.trim();
    if (!session || !text) return;
    session.sendPrompt(text, dispatch);
    draft = "";
  }

  function permissionOptions(approval: PendingApproval): PermissionOption[] {
    const options = approval.approval.permission?.options;
    return Array.isArray(options)
      ? options.filter(
          (o): o is PermissionOption =>
            typeof o === "object" && o != null && typeof o.optionId === "string",
        )
      : [];
  }

  function approvalTitle(approval: PendingApproval): string {
    const toolCall = approval.approval.permission?.toolCall as { title?: unknown } | undefined;
    if (typeof toolCall?.title === "string") return toolCall.title;
    const elicitationMessage = approval.approval.elicitation?.message;
    if (typeof elicitationMessage === "string") return elicitationMessage;
    return `${approval.approval.kind} ${approval.approval.id}`;
  }

  function answerElicitation(requestSeq: number, action: "accept" | "decline" | "cancel") {
    if (!session) return;
    let content: Record<string, unknown> | undefined;
    if (action === "accept") {
      try {
        const raw = elicitationContent[requestSeq]?.trim();
        content = raw ? (JSON.parse(raw) as Record<string, unknown>) : {};
      } catch {
        error = "Elicitation content must be JSON";
        return;
      }
    }
    session.respond(requestSeq, { action, ...(content ? { content } : {}) });
  }

  function eventText(event: SessionEvent): string {
    if ("content" in event && Array.isArray(event.content)) {
      return event.content
        .map((block) =>
          "text" in block && typeof block.text === "string" ? block.text : `[${block.type}]`,
        )
        .join("");
    }
    return "";
  }

  function message(e: unknown): string {
    return e instanceof Error ? e.message : String(e);
  }

  onDestroy(disconnect);
</script>

<main class="owned">
  <header>
    <strong>Server-owned conversations</strong>
    <span class="muted">{connection}</span>
  </header>

  <form class="connect" onsubmit={connect}>
    <input aria-label="Helper URL" bind:value={url} placeholder="http://127.0.0.1:17874" />
    <input aria-label="Token" type="password" bind:value={token} placeholder="CAMBER_SERVE_TOKEN" />
    <button type="submit" disabled={!url || !token}>Connect</button>
    {#if transport}
      <button type="button" onclick={disconnect}>Disconnect</button>
      <button type="button" onclick={refreshList}>Refresh</button>
    {/if}
  </form>

  {#if error}
    <p class="error" role="alert">{error}</p>
  {/if}

  <div class="body">
    <nav aria-label="Conversations">
      {#each conversations as conversation (conversation.conversationId)}
        <button
          type="button"
          aria-current={session?.conversationId === conversation.conversationId}
          onclick={() => select(conversation.conversationId)}
        >
          {conversation.title || conversation.conversationId}
          <span class="muted">{conversation.agentServer}</span>
        </button>
      {:else}
        <p class="muted">{transport ? "No conversations" : "Not connected"}</p>
      {/each}
    </nav>

    {#if session}
      <section class="conversation" aria-label="Conversation">
        <p class="muted">
          {session.status} · seq {session.cursor}/{session.headSeq}
          {#if session.activeTurnId}· running{session.cancelRequested ? " (cancelling)" : ""}{/if}
          {#if session.error}<span class="error">{session.error}</span>{/if}
        </p>

        <ol class="transcript">
          {#each session.events as event, index (index)}
            <li class={event.eventKind}>
              {#if event.eventKind === "user_message" || event.eventKind === "agent_message" || event.eventKind === "agent_thought"}
                <span class="kind"
                  >{event.eventKind === "user_message"
                    ? "You"
                    : event.eventKind === "agent_thought"
                      ? "Thinking"
                      : "Agent"}</span
                >
                <span class="text">{eventText(event)}</span>
              {:else if event.eventKind === "tool_call"}
                <span class="kind">Tool</span>
                {event.title} <span class="muted">{event.status ?? "pending"}</span>
              {:else if event.eventKind === "compaction"}
                <span class="kind">Compaction</span> <span class="muted">{event.status}</span>
              {:else if event.eventKind === "mode_change"}
                <span class="muted">Mode: {event.currentModeId}</span>
              {:else}
                <span class="muted">{event.eventKind}</span>
              {/if}
            </li>
          {/each}
        </ol>

        {#if session.plan}
          <ul class="plan" aria-label="Plan">
            {#each session.plan.entries as entry, index (index)}
              <li>[{entry.status}] {entry.content}</li>
            {/each}
          </ul>
        {/if}

        {#each session.approvals as approval (approval.requestSeq)}
          <div class="card" role="group" aria-label="Approval">
            <p>{approvalTitle(approval)}</p>
            {#if approval.approval.kind === "permission"}
              {#each permissionOptions(approval) as option (option.optionId)}
                <button
                  type="button"
                  onclick={() =>
                    session?.respond(approval.requestSeq, { optionId: option.optionId })}
                >
                  {option.name}
                </button>
              {/each}
            {:else if approval.approval.kind === "elicitation"}
              <textarea
                aria-label="Elicitation content (JSON)"
                placeholder={"{}"}
                bind:value={elicitationContent[approval.requestSeq]}
              ></textarea>
              <button
                type="button"
                onclick={() => answerElicitation(approval.requestSeq, "accept")}
              >
                Accept
              </button>
              <button
                type="button"
                onclick={() => answerElicitation(approval.requestSeq, "decline")}
              >
                Decline
              </button>
              <button
                type="button"
                onclick={() => answerElicitation(approval.requestSeq, "cancel")}
              >
                Cancel
              </button>
            {/if}
          </div>
        {/each}

        {#if session.queue.length > 0}
          <ul class="queue" aria-label="Queued prompts">
            {#each session.queue as item (item.commandId)}
              <li class="muted">Queued: {item.text}</li>
            {/each}
          </ul>
        {/if}

        {#each session.commands as command (command.commandId)}
          <div class="pending" class:failed={command.state === "failed"}>
            <span>{command.label}</span>
            <span class="muted">{command.state}</span>
            {#if command.error}<span class="error">{command.error}</span>{/if}
            {#if command.state === "uncertain"}
              <button type="button" onclick={() => session?.retry(command.commandId)}>Retry</button>
            {/if}
            {#if command.state === "uncertain" || command.state === "failed"}
              <button type="button" onclick={() => session?.dismiss(command.commandId)}
                >Dismiss</button
              >
            {/if}
          </div>
        {/each}

        <form
          class="composer"
          onsubmit={(e) => submit(e, session?.activeTurnId ? "queue" : "start")}
        >
          <textarea aria-label="Message" bind:value={draft}></textarea>
          <button type="submit" disabled={!draft.trim()}>
            {session.activeTurnId ? "Queue" : "Send"}
          </button>
          {#if session.activeTurnId}
            <button type="button" disabled={!draft.trim()} onclick={(e) => submit(e, "steer")}>
              Steer
            </button>
            <button
              type="button"
              disabled={session.cancelRequested}
              onclick={() => session?.cancelTurn()}
            >
              Cancel turn
            </button>
          {/if}
        </form>
      </section>
    {/if}
  </div>
</main>

<style>
  .owned {
    display: flex;
    flex-direction: column;
    gap: 0.5rem;
    height: 100vh;
    padding: 2.25rem 1rem 1rem;
    box-sizing: border-box;
    font:
      13px system-ui,
      sans-serif;
    color: CanvasText;
    background: Canvas;
  }
  header,
  .connect,
  .composer,
  .pending {
    display: flex;
    gap: 0.5rem;
    align-items: center;
  }
  .connect input {
    flex: 1;
  }
  .body {
    display: flex;
    gap: 1rem;
    flex: 1;
    min-height: 0;
  }
  nav {
    display: flex;
    flex-direction: column;
    gap: 0.25rem;
    width: 14rem;
    overflow: auto;
  }
  nav button {
    text-align: left;
  }
  nav button[aria-current="true"] {
    font-weight: bold;
  }
  .conversation {
    display: flex;
    flex-direction: column;
    gap: 0.5rem;
    flex: 1;
    min-width: 0;
    overflow: auto;
  }
  .transcript {
    list-style: none;
    padding: 0;
    margin: 0;
    display: flex;
    flex-direction: column;
    gap: 0.5rem;
  }
  .text {
    white-space: pre-wrap;
  }
  .kind {
    font-weight: 600;
    margin-right: 0.5rem;
  }
  .card {
    border: 1px solid GrayText;
    border-radius: 6px;
    padding: 0.5rem;
  }
  .composer textarea {
    flex: 1;
    min-height: 3rem;
  }
  .muted {
    opacity: 0.6;
  }
  .error {
    color: #d33;
  }
</style>
